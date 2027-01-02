package session

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	rand2 "math/rand/v2"
	"time"

	"crude/agent/collaboration"
	rootprompt "crude/agent/prompt"
	"crude/agent/provider"
	"crude/agent/sessiondb"
	"crude/agent/turnloop"
	"crude/types/conversation"
	"crude/types/setting"
	"crude/types/usertext"
)

const (
	compactionStageCount = 4
	compactionRetryLimit = 3
)

// User-visible outcomes of a human compaction request. The session owns
// this wording; shells only present it.
const (
	compactionRequestedText = "Compaction will start after the current step."
	compactionPendingText   = "Compaction is already requested. It will start after the current step."
	compactionRetryingText  = "Compaction starts now. Then Crude sends the failed request again."
	compactionRunningText   = "Context compaction is already running."
	compactionNothingText   = "Nothing to compact yet."
	compactionClosingText   = "This session is closing. Context was not compacted."
	compactionReservedText  = "Crude is stopping this session. Context was not compacted."
)

// PreparedCompaction is the session's single admission decision for a human
// compaction request. A human request is never refused because work only looks
// busy: background commands, children and a finishing turn do not block it.
//
//   - Run set: the session registered an exclusive operation. Run must execute
//     exactly once; it waits for any finishing turn, then compacts. Started is
//     its boundary, which a core may reduce before Run begins.
//   - Run nil: the result already states the outcome. OperationID set with a
//     Desc means the active turn accepted the request and compacts before its
//     next model request (or exclusively when it ends first).
type PreparedCompaction struct {
	Decision    string // queued, already_requested or nothing when no worker is needed
	OperationID string
	AgentID     string
	ProviderID  string
	AccountID   string
	ModelID     string
	Started     map[string]any
	Run         func() conversation.CompactResultMsg
	Cancel      func()
}

func newCompactionOperationID() string {
	return fmt.Sprintf("compact-%016x%016x", rand2.Uint64(), rand2.Uint64())
}

// PrepareCompaction reserves idle work and returns a run that compacts the transcript.
func (s *Session) PrepareCompaction(agentID string) (PreparedCompaction, conversation.CompactResultMsg) {
	return s.prepareCompaction(agentID, nil, nil)
}

// PrepareControlledCompaction uses the same turn gate as /compact and
// binds the operation to the journal participant the gateway selected.
func (s *Session) PrepareControlledCompaction(target collaboration.Agent) (PreparedCompaction, conversation.CompactResultMsg) {
	return s.prepareCompaction(target.ID, &target, nil)
}

func (s *Session) prepareCompaction(agentID string, target *collaboration.Agent, note *pendingNote) (PreparedCompaction, conversation.CompactResultMsg) {
	if s == nil || s.closing.Load() != 0 {
		return PreparedCompaction{}, conversation.CompactResultMsg{Error: compactionClosingText}
	}
	release, ok := s.beginIdleWork()
	if !ok {
		return PreparedCompaction{}, conversation.CompactResultMsg{Error: compactionReservedText}
	}
	defer release()
	if target != nil && target.ParentID != "" {
		return s.requestChildCompaction(*target, note)
	}
	if agentID == "" {
		agentID = s.sessionID
	}
	if s.compactionActive(agentID) {
		return PreparedCompaction{Decision: "already_requested"}, conversation.CompactResultMsg{Desc: compactionRunningText}
	}
	s.orchMu.Lock()
	orchestrator := s.orchestrators[agentID]
	s.orchMu.Unlock()
	var program *turnloop.ProgramCompactor
	if target != nil {
		var external bool
		program, external = s.programCompactor(agentID)
		if external && note != nil {
			return noNoteProgram()
		}
		if external && program == nil {
			return PreparedCompaction{}, conversation.CompactResultMsg{Error: noProgramCompact}
		}
		if !external {
			s.msgsMu.Lock()
			fresh := checkpointIsFresh(s.activeContext)
			s.msgsMu.Unlock()
			if fresh {
				return nothingToCompact()
			}
		}
	}
	operationID := newCompactionOperationID()
	// A running turn owns the context; it compacts at its next safe boundary.
	if request, current := orchestrator.requestCompaction(operationID, program, target, note); !current {
		return staleCompactTarget()
	} else if request.id != "" {
		return s.requestedCompactionResult(agentID, request, operationID)
	}
	if note != nil {
		return staleCompactTarget()
	}
	if !s.hasActiveContext() {
		return nothingToCompact()
	}
	prepared, registered := s.registerCompaction(agentID, operationID, turnloop.CompactionTriggerManual, true, program)
	if !registered {
		return PreparedCompaction{Decision: "already_requested"}, conversation.CompactResultMsg{Desc: compactionRunningText}
	}
	// A turn reserved before the registration saw no compaction; hand the
	// request to it. Later reservations see the registration and wait.
	if request, current := orchestrator.requestCompaction(operationID, program, target, note); !current {
		s.releaseUnstartedCompaction(operationID)
		return staleCompactTarget()
	} else if request.id != "" {
		s.releaseUnstartedCompaction(operationID)
		return s.requestedCompactionResult(agentID, request, operationID)
	}
	return prepared, conversation.CompactResultMsg{}
}

func nothingToCompact() (PreparedCompaction, conversation.CompactResultMsg) {
	return PreparedCompaction{Decision: "nothing"}, conversation.CompactResultMsg{Desc: compactionNothingText}
}

// A fresh checkpoint also carries the original instructions verbatim. Counting
// them again lets a model compact the same input on every step. Reuse the
// loop-end minimum for new work only. This never limits a human /compact.
func checkpointIsFresh(messages []provider.ChatMessage) bool {
	if len(messages) > 0 && messages[0].Role == "system" {
		messages = messages[1:]
	}
	if len(messages) == 0 || messages[0].Origin != provider.OriginCheckpoint {
		return false
	}
	// finishCheckpoint places retained instructions and their attachments
	// before the continuity record. New input after it is new work too.
	messages = messages[1:]
	for len(messages) > 0 {
		m := messages[0]
		if m.Origin != provider.OriginCheckpoint && m.Origin != provider.OriginCheckpointNote && !m.IsGenuineUserInput() && m.Origin != provider.OriginAssignment && m.ReferenceInputID() == "" {
			break
		}
		messages = messages[1:]
	}
	tokens := 0
	for _, m := range messages {
		if m.Role != "assistant" && m.Role != "tool" && m.Origin != provider.OriginPeer && !m.IsGenuineUserInput() && m.Origin != provider.OriginAssignment {
			continue
		}
		// Do not decode attachments or scan an unbounded tool result while
		// the session owns the turn. Even four-byte runes fit this bound.
		if len(m.Content) >= 16*loopEndCompactionMinimumTokens {
			return false
		}
		tokens += provider.EstimateMessageTokens(m, m.ReplaySourceModel)
		if tokens >= loopEndCompactionMinimumTokens {
			return false
		}
	}
	return true
}

// hasActiveContext reports whether there is anything to compact. Durable
// state is the authority; it is read only when the live mirror is empty.
func (s *Session) hasActiveContext() bool {
	s.msgsMu.Lock()
	live := len(s.activeContext) != 0
	s.msgsMu.Unlock()
	if live || s.db == nil {
		return live
	}
	state, found, err := sessiondb.LoadContextState(s.db, s.sessionID, s.sessionID)
	// A load failure is reported by the compaction itself, never as "nothing".
	return err != nil || found && len(state.Messages) != 0
}

// requestedCompactionResult reports a request the running turn accepted. A
// turn that waits to retry after a failure is at a step boundary: the wait
// ends now (a request's own retry wait ends on the same request through
// turnloop.Agent.CompactionWake), so the compaction does not wait for a
// request that may keep failing.
func (s *Session) requestedCompactionResult(agentID string, request manualCompaction, requested string) (PreparedCompaction, conversation.CompactResultMsg) {
	if request.taken {
		return PreparedCompaction{Decision: "already_requested"}, conversation.CompactResultMsg{Desc: compactionRunningText}
	}
	if request.id != requested {
		return PreparedCompaction{Decision: "already_requested"}, conversation.CompactResultMsg{OperationID: request.id, Desc: compactionPendingText}
	}
	s.orchMu.Lock()
	orchestrator := s.orchestrators[agentID]
	s.orchMu.Unlock()
	if s.wakeRecovery(agentID) || orchestrator.waitingToRetry() {
		return PreparedCompaction{Decision: "queued"}, conversation.CompactResultMsg{OperationID: request.id, Desc: compactionRetryingText}
	}
	return PreparedCompaction{Decision: "queued"}, conversation.CompactResultMsg{OperationID: request.id, Desc: compactionRequestedText}
}

// registerCompaction reserves the session's one exclusive compaction. From
// here on new turns and queued input wait for it, and Stop or Close cancels it.
// admitQueued admits waiting input after a completed compaction; it is false
// after Stop, which never starts queued work.
func (s *Session) registerCompaction(agentID, operationID, trigger string, admitQueued bool, program *turnloop.ProgramCompactor) (PreparedCompaction, bool) {
	ctx, cancel := context.WithCancel(context.Background())
	prepared := PreparedCompaction{OperationID: operationID, AgentID: agentID, Cancel: cancel}
	if program != nil {
		prepared.ProviderID, prepared.AccountID, prepared.ModelID = program.ProviderID, program.AccountID, program.ModelID
	} else {
		prepared.ProviderID, prepared.AccountID, prepared.ModelID = s.compactionIdentity(agentID, trigger)
	}
	started := compactionLifecycleData(operationID, trigger, "root", 0, 0, 0, 0)
	started["provider_id"] = prepared.ProviderID
	started["model_id"] = prepared.ModelID
	if program != nil {
		started["writer"] = "agent_program"
		started["account_id"] = program.AccountID
	}
	prepared.Started = started
	prepared.Run = func() conversation.CompactResultMsg {
		return s.runExclusiveCompaction(ctx, operationID, agentID, trigger, started, admitQueued, program)
	}
	s.compactionMu.Lock()
	if s.closing.Load() != 0 || s.compactionCancel != nil {
		s.compactionMu.Unlock()
		cancel()
		return PreparedCompaction{}, false
	}
	s.compactionCancel = cancel
	s.compactionRun = prepared.Run
	s.compactionID = operationID
	s.compactionAgent = agentID
	s.compactionStarted = false
	s.compactionSealed, s.compactionStopping = false, false
	s.compactionWg.Add(1)
	s.compactionMu.Unlock()

	return prepared, true
}

// compactionIdentity is the connection expected to write a checkpoint with
// trigger: Errand for the user's /compact; for other triggers the provider
// while it holds the conversation in its cache, otherwise Errand. The record
// names the writer that actually finished.
func (s *Session) compactionIdentity(agentID, trigger string) (providerID, accountID, modelID string) {
	if s.cfg == nil {
		return "", "", ""
	}
	effectiveCfg := s.cfg
	if s.runtimeProfile != nil {
		effectiveCfg = s.runtimeProfile.EffectiveConfig(agentID)
	}
	main := effectiveCfg.ActiveDefaultCategory()
	if p, err := effectiveCfg.providerForCategory(main); err == nil && p.UsesNativeCompaction() &&
		(trigger != turnloop.CompactionTriggerManual || effectiveCfg.Agents.Compaction.Manual == setting.CompactionManualAutomatic) {
		s.msgsMu.Lock()
		warm := turnloop.ProviderCompactionWorthwhile(p, main.Model, s.activeContext)
		s.msgsMu.Unlock()
		if warm {
			return p.ID, p.AccountID, main.Model
		}
	}
	compactionCfg := effectiveCfg.CategoryConfig(CategoryErrand)
	return effectiveCfg.providerIDForAccount(compactionCfg.AccountID), compactionCfg.AccountID, compactionCfg.Model
}

// releaseUnstartedCompaction withdraws a registration whose Run never began.
func (s *Session) releaseUnstartedCompaction(operationID string) bool {
	s.compactionMu.Lock()
	defer s.compactionMu.Unlock()
	if s.compactionID != operationID || s.compactionCancel == nil || s.compactionStarted {
		return false
	}
	s.releaseCompactionLocked()
	s.compactionWg.Done()
	return true
}

func (s *Session) releaseCompactionLocked() {
	s.compactionCancel()
	s.compactionCancel, s.compactionRun = nil, nil
	s.compactionID, s.compactionAgent = "", ""
	s.compactionStarted, s.compactionSealed, s.compactionStopping = false, false, false
}

// sealCompaction arbitrates Stop against the terminal result, before the
// checkpoint transaction starts. Never hold the Stop lock across database I/O.
func (s *Session) sealCompaction() bool {
	s.compactionMu.Lock()
	defer s.compactionMu.Unlock()
	s.compactionSealed = true
	return s.compactionStopping
}

// runExclusiveCompaction waits for exclusive context ownership (a finishing or
// stopping turn releases it), then compacts the settled context.
func (s *Session) runExclusiveCompaction(
	ctx context.Context,
	operationID, agentID, trigger string,
	started map[string]any,
	admitQueued bool,
	program *turnloop.ProgramCompactor,
) (result conversation.CompactResultMsg) {
	s.compactionMu.Lock()
	if s.compactionID != operationID || s.compactionCancel == nil || s.compactionStarted {
		s.compactionMu.Unlock()
		return conversation.CompactResultMsg{OperationID: operationID, Cancelled: true}
	}
	s.compactionStarted = true
	s.compactionMu.Unlock()
	gateHeld := false
	defer func() {
		completed := (result.After > 0 || program != nil) && result.Error == "" && !result.Cancelled
		// Release admission and settle the queue as one boundary. A tail
		// cannot miss both its own idle wake and the completion wake.
		s.queueMu.Lock()
		if completed {
			s.queueHold = queueReady
		} else if result.Error != "" && len(s.queued) != 0 && s.queueHold != queueNeedsCancellation {
			if s.queueHold == queueReady {
				s.holdQueueLocked(queueNeedsCompaction)
			}
			result.Error += " " + string(errQueueHeld)
		}
		s.compactionMu.Lock()
		if s.compactionID == operationID {
			if result.Error != "" && !s.compactionStopping {
				s.queueEpoch++
			}
			s.releaseCompactionLocked()
		}
		s.compactionMu.Unlock()
		s.queueMu.Unlock()
		if gateHeld {
			s.turnGate.Unlock()
		}
		s.compactionWg.Done()
		// Only a committed checkpoint may wake waiting input.
		if completed && admitQueued {
			go s.AdmitQueuedInputs(agentID)
		}
	}()
	emit := s.compactionEmitter(agentID, nil)
	emit(turnloop.AgentEvent{Type: "context_compaction_started", Data: started})
	s.queueMu.Lock()
	retryStop := s.queueHold == queueNeedsCancellation
	s.queueMu.Unlock()
	if retryStop {
		s.CancelCompactionOperation(agentID, operationID)
	}
	if err := s.turnGate.LockContext(ctx); err != nil {
		return s.finishManualCompactionError(ctx, emit, operationID, trigger, turnloop.CompactResult{}, err)
	}
	gateHeld = true

	if program != nil {
		current, _ := s.programCompactor(agentID)
		if current != program {
			return s.finishManualCompactionError(ctx, emit, operationID, trigger, turnloop.CompactResult{}, usertext.InputError(noProgramCompact))
		}
		if err := program.Run(ctx); err != nil {
			return s.finishManualCompactionError(ctx, emit, operationID, trigger, turnloop.CompactResult{}, err)
		}
		if s.sealCompaction() || ctx.Err() != nil {
			return s.finishManualCompactionError(ctx, emit, operationID, trigger, turnloop.CompactResult{}, context.Canceled)
		}
		emit(turnloop.AgentEvent{Type: "context_compacted", Data: maps.Clone(started)})
		return conversation.CompactResultMsg{OperationID: operationID, Desc: "The agent ran /compact."}
	}
	s.msgsMu.Lock()
	active := append([]provider.ChatMessage(nil), s.activeContext...)
	revision := s.contextRevision
	generation := s.contextGeneration
	s.msgsMu.Unlock()
	if s.db != nil {
		state, found, err := sessiondb.LoadContextState(s.db, s.sessionID, s.sessionID)
		if err != nil {
			return s.finishManualCompactionError(ctx, emit, operationID, trigger, turnloop.CompactResult{}, fmt.Errorf("load current context: %w", err))
		}
		if found {
			revision, generation = state.Revision, state.Generation
			active = append([]provider.ChatMessage(nil), state.Messages...)
			s.msgsMu.Lock()
			s.contextRevision, s.contextGeneration, s.contextReason = state.Revision, state.Generation, state.Reason
			s.activeContext = append([]provider.ChatMessage(nil), state.Messages...)
			s.msgsMu.Unlock()
		}
	}
	if len(active) == 0 {
		if s.sealCompaction() || ctx.Err() != nil {
			return s.finishManualCompactionError(ctx, emit, operationID, trigger, turnloop.CompactResult{}, context.Canceled)
		}
		emit(turnloop.AgentEvent{Type: "context_compaction_cancelled", Data: started})
		return conversation.CompactResultMsg{OperationID: operationID, Desc: compactionNothingText}
	}
	return s.runPreparedCompaction(ctx, operationID, agentID, trigger, active, revision, generation, len(active))
}

// startTurnEndCompaction runs a request the turn accepted but ended before
// taking: the turn finished, failed or was stopped. The caller still owns the
// turn, so no other turn can start between the turn's end and this
// registration.
func (s *Session) startTurnEndCompaction(agentID string, request manualCompaction, admitQueued bool) func() {
	operationID := request.id
	if request.note != "" { // The caller stopped before its next model step.
		s.settleDroppedCompaction(agentID, operationID)
		return func() {}
	}
	prepared, registered := s.registerCompaction(agentID, operationID, turnloop.CompactionTriggerManual, admitQueued, request.program)
	if !registered {
		s.settleDroppedCompaction(agentID, operationID)
		return func() {}
	}
	return func() {
		go func() {
			if result := prepared.Run(); result.Error != "" {
				s.logger.Warn("COMPACT", "turn_end_failed", "operation_id", operationID, "error", result.Error)
			}
		}()
	}
}

// isErrandSession reports whether this is the workspace's permanent Errand.
func (s *Session) isErrandSession() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.selectedMainAgent == CategoryErrand
}

// loopEndCompactionMinimumTokens is the least conversation (excluding the
// fixed system prompt and tools) worth a loop-end checkpoint. A smaller
// context is already about the size of a checkpoint plus its runtime
// continuity, so compacting it would not make Errand smaller. Only the work
// after the latest checkpoint counts: a loop that ended right after a /compact
// or a model-change handoff has nothing new to compact.
const loopEndCompactionMinimumTokens = 8192

func (s *Session) loopEndCompactionWorthwhile(agentID string) bool {
	model := ""
	if _, _, id := s.compactionIdentity(agentID, turnloop.CompactionTriggerLoopEnd); id != "" {
		model = id
	}
	s.msgsMu.Lock()
	defer s.msgsMu.Unlock()
	start := 0
	for i, m := range s.activeContext {
		if m.Origin == provider.OriginCheckpoint {
			start = i + 1
		}
	}
	total := 0
	for _, m := range s.activeContext[start:] {
		if total += provider.EstimateMessageTokens(m, model); total >= loopEndCompactionMinimumTokens {
			return true
		}
	}
	return false
}

// compactionPolicy is the saved choice for every agent.
func (s *Session) compactionPolicy(agentID string) setting.Compaction {
	cfg := s.cfg
	if s.runtimeProfile != nil {
		cfg = s.runtimeProfile.EffectiveConfig(agentID)
	}
	if cfg == nil {
		return setting.Compaction{}
	}
	return cfg.Agents.Compaction
}

// startLoopEndCompaction compacts the workspace Errand after its agentic loop
// ends naturally. Errand is permanent, so each finished loop leaves a small
// checkpoint instead of a growing transcript. Like a requested compaction it
// registers while the finishing turn still owns admission. A compaction that
// is already registered (a human /compact) makes this one unnecessary.
func (s *Session) startLoopEndCompaction(agentID string) func() {
	if s.compactionPolicy(agentID).ErrandAfterWork == setting.CompactionPartOff || !s.loopEndCompactionWorthwhile(agentID) {
		return func() {}
	}
	prepared, registered := s.registerCompaction(agentID, newCompactionOperationID(), turnloop.CompactionTriggerLoopEnd, true, nil)
	if !registered {
		return func() {}
	}
	return func() {
		go func() {
			if result := prepared.Run(); result.Error != "" {
				s.logger.Warn("COMPACT", "loop_end_failed", "operation_id", prepared.OperationID, "error", result.Error)
			}
		}()
	}
}

// settleDroppedCompaction records a requested compaction that cannot run (the
// session is closing, or the turn parked for recovery), so the request never
// vanishes.
func (s *Session) settleDroppedCompaction(agentID, operationID string) {
	if operationID == "" {
		return
	}
	s.compactionEmitter(agentID, nil)(turnloop.AgentEvent{Type: "context_compaction_cancelled", Data: compactionLifecycleData(operationID, "requested", "root", 0, 0, 0, 0)})
}

// compactionEmitter persists a compaction lifecycle event and delivers it to
// every shell. usageModel prices extraction usage when the caller has one.
func (s *Session) compactionEmitter(agentID string, usageModel *string) func(turnloop.AgentEvent) {
	sender := s.orchestratorSender(agentID)
	return func(event turnloop.AgentEvent) {
		event.AgentID = agentID
		if err := s.persistCompactionEvent(s.db, s.sessionID, agentID, event); err != nil {
			s.logger.Warn("COMPACT", "lifecycle_persist_failed", "agent_id", agentID, "error", err.Error())
		}
		if event.Type == "usage" && usageModel != nil {
			s.processUsageEvent(event.Data, *usageModel, agentID, "")
		}
		if sender != nil {
			sender.SendAgentEventWithID(event.Type, event.Data, agentID)
		}
	}
}

func (s *Session) stopCompactionForClose() {
	if s == nil {
		return
	}
	s.compactionMu.Lock()
	if s.compactionCancel == nil {
		s.compactionMu.Unlock()
		return
	}
	if !s.compactionStarted && s.compactionStopping {
		// Stop already won. Take the unstarted worker's place so Close
		// cannot resurrect its messages. Run claims the operation once.
		run := s.compactionRun
		s.compactionMu.Unlock()
		run()
		return
	}
	if !s.compactionStarted {
		s.releaseCompactionLocked()
		s.compactionWg.Done()
	} else {
		s.compactionCancel()
	}
	s.compactionMu.Unlock()
}

func (s *Session) runPreparedCompaction(
	ctx context.Context,
	operationID, agentID, trigger string,
	active []provider.ChatMessage,
	revision uint64,
	generation uint64,
	beforeMessages int,
) conversation.CompactResultMsg {
	s.logger.Info("COMPACT", "manual_request", "operation_id", operationID)
	// The checkpoint covers the complete current source; an older background
	// preparation can never be adopted after it.
	s.precompactionMu.Lock()
	slot := s.precompaction[agentID]
	s.precompactionMu.Unlock()
	slot.Discard()
	usageModel := ""
	emit := s.compactionEmitter(agentID, &usageModel)

	if s.cfg == nil {
		return s.finishManualCompactionError(ctx, emit, operationID, trigger, turnloop.CompactResult{}, errors.New("session configuration is unavailable"))
	}
	effectiveCfg := s.cfg
	if s.runtimeProfile != nil {
		effectiveCfg = s.runtimeProfile.EffectiveConfig(agentID)
	}
	activeCfg := effectiveCfg.ActiveDefaultCategory()
	compactionCfg := effectiveCfg.CategoryConfig(CategoryErrand)
	main, err := effectiveCfg.providerForCategory(activeCfg)
	if err != nil {
		return s.finishManualCompactionError(ctx, emit, operationID, trigger, turnloop.CompactResult{}, err)
	}
	extractor, configErr := effectiveCfg.providerForCategory(compactionCfg)
	if configErr != nil {
		if main.CompactionMethod() == provider.CompactionErrandOnly {
			return s.finishManualCompactionError(ctx, emit, operationID, trigger, turnloop.CompactResult{}, configErr)
		}
		extractor = main
	}
	usageModel = extractor.Model
	compactAgent := s.newAgent(extractor, effectiveCfg.IsMultiAgentEnabled(), extractor.InputModalities(extractor.Model))
	compactAgent.NativeCompactionProvider = main
	policy := effectiveCfg.Agents.Compaction
	compactAgent.NoWorkRecord = policy.WorkRecord == setting.CompactionPartOff
	compactAgent.ManualFollowsWriter = policy.Manual == setting.CompactionManualAutomatic
	if configErr == nil && (trigger != turnloop.CompactionTriggerManual || !compactAgent.ManualFollowsWriter) {
		compactAgent.UseErrandCheckpointWriter()
	}
	compactAgent.CompactionTargetOutput = activeCfg.ModelMaxOutput
	compactAgent.CompactionConfigError = configErr
	compactAgent.AgentID = turnloop.AgentID(agentID)
	compactAgent.TurnGeneration = generation + 1
	compactAgent.CompactionTargetModel = activeCfg.Model
	compactAgent.CompactionTargetWindow = main.ContextWindow(activeCfg.Model)
	compactAgent.MaxOutputTokens = compactionCfg.ModelMaxOutput
	_, agentProfile := activeProfileCfg(effectiveCfg)
	compactAgent.CompactionAgentProfile = agentProfile + "/" + CategoryErrand
	compactAgent.ContextCompactionPercent, compactAgent.CompactionRetentionTokens = effectiveCfg.compactionChoice(activeCfg.ContextCompactionPercent, activeCfg.ContextRetentionTokens)
	compactAgent.PrepareCompaction = func(source turnloop.CompactionSource) error {
		var err error
		revision, err = s.beginRootCompaction(agentID, source)
		return err
	}
	optionsFor := func(cfg *Config) rootprompt.RootOptions {
		return s.rootOptions(cfg, cfg.IsMultiAgentEnabled(), s.PlanMode(), compactAgent.Provider, cfg.ActiveDefaultCategory().Model, compactAgent.WorkDir)
	}
	epoch := newRootPromptEpoch(optionsFor(effectiveCfg), max(1, generation)+1)
	result, err := compactAgent.CompactWithRequestID(ctx, active, epoch.base, operationID, trigger, emit)
	if err != nil {
		return s.finishManualCompactionError(ctx, emit, operationID, trigger, result, err)
	}

	commitData := compactionLifecycleData(operationID, trigger, "root", compactionStageCount, compactionStageCount, result.BeforeTokens, result.AfterTokens)
	commitData["context_window"] = result.ContextWindow
	commitData["provider_id"] = result.ProviderID
	commitData["account_id"] = result.AccountID
	commitData["model_id"] = result.ModelID
	commitData["writer"] = result.Writer
	emit(turnloop.AgentEvent{Type: "context_compaction_committing", Data: maps.Clone(commitData)})
	if generation == 0 {
		generation = 1
	}
	nextGeneration := generation + 1
	s.msgsMu.Lock()
	contextUnchanged := s.contextGeneration == generation || s.contextGeneration == 0
	s.msgsMu.Unlock()
	if !contextUnchanged {
		return s.finishManualCompactionError(ctx, emit, operationID, trigger, result, errors.New("active context changed before commit"))
	}
	// A settings save can finish while extraction is running. The new base is
	// the contract at adoption, not the one the extractor started with.
	if s.runtimeProfile != nil {
		effectiveCfg = s.runtimeProfile.EffectiveConfig(agentID)
	}
	if current := optionsFor(effectiveCfg); current != epoch.baseOptions {
		epoch = newRootPromptEpoch(current, nextGeneration)
	}
	record := compactionRecordFromData(s.sessionID, agentID, sessiondb.CompactionCompleted, commitData)
	record.Audit = result.Audit
	if s.sealCompaction() || ctx.Err() != nil {
		return s.finishManualCompactionError(ctx, emit, operationID, trigger, result, context.Canceled)
	}
	var releaseQueue *sessiondb.RuntimeStateUpdate
	s.queueMu.Lock()
	if s.queueHold == queueNeedsCompaction {
		releaseQueue = &sessiondb.RuntimeStateUpdate{Key: sessiondb.QueueHoldKey, Value: []byte{}}
	}
	s.queueMu.Unlock()
	s.msgsMu.Lock()
	_, err = s.publishRootContext(sessiondb.ContextPublication{
		SessionID: s.sessionID, AgentID: s.sessionID, RuntimeAgentID: agentID, ExpectedRevision: revision,
		Mutation:   sessiondb.ContextMutation{Replace: &sessiondb.ContextReplacement{Generation: nextGeneration, Reason: trigger + "_compaction", Messages: canonicalContextMessages(recoveryArchiveMessages(result.Messages))}},
		Compaction: &record, ArchivePrevious: true, RuntimeState: releaseQueue,
	})
	if err == nil {
		// The serving agent loads guidance for its own model budget and active paths.
		s.promptEpoch = epoch
	}
	s.msgsMu.Unlock()
	if err != nil {
		return s.finishManualCompactionError(ctx, emit, operationID, trigger, result, fmt.Errorf("persist compacted context: %w", err))
	}

	// This operation ran outside the turn loop. Its next run must not
	// inherit a growth margin or deferral from the replaced generation.
	s.closePrecompaction(agentID)
	commitData["committed_at"] = record.EndedAt.UnixNano()
	commitData["audit"] = result.Audit
	emit(turnloop.AgentEvent{Type: "context_compacted", Data: commitData})
	s.logger.Info("COMPACT", "manual_complete", "operation_id", operationID, "before_tokens", result.BeforeTokens, "after_tokens", result.AfterTokens, "writer", result.Writer, "audit", result.Audit)
	// The boundary row and the activity strip report the result; a second
	// notice would repeat it.
	return conversation.CompactResultMsg{Before: beforeMessages, After: len(result.Messages), OperationID: operationID}
}

func (s *Session) finishManualCompactionError(
	ctx context.Context,
	emit func(turnloop.AgentEvent),
	operationID, trigger string,
	result turnloop.CompactResult,
	err error,
) conversation.CompactResultMsg {
	data := compactionLifecycleData(operationID, trigger, "root", result.StageIndex, result.Completed, result.BeforeTokens, 0)
	data["stage_label"] = result.StageName
	data["retry"] = result.RetryAttempt
	data["provider_id"] = result.ProviderID
	data["account_id"] = result.AccountID
	data["model_id"] = result.ModelID
	data["writer"] = result.Writer
	if s.sealCompaction() {
		record := compactionRecordFromData(s.sessionID, s.compactionAgent, sessiondb.CompactionCancelled, data)
		rows, saveErr := s.cancelCompactionQueue(record)
		if saveErr != nil {
			s.logger.Warn("COMPACT", "queue_cancel_failed", "operation_id", operationID, "error", saveErr.Error())
			data["error"] = string(errQueueCancel)
			emit(turnloop.AgentEvent{Type: "context_compaction_failed", Data: data})
			return conversation.CompactResultMsg{OperationID: operationID, Error: string(errQueueCancel)}
		}
		// One terminal publication: no observer can see a cancelled boundary
		// with a still-executable tail. Persistence already committed above.
		data["cancelled_inputs"] = rows
		if sender := s.orchestratorSender(record.AgentID); sender != nil {
			sender.SendAgentEventWithID("context_compaction_cancelled", data, record.AgentID)
		}
		return conversation.CompactResultMsg{OperationID: operationID, Cancelled: true}
	}
	if ctx.Err() != nil || errors.Is(err, context.Canceled) {
		emit(turnloop.AgentEvent{Type: "context_compaction_cancelled", Data: data})
		return conversation.CompactResultMsg{OperationID: operationID, Cancelled: true}
	}
	reason := turnloop.CompactionErrorText(err)
	data["error"] = reason
	emit(turnloop.AgentEvent{Type: "context_compaction_failed", Data: data})
	return conversation.CompactResultMsg{
		Error:       "Compaction failed. Crude kept the original context. " + reason,
		OperationID: operationID,
	}
}

// HandleCompact compacts the session transcript and returns the result message.
func (s *Session) HandleCompact() conversation.CompactResultMsg {
	id := s.sessionID
	if owner := s.liveOrchestrator(); owner != nil {
		id = owner.ID
	}
	prepared, result := s.PrepareCompaction(id)
	if prepared.Run == nil {
		return result
	}
	return prepared.Run()
}

func (s *Session) CancelCompaction(agentID string) bool {
	return s.cancelCompaction(agentID, "")
}

// CancelCompactionOperation stops precisely the exclusive operation the user
// saw. The previous turn or another registration is never the target.
func (s *Session) CancelCompactionOperation(agentID, operationID string) bool {
	if agentID == "" || operationID == "" {
		return false
	}
	return s.cancelCompaction(agentID, operationID)
}

func (s *Session) cancelCompaction(agentID, operationID string) bool {
	if s == nil {
		return false
	}
	s.compactionMu.Lock()
	defer s.compactionMu.Unlock()
	if s.compactionCancel == nil || s.compactionSealed || s.compactionStopping || (agentID != "" && s.compactionAgent != agentID) ||
		(operationID != "" && s.compactionID != operationID) {
		return false
	}
	// Hard shutdown and transport cancellation preserve the queue. Only a
	// Stop addressed to this owner withdraws the waiting sends.
	if agentID != "" {
		s.compactionStopping = true
		s.queueEpoch++
	}
	s.compactionCancel()
	return true
}

func (s *Session) compactionActive(agentID string) bool {
	if s == nil {
		return false
	}
	s.compactionMu.Lock()
	defer s.compactionMu.Unlock()
	return s.compactionCancel != nil && (agentID == "" || s.compactionAgent == agentID)
}

func (s *Session) persistCompactionEvent(db *sql.DB, sessionID, agentID string, event turnloop.AgentEvent) error {
	state := ""
	switch event.Type {
	case "context_compaction_started":
		state = sessiondb.CompactionPreparing
	case "context_compaction_stage":
		state = sessiondb.CompactionExtracting
	case "context_compaction_retrying":
		state = sessiondb.CompactionRetrying
	case "context_compaction_committing":
		state = sessiondb.CompactionCommitting
	case "context_compacted":
		// Native context publication commits its own record. An agent program
		// changes only its own context, not Crude's local transcript.
		data, _ := event.Data.(map[string]any)
		if data["writer"] != "agent_program" {
			return nil
		}
		state = sessiondb.CompactionCompleted
	case "context_compaction_cancelled":
		state = sessiondb.CompactionCancelled
	case "context_compaction_failed":
		state = sessiondb.CompactionFailed
	default:
		return nil
	}
	data, ok := event.Data.(map[string]any)
	if !ok {
		return nil
	}
	record := compactionRecordFromData(sessionID, agentID, state, data)
	if record.OperationID == "" {
		return nil
	}
	return sessiondb.SaveCompactionRecord(db, record)
}

func compactionRecordFromData(sessionID, agentID, state string, data map[string]any) sessiondb.CompactionRecord {
	now := time.Now()
	record := sessiondb.CompactionRecord{
		OperationID: compactionEventString(data, "request_id"), SessionID: sessionID, AgentID: agentID,
		Trigger: compactionEventString(data, "trigger"), Role: compactionEventString(data, "role"), State: state,
		ProviderID: compactionEventString(data, "provider_id"), AccountID: compactionEventString(data, "account_id"), ModelID: compactionEventString(data, "model_id"),
		Writer:    compactionEventString(data, "writer"),
		StageName: compactionEventString(data, "stage_name"), StageIndex: compactionEventInt(data, "stage"),
		CompletedStages: compactionEventInt(data, "completed_stages"), StageCount: compactionEventInt(data, "stage_count"),
		RetryAttempt: compactionEventInt(data, "retry"), RetryLimit: compactionEventInt(data, "retry_limit"),
		BeforeTokens: compactionEventInt(data, "before_tokens"), AfterTokens: compactionEventInt(data, "after_tokens"),
		ContextWindow: compactionEventInt(data, "context_window"), Error: compactionEventString(data, "error"),
		StartedAt: now, UpdatedAt: now,
	}
	if sessiondb.IsCompactionTerminal(state) {
		record.EndedAt = now
	}
	return record
}

func compactionLifecycleData(operationID, trigger, role string, stage, completed, before, after int) map[string]any {
	return map[string]any{
		"request_id": operationID, "trigger": trigger, "role": role,
		"stage": stage, "completed_stages": completed, "stage_count": compactionStageCount,
		"retry_limit": compactionRetryLimit, "before_tokens": before, "after_tokens": after,
	}
}

func compactionEventString(data map[string]any, key string) string {
	value, _ := data[key].(string)
	return value
}

func compactionEventInt(data map[string]any, key string) int {
	switch value := data[key].(type) {
	case int:
		return value
	case int64:
		return int(value)
	case float64:
		return int(value)
	default:
		return 0
	}
}

func (s *Session) commitRootCompaction(agentID string, revision uint64, commit turnloop.CompactionCommit, epoch *rootPromptEpoch) error {
	s.msgsMu.Lock()
	defer s.msgsMu.Unlock()
	generation := s.contextGeneration
	if generation == 0 {
		generation = 1
	}
	nextGeneration := generation + 1
	data := compactionLifecycleData(commit.RequestID, commit.Trigger, commit.Role, compactionStageCount, compactionStageCount, commit.BeforeTokens, commit.AfterTokens)
	data["context_window"] = commit.ContextWindow
	data["provider_id"] = commit.ProviderID
	data["account_id"] = commit.AccountID
	data["model_id"] = commit.ModelID
	data["writer"] = commit.Writer
	record := compactionRecordFromData(s.sessionID, agentID, sessiondb.CompactionCompleted, data)
	record.Audit = commit.Audit
	record.EndedAt, record.UpdatedAt = commit.CommittedAt, commit.CommittedAt
	next := requestPrefix{Generation: nextGeneration, Guidance: commit.Guidance}
	if epoch != nil {
		next.Root = epoch.saved(nil)
	}
	prefix, err := next.update()
	if err != nil {
		return err
	}
	_, err = s.publishRootContext(sessiondb.ContextPublication{
		SessionID: s.sessionID, AgentID: s.sessionID, RuntimeAgentID: agentID, ExpectedRevision: revision,
		Mutation:   sessiondb.ContextMutation{Replace: &sessiondb.ContextReplacement{Generation: nextGeneration, Reason: "automatic_compaction", Messages: canonicalContextMessages(recoveryArchiveMessages(commit.Messages))}},
		Compaction: &record, ArchivePrevious: true, RuntimeState: prefix,
	})
	if err == nil && epoch != nil {
		epoch.generation = nextGeneration
		s.promptEpoch = *epoch
	}
	return err
}

func (s *Session) beginRootCompaction(agentID string, source turnloop.CompactionSource) (uint64, error) {
	s.msgsMu.Lock()
	defer s.msgsMu.Unlock()
	revision := s.contextRevision
	generation := s.contextGeneration
	if generation == 0 {
		generation = 1
	}
	messages := canonicalContextMessages(recoveryArchiveMessages(source.Messages))
	if !retainsContextSource(messages, s.activeContext) {
		return 0, errors.New("compaction source does not retain current context")
	}
	data := compactionLifecycleData(source.RequestID, source.Trigger, source.Role, 0, 0, source.BeforeTokens, 0)
	data["context_window"] = source.ContextWindow
	data["provider_id"] = source.ProviderID
	data["account_id"] = source.AccountID
	data["model_id"] = source.ModelID
	record := compactionRecordFromData(s.sessionID, agentID, sessiondb.CompactionPreparing, data)
	record.Audit = source.Audit
	state, err := s.publishRootContext(sessiondb.ContextPublication{
		SessionID: s.sessionID, AgentID: s.sessionID, RuntimeAgentID: agentID, ExpectedRevision: revision,
		Mutation:   sessiondb.ContextMutation{Replace: &sessiondb.ContextReplacement{Generation: generation, Reason: "compaction_source", Messages: messages}},
		Compaction: &record,
	})
	if err != nil {
		return 0, err
	}
	return state.Revision, nil
}

func (s *Session) CompactionRecords(agentID string) []sessiondb.CompactionRecord {
	if s == nil || s.db == nil {
		return nil
	}
	records, err := sessiondb.ListCompactionRecords(s.db, s.sessionID, agentID)
	if err != nil {
		s.logger.Warn("COMPACT", "lifecycle_load_failed", "agent_id", agentID, "error", err.Error())
		return nil
	}
	return records
}

const noProgramCompact = "This agent does not offer /compact in its current session. Check its commands."

func programAvailable(program *turnloop.ProgramCompactor, accountID string) bool {
	return program != nil && program.AccountID == accountID && program.Available != nil && program.Run != nil && program.Available()
}

// programCompactor distinguishes a model from an agent program which has
// not advertised /compact. Never send the latter a synthetic user message.
func (s *Session) programCompactor(id string) (*turnloop.ProgramCompactor, bool) {
	cfg := s.cfg
	if s.runtimeProfile != nil {
		cfg = s.runtimeProfile.EffectiveConfig(id)
	}
	if cfg == nil {
		return nil, false
	}
	accountID := cfg.rootInferenceCategory().AccountID
	account, ok := cfg.account(accountID)
	if !ok || account.Connection.APIStandard != provider.AgentProtocolID {
		return nil, false
	}
	s.orchMu.Lock()
	o := s.orchestrators[id]
	s.orchMu.Unlock()
	if o != nil {
		if program := o.programCompact.Load(); programAvailable(program, accountID) {
			return program, true
		}
	}
	return nil, true
}

func staleCompactTarget() (PreparedCompaction, conversation.CompactResultMsg) {
	return PreparedCompaction{}, conversation.CompactResultMsg{Error: "This agent changed runs. Check agent_list before you try again."}
}
