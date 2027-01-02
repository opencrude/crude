package session

import (
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"crude/workspace/localhistory"

	"crude/agent/collaboration"
	"crude/agent/docconv"
	rootprompt "crude/agent/prompt"
	"crude/agent/provider"
	"crude/agent/safety"
	"crude/agent/sessiondb"
	"crude/agent/tools"
	"crude/agent/turnloop"
	"crude/agent/worktree"
	"crude/internal/logger"
	"crude/types/attachment"
	captypes "crude/types/capability"
	"crude/types/conversation"
	recoverytypes "crude/types/recovery"
	"crude/types/toolresult"
	"crude/workspace/fileio"
)

func (s *Session) RunOrchestrator(o *Orchestrator, sender EventSender, initialized func()) {
	defer initialized()
	l := s.logger
	l.Info("SESSION", "run_start", "orchestrator_id", o.ID)
	s.sender = sender
	s.observeCommandOutcomes(s.asyncMgr, o.ID, "")
	defer s.detachCollaborator(context.Background(), o.ID)
	_ = s.reconcileCollaborationAdmissions(s.db, o.ID) // Registration already validated takeover receipts.
	const collaborationPollInterval = 500 * time.Millisecond
	var passiveRetryAt time.Time
	if err := s.admitPassiveCollaboration(o, sender); err != nil {
		passiveRetryAt = time.Now().Add(collaborationPollInterval)
		l.Warn("COLLAB", "passive_recovery_deferred", "agent_id", o.ID, "error", err.Error())
	}

	initialized()
	var collaborationNotifications <-chan struct{}
	unsubscribeCollaboration := func() {}
	if store := s.CollaborationStore(); store != nil {
		collaborationNotifications, unsubscribeCollaboration = store.Subscribe()
	}
	defer unsubscribeCollaboration()
	collaborationPoll := time.NewTicker(collaborationPollInterval)
	defer collaborationPoll.Stop()
	startCollaborationTurn := func() bool {
		release, ok := s.beginIdleWork()
		if !ok {
			return false
		}
		defer release()
		if o.RuntimeEpoch == 0 || o.TurnActive() || o.closing.Load() || s.closing.Load() != 0 || s.compactionActive(o.ID) {
			return false
		}
		s.recoveryMu.Lock()
		_, parked := s.pendingRecoveries[o.ID]
		s.recoveryMu.Unlock()
		if parked || time.Now().Before(passiveRetryAt) {
			return false
		}
		if o.passiveThrough.Load() != 0 {
			// Reservation release also notifies this loop; failed storage must not
			// turn its own notifications into an unbounded retry/wake cycle.
			if err := s.admitPassiveCollaboration(o, sender); err != nil {
				passiveRetryAt = time.Now().Add(collaborationPollInterval)
				return false
			}
			passiveRetryAt = time.Time{}
		}
		deliveries, err := s.reserveCollaboration(context.Background(), o.ID, o.RuntimeEpoch, 1)
		if err != nil {
			if !errors.Is(err, collaboration.ErrUnavailable) {
				l.Warn("COLLAB", "idle_reserve_failed", "agent_id", o.ID, "error", err.Error())
			}
			return false
		}
		if len(deliveries) == 0 {
			return false
		}
		passive, err := o.stoppedOutcome(deliveries[0].Event)
		if err != nil {
			s.releaseCollaborationReservations(o.ID, o.RuntimeEpoch, deliveries, "outcome owner unavailable")
			l.Warn("COLLAB", "outcome_owner_unavailable", "agent_id", o.ID, "error", err.Error())
			passiveRetryAt = time.Now().Add(collaborationPollInterval)
			return false
		}
		if passive {
			if err := s.commitPassiveDeliveries(o, sender, deliveries); err != nil {
				passiveRetryAt = time.Now().Add(collaborationPollInterval)
			}
			return false
		}
		if !deliveries[0].DispatchAllowed() || !o.SubmitCollaboration(collaborationInput(deliveries[0]), deliveries) {
			s.releaseCollaborationReservations(o.ID, o.RuntimeEpoch, deliveries, "target was not idle")
			return false
		}
		return true
	}

	// startGoalTurn continues an active goal when nothing else owns the agent:
	// collaboration deliveries and queued human input always go first.
	startGoalTurn := func() bool {
		release, ok := s.beginIdleWork()
		if !ok {
			return false
		}
		defer release()
		if o.RuntimeEpoch == 0 || o.TurnActive() || o.closing.Load() || s.closing.Load() != 0 {
			return false
		}
		// Serialize the one-use successor target against human reservations.
		s.reconsiderGoalHandover()
		s.admissionMu.Lock()
		defer s.admissionMu.Unlock()
		s.settingsOperationMu.Lock()
		defer s.settingsOperationMu.Unlock()
		input, ok := s.goalContinuation()
		if !ok {
			return false
		}
		submitted := o.SubmitInput(input)
		s.goalMu.Lock()
		if s.goalHandoverTarget != nil {
			if submitted {
				s.goalHandoverTarget = nil
			} else {
				_ = s.invalidateGoalHandoverLocked("The consumed handover could not admit its turn; recover manually.")
			}
		}
		s.goalMu.Unlock()
		return submitted
	}

	asyncPollingStop := make(chan struct{})
	defer close(asyncPollingStop)
	go func() {
		l.Debug("ASYNC", "poll_start", "interval", "1s")
		tick := time.NewTicker(1 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-tick.C:
				cmds := s.asyncMgr.List()
				// Attribute to this orchestrator: the TUI resolves the owning
				// session projection from the ID (empty IDs are dropped by
				// sessionProjectionForAgent, which kept the deck hidden forever).
				sender.SendAgentEventWithID("async_command_status", cmds, o.ID)
			case <-asyncPollingStop:
				l.Debug("ASYNC", "poll_stop")
				return
			}
		}
	}()

	for {
		restart := func() (restart bool) {
			defer func() {
				if recovered := recover(); recovered != nil {
					logger.RecoveredPanic("agent input service", recovered)
					restart = true
					l.Error("SESSION", "input_service_panic", "orchestrator_id", o.ID, "error", fmt.Sprintf("%v", recovered))
				}
			}()
			for {
				select {
				case <-o.stopCh:
					for {
						select {
						case request := <-o.inputCh:
							s.preserveUnstartedInput(request, o)
						default:
							l.Info("SESSION", "run_exit_closed", "orchestrator_id", o.ID)
							return false
						}
					}
				case request := <-o.inputCh:
					if o.closing.Load() {
						s.preserveUnstartedInput(request, o)
						l.Info("SESSION", "run_exit_closing", "orchestrator_id", o.ID)
						return false
					}
					if s.isHardCancelled() {
						s.clearHardCancel()
					}
					s.processTurnOrchestrator(request, o, sender, l)
				case <-collaborationNotifications:
					if startCollaborationTurn() || s.startLoopTurn(o, time.Now()) || startGoalTurn() {
						request := <-o.inputCh
						s.processTurnOrchestrator(request, o, sender, l)
					}
				case <-collaborationPoll.C:
					if startCollaborationTurn() || s.startLoopTurn(o, time.Now()) || startGoalTurn() {
						request := <-o.inputCh
						s.processTurnOrchestrator(request, o, sender, l)
					}
				case <-s.goalWake:
					if startCollaborationTurn() || s.startLoopTurn(o, time.Now()) || startGoalTurn() {
						request := <-o.inputCh
						s.processTurnOrchestrator(request, o, sender, l)
					}
				}
			}
		}()
		if !restart {
			return
		}
		if o.closing.Load() {
			l.Info("SESSION", "run_exit_closing", "orchestrator_id", o.ID)
			return
		}
	}
}

func (s *Session) processTurnOrchestrator(request turnRequest, o *Orchestrator, sender EventSender, l *logger.Logger) {
	if len(request.deliveries) > 0 && !request.deliveries[0].DispatchAllowed() {
		s.releaseCollaborationReservations(o.ID, o.RuntimeEpoch, request.deliveries, "automatic investigation paused")
		o.endTurn(request.generation)
		return
	}
	userInput := request.input
	ctx := request.ctx
	if !request.memoryPrepared {
		s.applyMemoryForTurn()
	}
	turnGeneration := request.generation
	sourceExecutionID := ""
	if userInput.ControlTarget != nil {
		sourceExecutionID = userInput.ControlTarget.ExecutionID
	}
	var persistedCycle *string
	if request.recovery != nil {
		persistedCycle = request.recovery.PlanningCycle
	}
	planningCycle, releasePlanTurn, cycleErr := s.capturePlanInvestigationTurn(ctx, persistedCycle, sourceExecutionID, userInput.InternalID)
	defer func() { releasePlanTurn() }()
	recoveryState := newRecoveryRunState(userInput, request.recovery)
	if request.recovery == nil {
		s.msgsMu.Lock()
		recoveryState.contextOwnerID = s.sessionID
		recoveryState.contextRevision = s.contextRevision
		recoveryState.contextGeneration = max(1, s.contextGeneration)
		recoveryState.contextReason = "run_recovery"
		recoveryState.archive = append([]provider.ChatMessage(nil), s.msgs...)
		if s.archive.tailOnly {
			prefix := s.archive.head
			recoveryState.archivePrefix = &prefix
		}
		recoveryState.active = append([]provider.ChatMessage(nil), s.activeContext...)
		s.msgsMu.Unlock()
	}
	var initialRecovery *recoverytypes.Status
	if request.recovery != nil && request.recovery.Status.ID != "" {
		status := request.recovery.Status
		initialRecovery = &status
	}
	supervisor, supervisorErr := s.newRecoverySupervisor(
		s.db, s.sessionID, o.ID, turnGeneration, recoveryState, initialRecovery, sender,
	)
	if supervisorErr != nil {
		l.Warn("RECOVERY", "supervisor_unavailable", "agent_id", o.ID, "error", supervisorErr.Error())
		o.endTurn(turnGeneration)
		s.loopTurnEnd(userInput, false, true, false, supervisorErr.Error())
		return
	}
	currentMsgID := newMessageID()
	if userInput.InternalID != "" {
		currentMsgID = userInput.InternalID
	}
	userInput.InternalID = currentMsgID
	s.msgsMu.Lock()
	if request.sessionTurn == 0 && request.retry {
		for i, message := range s.msgs {
			if message.InternalID == currentMsgID && i < len(s.msgTurns) {
				request.sessionTurn = s.msgTurns[i]
				break
			}
		}
	}
	if request.sessionTurn == 0 {
		request.sessionTurn = s.turnNumber + 1
	}
	s.turnNumber = max(s.turnNumber, request.sessionTurn)
	s.msgsMu.Unlock()
	recoveryState.setPending(userInput)
	locallyAdmitted := request.recovery != nil && request.recovery.InputAdmitted
	if !locallyAdmitted {
		// Submission is immutable even when subsequent reference preparation fails.
		userMsg := inputMessage(provider.NewTextMessage("user", userInput.Text), userInput)
		userMsg.InternalID = currentMsgID
		userMsg.DisplayContent = userInput.DisplayContent()
		createdAt := time.Now()
		meta := sessiondb.DisplayMeta{DisplayRole: "user", DisplayContent: userMsg.DisplayContent, TurnGeneration: turnGeneration}
		if userMsg.EffectiveVisibility() != provider.VisibilityConversation {
			// Runtime-started turns (goal continuations) are provider input,
			// never a human message in the transcript.
			meta = sessiondb.DisplayMeta{DisplayRole: "hidden_runtime_context", ContextOnly: true}
		}
		meta = canonicalizeDisplayMeta(userMsg, meta, "", len(s.msgs), createdAt)
		if len(request.deliveries) > 0 {
			// The collaboration event owns the canonical message identity, payload and
			// timestamp. The later admission transaction reuses this exact delta while
			// committing the receipt, so it is idempotent rather than a conflicting
			// second transcript author.
			userMsg = collaborationMessage(request.deliveries[0])
			currentMsgID = userMsg.InternalID
			userInput.InternalID = currentMsgID
			createdAt = request.deliveries[0].Event.CreatedAt
			meta = sessiondb.DisplayMeta{DisplayRole: "hidden_runtime_context", ContextOnly: true}
			if userMsg.EffectiveVisibility() == provider.VisibilityConversation {
				meta = sessiondb.DisplayMeta{DisplayRole: "user", DisplayContent: userMsg.DisplayContent}
			}
			meta = canonicalizeDisplayMeta(userMsg, meta, "", len(s.msgs), createdAt)
		}
		s.msgsMu.Lock()
		state, err := s.publishRootContext(sessiondb.ContextPublication{
			Mutation: sessiondb.ContextMutation{Append: []sessiondb.ContextMessageDelta{
				contextDelta(userMsg, meta, s.turnNumber, createdAt, o.ID),
			}},
		})
		if err == nil {
			s.msgs = append(s.msgs, userMsg)
			s.msgTurns = append(s.msgTurns, s.turnNumber)
			s.displayMetas = append(s.displayMetas, meta)
			s.createdAts = append(s.createdAts, createdAt.UnixNano())
		}
		archive := append([]provider.ChatMessage(nil), s.msgs...)
		active := append([]provider.ChatMessage(nil), state.Messages...)
		s.msgsMu.Unlock()
		if err != nil {
			l.Warn("INPUT", "local_admission_failed", "agent_id", o.ID)
			o.endTurn(turnGeneration)
			s.loopTurnEnd(userInput, false, true, false, err.Error())
			return
		}
		recoveryState.setInputAdmitted(true)
		recoveryState.snapshot(archive, active)
		recoveryState.setContext(s.sessionID, s.contextRevision, s.contextGeneration, s.contextReason)
	}
	turnFinished := false
	turnFinalState := sessiondb.TurnFailed
	recoveryParked := false
	var collaborationRun collaboration.Run
	executionRoot := s.WorkDir()
	finishTurn := func() error {
		if turnFinished {
			return nil
		}
		if ctx.Err() != nil && turnFinalState != sessiondb.TurnCompleted {
			turnFinalState = sessiondb.TurnInterrupted
		}
		if !recoveryParked && (turnFinalState == sessiondb.TurnCompleted || turnFinalState == sessiondb.TurnInterrupted) {
			state, outcome := collaboration.RunCancelled, "cancelled"
			if turnFinalState == sessiondb.TurnCompleted {
				state, outcome = collaboration.RunSucceeded, "completed"
			}
			if err := recoveryState.captureTerminalSettlement(terminalSettlementIntent{
				SessionID: s.sessionID, AgentID: o.ID, OwnerID: s.sessionID, Generation: turnGeneration, TurnState: turnFinalState, Stopped: ctx.Err() != nil,
				Run: collaboration.FinishRunRequest{RunID: collaborationRun.ID, AgentID: o.ID, RuntimeEpoch: o.RuntimeEpoch, ExpectedVersion: collaborationRun.Version, State: state, Outcome: outcome, ContextCommitID: currentMsgID},
			}); err != nil {
				return err
			}
			if err := supervisor.Persist(supervisor.CheckpointStatus()); err != nil {
				return err
			}
		}
		if s.db != nil {
			if err := sessiondb.FinishAgentTurn(s.db, s.sessionID, o.ID, turnGeneration, turnFinalState); err != nil {
				return err
			}
		}
		if collaborationRun.ID != "" {
			runState := collaboration.RunFailed
			outcome := "turn failed"
			switch turnFinalState {
			case sessiondb.TurnCompleted:
				runState, outcome = collaboration.RunSucceeded, "completed"
			case sessiondb.TurnInterrupted:
				runState, outcome = collaboration.RunCancelled, "cancelled"
				if recoveryParked && ctx.Err() == nil {
					runState, outcome = collaboration.RunInterrupted, "recovery pending"
				}
			}
			s.mu.Lock()
			store := s.collaborationStore
			s.mu.Unlock()
			if store == nil {
				return errors.New("root terminal collaboration store is unavailable")
			} else {
				_, expectedVersion := o.collaborationRunIdentity()
				if expectedVersion == 0 {
					expectedVersion = collaborationRun.Version
				}
				finished, err := finishCollaborationRun(store, collaboration.FinishRunRequest{
					RunID: collaborationRun.ID, AgentID: o.ID, RuntimeEpoch: o.RuntimeEpoch,
					ExpectedVersion: expectedVersion, State: runState,
					Outcome: outcome, ContextCommitID: currentMsgID,
				})
				if err != nil {
					return err
				} else {
					collaborationRun = finished
				}
			}
		}
		turnFinished = true
		s.revokeCapabilityRunFor(captypes.RuntimeActor{ID: o.ID, SessionID: s.sessionID, RunID: collaborationRun.ID, RuntimeEpoch: o.RuntimeEpoch, TurnGeneration: turnGeneration, ExecutionRoot: executionRoot}, userInput.ControlTarget)
		s.reconcileRootExecutionPins()
		return nil
	}
	// The goal settles after the unwind below has decided whether the turn
	// completed, failed, was stopped or parked for recovery.
	var goalProgress *goalTurn
	var turnFailure string
	var handoverSource goalHandoverSource
	var handoverNatural bool
	var handoverRevision uint64
	defer func() {
		// The turn context is always cancelled once the turn ends; only the
		// final state says whether the user stopped it.
		s.goalTurnEnd(goalProgress, turnFinalState == sessiondb.TurnInterrupted, turnFinalState == sessiondb.TurnFailed, turnFailure, recoveryParked)
		s.syncGoalPlanAccounting(nil)
		s.loopTurnEnd(userInput, turnFinalState == sessiondb.TurnInterrupted, turnFinalState == sessiondb.TurnFailed, recoveryParked, turnFailure)
		s.readyGoalHandover(handoverSource, collaborationRun, handoverRevision,
			handoverNatural && turnFinished && turnFinalState == sessiondb.TurnCompleted && !recoveryParked)
		s.goalMu.Lock()
		if s.goalHandoverSource.runID == handoverSource.runID {
			s.goalHandoverSource = goalHandoverSource{}
		}
		s.goalMu.Unlock()
	}()
	defer func() {
		// Parking during unwind must not advertise Retry while the old turn
		// still owns its reservation, nor publish between slot removal and
		// installing the exact passive checkpoint. Await's live wake path is
		// unaffected; only terminal unwind holds this emission until teardown.
		emit := supervisor.Emit
		var parkedEvents []turnloop.AgentEvent
		park := func(failure turnloop.RecoveryFailure) recoverytypes.Status {
			supervisor.Emit = func(event turnloop.AgentEvent) { parkedEvents = append(parkedEvents, event) }
			defer func() { supervisor.Emit = emit }()
			return supervisor.Park(failure)
		}
		if recovered := recover(); recovered != nil {
			logger.RecoveredPanic("agent turn", recovered)
			panicErr := fmt.Errorf("session turn panic: %v", recovered)
			l.Error("SESSION", "turn_panic", "agent_id", o.ID, "error", panicErr.Error())
			turnFinalState = sessiondb.TurnInterrupted
			recoveryParked = true
			if err := finishTurn(); err != nil {
				l.Warn("SESSION", "turn_state_finish_failed", "error", err.Error())
			}
			s.finishRecovery(o.ID, supervisor.IncidentID(), turnGeneration)
			status := park(turnloop.AttentionRecovery(turnloop.RecoveryFailurePanic, panicErr))
			checkpoint := recoveryState.checkpoint(status)
			s.parkRecovery(checkpoint)
		}
		if err := finishTurn(); err != nil {
			l.Warn("SESSION", "turn_state_finish_failed", "error", err.Error())
			status := park(turnloop.AttentionRecovery(turnloop.RecoveryFailureStorage, err))
			s.parkRecovery(recoveryState.checkpoint(status))
			recoveryParked = true
		}
		// A /compact this turn accepted but never reached on an early return
		// (a stop during settlement, a parked recovery) is not dropped
		// silently. After a stop it still compacts, like the ordinary end
		// below; a parked checkpoint owns the context, so it settles as a
		// cancelled row instead.
		launchCompaction := func() {}
		if requested := o.sealCompactionRequests(turnGeneration); requested.id != "" {
			if recoveryParked {
				s.settleDroppedCompaction(o.ID, requested.id)
			} else {
				launchCompaction = s.startTurnEndCompaction(o.ID, requested, false)
			}
		}
		releasePlanTurn()
		o.endTurn(turnGeneration)
		if !recoveryParked {
			s.finishRecovery(o.ID, supervisor.IncidentID(), turnGeneration)
		}
		for _, event := range parkedEvents {
			if emit != nil {
				emit(event)
			}
		}
		launchCompaction()
	}()
	recoverStep := func(kind turnloop.RecoveryFailureKind, operation func() error) bool {
		for {
			if err := operation(); err != nil {
				l.Warn("RECOVERY", "preflight_blocked", "agent_id", o.ID, "kind", kind, "error", err.Error())
				if !supervisor.Await(ctx, turnloop.AttentionRecovery(kind, err)) {
					if turnFinalState != sessiondb.TurnCompleted {
						turnFinalState = sessiondb.TurnInterrupted
					}
					settlementCtx, stopSettlement := context.WithCancel(context.WithoutCancel(ctx))
					defer stopSettlement()
					go func() {
						select {
						case <-o.stopCh:
							stopSettlement()
						case <-settlementCtx.Done():
						}
					}()
					for {
						// Stop cancels execution, not the mandatory terminal publisher.
						s.msgsMu.Lock()
						boundaryID := "turn-stopped:" + supervisor.IncidentID()
						var cancelErr error
						if !slices.ContainsFunc(s.activeContext, func(message provider.ChatMessage) bool { return message.InternalID == boundaryID }) {
							stamp := time.Now()
							boundary := provider.NewTextMessage("user", rootprompt.TurnStoppedBoundary())
							boundary.InternalID, boundary.Origin, boundary.Visibility = boundaryID, provider.OriginTurnStopped, provider.VisibilityContextOnly
							meta := canonicalizeDisplayMeta(boundary, sessiondb.DisplayMeta{}, "", len(s.msgs), stamp)
							_, cancelErr = s.publishRootContext(sessiondb.ContextPublication{Mutation: sessiondb.ContextMutation{
								Append: []sessiondb.ContextMessageDelta{contextDelta(boundary, meta, request.sessionTurn, stamp, o.ID)},
							}})
							if cancelErr == nil {
								s.msgs = append(s.msgs, boundary)
								s.msgTurns = append(s.msgTurns, request.sessionTurn)
								s.displayMetas = append(s.displayMetas, meta)
								s.createdAts = append(s.createdAts, stamp.UnixNano())
							}
						}
						if cancelErr == nil {
							recoveryState.snapshot(s.msgs, s.activeContext)
							recoveryState.setContext(s.sessionID, s.contextRevision, s.contextGeneration, s.contextReason)
						}
						s.msgsMu.Unlock()
						if cancelErr == nil {
							cancelErr = finishTurn()
						}
						if cancelErr == nil {
							cancelErr = supervisor.Cancel()
						}
						if cancelErr == nil {
							break
						}
						if !supervisor.Await(settlementCtx, turnloop.AttentionRecovery(turnloop.RecoveryFailureStorage, cancelErr)) {
							status := supervisor.Park(turnloop.AttentionRecovery(turnloop.RecoveryFailureStorage, cancelErr))
							s.parkRecovery(recoveryState.checkpoint(status))
							recoveryParked = true
							return false
						}
					}
					content, reason := "Cancelled.", "cancelled"
					if turnFinalState == sessiondb.TurnCompleted {
						content, reason = "Completed.", "end_turn"
					}
					source := &runtimeEventSource{ownerID: s.sessionID, agentID: o.ID, runID: collaborationRun.ID, runtimeEpoch: o.RuntimeEpoch, generation: turnGeneration}
					sendRuntimeEvent(sender, source.bind(turnloop.AgentEvent{Type: "done", Data: map[string]any{"content": content, "reason": reason}}))
					return false
				}
				continue
			}
			return true
		}
	}
	if cycleErr != nil && !recoverStep(turnloop.RecoveryFailureStorage, func() error {
		planningCycle, releasePlanTurn, cycleErr = s.capturePlanInvestigationTurn(ctx, persistedCycle, sourceExecutionID, userInput.InternalID)
		return cycleErr
	}) {
		return
	}
	if persistedCycle == nil {
		// The next-turn setting is not part of the submitted input. Freeze
		// the decision even for an ordinary turn and save it before preflight
		// or provider work can fail. A resumed turn reads this same decision.
		recoveryState.planningCycle = &planningCycle
	}
	if request.retry {
		s.msgsMu.Lock()
		recoveryState.snapshot(s.msgs, s.activeContext)
		recoveryState.setContext(s.sessionID, s.contextRevision, s.contextGeneration, s.contextReason)
		s.msgsMu.Unlock()
		if err := supervisor.BeginRetry(); err != nil &&
			!recoverStep(turnloop.RecoveryFailureStorage, func() error { return supervisor.BeginRetry() }) {
			return
		}
		recoveryState.appendContinuation(rootprompt.RecoveryInterrupted)
		if !recoverStep(turnloop.RecoveryFailureStorage, func() error {
			return supervisor.Persist(supervisor.CheckpointStatus())
		}) {
			return
		}
		request.recovery.Archive, request.recovery.ActiveContext = recoveryState.contexts()
	}
	if !request.retry && (!locallyAdmitted || persistedCycle == nil) {
		// Direct execution needs its first envelope. An admitted turn adds
		// only the policy it just captured to its existing envelope. Retry
		// already published the policy alongside its continuation above.
		if !recoverStep(turnloop.RecoveryFailureStorage, func() error {
			return s.persistPendingRecovery(supervisor)
		}) {
			return
		}
	}
	s.msgsMu.Lock()
	// Admission's immutable checkpoint may precede a journal control committed
	// before this execution starts. Reconcile that checkpoint with the live
	// publication owner; never install its older revision back into the owner.
	contextErr := s.reconcileRootRecoveryLocked(recoveryState)
	s.msgsMu.Unlock()
	if contextErr != nil && !recoverStep(turnloop.RecoveryFailureStorage, func() error {
		s.msgsMu.Lock()
		defer s.msgsMu.Unlock()
		return s.reconcileRootRecoveryLocked(recoveryState)
	}) {
		return
	}
	if !recoverStep(turnloop.RecoveryFailureStorage, func() error { return s.runBeforeTurn(ctx) }) {
		return
	}
	// A disabled or removed selected agent must not silently turn into Main Agent.
	var effectiveCfg *Config
	if !recoverStep(turnloop.RecoveryFailureConfiguration, func() error {
		effectiveCfg = s.runtimeProfile.EffectiveConfig(o.ID)
		if effectiveCfg == nil {
			return errors.New("session configuration is unavailable")
		}
		return effectiveCfg.ValidateSelectedAgent()
	}) {
		return
	}
	if !recoverStep(turnloop.RecoveryFailureStorage, func() error {
		if s.db == nil {
			return errors.New("session database is unavailable")
		}
		return sessiondb.BeginAgentTurn(s.db, s.sessionID, o.ID, turnGeneration, string(userInput.EffectiveOrigin()))
	}) {
		return
	}
	if store := s.CollaborationStore(); store != nil && o.RuntimeEpoch > 0 {
		requestID := ""
		if len(request.deliveries) > 0 {
			requestID = request.deliveries[0].Event.RequestID
		}
		origin := collaboration.OriginRuntime
		switch userInput.EffectiveOrigin() {
		case provider.OriginHuman, provider.OriginHumanSteering:
			origin = collaboration.OriginHuman
		case provider.OriginPeer:
			origin = collaboration.OriginPeer
		}
		var started collaboration.Run
		if !recoverStep(turnloop.RecoveryFailureStorage, func() error {
			var err error
			started, err = store.StartRun(ctx, collaboration.StartRunRequest{
				AgentID: o.ID, RuntimeEpoch: o.RuntimeEpoch, RequestID: requestID, Origin: origin,
			})
			return err
		}) {
			s.releaseCollaborationReservations(o.ID, o.RuntimeEpoch, request.deliveries, "run could not start")
			return
		}
		collaborationRun = started
		o.setCollaborationRun(started)
		s.observeCommandOutcomes(s.asyncMgr, o.ID, started.ID)
		defer s.observeCommandOutcomes(s.asyncMgr, o.ID, "")
	}

	if userInput.ControlTarget != nil && userInput.ControlTarget.ExecutionID != "" {
		if !recoverStep(turnloop.RecoveryFailureConfiguration, func() error {
			var err error
			executionRoot, err = s.pinRootExecution(ctx, userInput.ControlTarget.ExecutionID, worktree.Owner{AgentID: o.ID, RunID: collaborationRun.ID})
			return err
		}) {
			return
		}
	}

	// Use per-orchestrator effective config from runtime profile.
	activeCfg := effectiveCfg.rootInferenceCategory()
	provider.MergeModelCap(activeCfg.Model, slices.Contains(activeCfg.ModelModalities, provider.ModalityImage), activeCfg.ModelSupportsTools)
	provider.MergeModelModalities(activeCfg.Model, activeCfg.ModelModalities)

	s.turnGate.RLock()
	defer s.turnGate.RUnlock()
	s.activeTurns.Add(1)
	defer s.activeTurns.Add(-1)

	s.toolCallCountMu.Lock()
	s.toolCallCount = 0
	s.toolCallCountMu.Unlock()
	inputOrigin := userInput.EffectiveOrigin()
	humanTurn := inputOrigin == provider.OriginHuman
	historyStart, historyEnd := s.historyHooks()
	historyContinue, historyContinueEnd := s.historyContinuationHooks()
	historyStarted := false
	historyContinuationStarted := false
	historyContinuationID := ""
	historyCtx := ctx
	if historyStart != nil && humanTurn {
		if err := historyStart(ctx, s.sessionID, currentMsgID); err != nil {
			if errors.Is(err, localhistory.ErrDisabled) || errors.Is(err, localhistory.ErrRecorded) {
				l.Debug("HISTORY", "message_scope_disabled", "msg_id", currentMsgID)
				if historyContinue != nil {
					if !recoverStep(turnloop.RecoveryFailureStorage, func() error {
						return historyContinue(ctx, s.sessionID, currentMsgID)
					}) {
						return
					}
					historyContinuationStarted = true
					historyContinuationID = currentMsgID
				}
				if errors.Is(err, localhistory.ErrRecorded) {
					historyCtx = withHistoryScope(ctx, s.sessionID, currentMsgID, o.ID)
				}
			} else {
				if !recoverStep(turnloop.RecoveryFailureStorage, func() error {
					return historyStart(ctx, s.sessionID, currentMsgID)
				}) {
					return
				}
				historyStarted = true
				historyCtx = withHistoryScope(ctx, s.sessionID, currentMsgID, o.ID)
			}
		} else {
			historyStarted = true
			historyCtx = withHistoryScope(ctx, s.sessionID, currentMsgID, o.ID)
		}
	} else if inputOrigin == provider.OriginPeer && userInput.Collaboration != nil && userInput.Collaboration.HistoryMessageID != "" {
		historyMessageID := userInput.Collaboration.HistoryMessageID
		if historyContinue != nil {
			if !recoverStep(turnloop.RecoveryFailureStorage, func() error {
				return historyContinue(ctx, s.sessionID, historyMessageID)
			}) {
				return
			}
			historyContinuationStarted = true
			historyContinuationID = historyMessageID
		}
		historyCtx = withHistoryScope(ctx, s.sessionID, historyMessageID, o.ID)
	}
	if historyContinuationStarted && historyContinueEnd != nil {
		defer func() {
			finishContinuation := func() {
				if err := historyContinueEnd(context.Background(), s.sessionID, historyContinuationID); err != nil {
					l.Warn("HISTORY", "continuation_scope_end_failed", "msg_id", historyContinuationID, "error", err.Error())
				}
			}
			if runner := o.subAgentRunner(); runner != nil && runner.TurnRunning(turnGeneration) {
				s.historyWg.Add(1)
				s.historyFinalizers.Add(1)
				go func() {
					defer s.historyWg.Done()
					defer s.historyFinalizers.Add(-1)
					runner.WaitForTurn(turnGeneration)
					finishContinuation()
				}()
				return
			}
			finishContinuation()
		}()
	}
	if historyStarted && historyEnd != nil {
		defer func() {
			finishHistory := func() {
				if err := historyEnd(context.Background(), s.sessionID, currentMsgID); err != nil {
					l.Warn("HISTORY", "message_scope_end_failed", "msg_id", currentMsgID, "error", err.Error())
				}
			}
			if runner := o.subAgentRunner(); runner != nil && runner.TurnRunning(turnGeneration) {
				s.historyWg.Add(1)
				s.historyFinalizers.Add(1)
				go func() {
					defer s.historyWg.Done()
					defer s.historyFinalizers.Add(-1)
					runner.WaitForTurn(turnGeneration)
					finishHistory()
				}()
				return
			}
			finishHistory()
		}()
	}
	l.Info("INPUT", "received", "len", len(userInput.Text), "refs", len(userInput.ReferenceIDs), "msg_id", currentMsgID, "turn", s.turnNumber)

	var archiveCopy, contextMsgs, frozenPrefix []provider.ChatMessage
	persistedPrefixLen := 0
	admittedArchive, admittedActive := recoveryState.contexts()
	archiveCopy = recoveryArchiveMessages(admittedArchive)
	contextMsgs = append([]provider.ChatMessage(nil), admittedActive...)
	// A completed preparation is an immutable, input-owned suffix. Continue must
	// reuse it, not reload references or take a second plan/memory/runtime snapshot.
	prepared := slices.ContainsFunc(archiveCopy, func(message provider.ChatMessage) bool {
		return message.InternalID == currentMsgID+"-context"
	})
	if !prepared {
		var input preparedInput
		if !recoverStep(turnloop.RecoveryFailurePrepareInput, func() error {
			var err error
			input, err = s.prepareInput(ctx, userInput, effectiveCfg, o, archiveCopy...)
			return err
		}) {
			return
		}
		createdAt := time.Now()
		deltas := make([]sessiondb.ContextMessageDelta, 0, len(input.Enrichment))
		for _, message := range input.Enrichment {
			meta := canonicalizeDisplayMeta(message, sessiondb.DisplayMeta{DisplayRole: "hidden_runtime_context", ContextOnly: true}, "", 0, createdAt)
			deltas = append(deltas, contextDelta(message, meta, s.turnNumber, createdAt, o.ID))
		}
		if !recoverStep(turnloop.RecoveryFailureStorage, func() error {
			s.msgsMu.Lock()
			defer s.msgsMu.Unlock()
			pending := make([]sessiondb.ContextMessageDelta, 0, len(deltas))
			for _, delta := range deltas {
				index := slices.IndexFunc(s.msgs, func(message provider.ChatMessage) bool { return message.InternalID == delta.Message.InternalID })
				if index >= 0 {
					if !reflect.DeepEqual(canonicalContextMessage(s.msgs[index]), delta.Message) {
						return &sessiondb.ContextMessageConflictError{InternalID: delta.Message.InternalID, Location: "retained preparation"}
					}
					continue
				}
				pending = append(pending, delta)
			}
			state, err := s.publishRootContext(sessiondb.ContextPublication{Mutation: sessiondb.ContextMutation{Append: pending}})
			if err != nil {
				return err
			}
			for _, delta := range pending {
				s.msgs = append(s.msgs, delta.Message)
				s.msgTurns = append(s.msgTurns, delta.Turn)
				s.displayMetas = append(s.displayMetas, delta.Meta)
				s.createdAts = append(s.createdAts, delta.CreatedAt)
			}
			archiveCopy = append([]provider.ChatMessage(nil), s.msgs...)
			contextMsgs = append([]provider.ChatMessage(nil), state.Messages...)
			recoveryState.snapshot(archiveCopy, contextMsgs)
			recoveryState.setContext(s.sessionID, state.Revision, state.Generation, state.Reason)
			return nil
		}) {
			return
		}
		if !recoverStep(turnloop.RecoveryFailureStorage, func() error {
			return s.persistPendingRecovery(supervisor)
		}) {
			return
		}
		notifyAttachmentIssues(sender, o.ID, input.AttachmentIssues)
	}
	if !recoverStep(turnloop.RecoveryFailureStorage, func() error {
		s.msgsMu.Lock()
		defer s.msgsMu.Unlock()
		if err := s.reconcileRootRecoveryLocked(recoveryState); err != nil {
			return err
		}
		archiveCopy, contextMsgs = recoveryState.contexts()
		frozenPrefix = append([]provider.ChatMessage(nil), contextMsgs...)
		persistedPrefixLen = len(s.msgs)
		return nil
	}) {
		return
	}
	if len(request.deliveries) > 0 {
		if !recoverStep(turnloop.RecoveryFailureStorage, func() error {
			// The event message was already admitted through the exact same
			// revision-owned context source above. This transaction now publishes
			// only the durable delivery receipt; re-appending through a separately
			// reconstructed display delta creates a second metadata authority.
			_, err := s.commitCollaborationAdmissions(
				s.db, s.sessionID, s.sessionID, o.ID, collaborationRun.ID, o.RuntimeEpoch,
				recoveryState.contextRevisionValue(), nil, request.deliveries,
			)
			return err
		}) {
			s.releaseCollaborationReservations(o.ID, o.RuntimeEpoch, request.deliveries, "context admission failed")
			return
		}
		s.msgsMu.Lock()
		recoveryState.snapshot(append([]provider.ChatMessage(nil), s.msgs...), s.activeContext)
		recoveryState.setContext(s.sessionID, s.contextRevision, s.contextGeneration, s.contextReason)
		s.msgsMu.Unlock()
		for _, delivery := range request.deliveries {
			sender.SendAgentEventWithID("collaboration_message", delivery.Event, o.ID)
		}
	}
	l.Info("CONV", "user_msg", "msg_id", currentMsgID, "len", len(userInput.Text))

	l.Info("AGENT", "loop_start", "msg_id", currentMsgID)

	if s.editor != nil {
		s.editor = s.editor.WithMessage(currentMsgID)
	}

	var turnProvider, compactionProvider *provider.Provider
	var compactionCfg CategoryConfig
	var compactionConfigErr error
	if !recoverStep(turnloop.RecoveryFailureConfiguration, func() error {
		effectiveCfg = s.runtimeProfile.EffectiveConfig(o.ID)
		if effectiveCfg == nil {
			return errors.New("session configuration is unavailable")
		}
		if err := effectiveCfg.ValidateSelectedAgent(); err != nil {
			return err
		}
		activeCfg = effectiveCfg.rootInferenceCategory()
		var err error
		turnProvider, err = effectiveCfg.providerForCategory(activeCfg)
		if err != nil {
			return err
		}
		compactionCfg = effectiveCfg.CategoryConfig(CategoryErrand)
		compactionProvider, compactionConfigErr = effectiveCfg.providerForCategory(compactionCfg)
		// The serving model writes checkpoints when Errand cannot.
		if turnProvider.CompactionMethod() != provider.CompactionErrandOnly {
			return nil
		}
		return compactionConfigErr
	}) {
		return
	}
	turnIdentity := conversation.TurnIdentity{
		ExecutionID:    sourceExecutionID,
		Generation:     turnGeneration,
		ProviderID:     turnProvider.ID,
		AccountID:      turnProvider.AccountID,
		ModelID:        turnProvider.Model,
		ThinkingEffort: turnProvider.ThinkingEffort(),
	}
	eventSource := &runtimeEventSource{ownerID: s.sessionID, agentID: o.ID, runID: collaborationRun.ID, runtimeEpoch: o.RuntimeEpoch, generation: turnGeneration}
	// Plan mode is fixed for the whole turn; a toggle applies from the next one.
	planMode := planningCycle != ""
	sendRuntimeEvent(sender, eventSource.bind(turnloop.AgentEvent{Type: "turn_started", Data: turnIdentity}))
	planModeEnded := s.notePlanModeTurn(planMode)
	s.syncGoalPlanAccounting(&planMode)
	goalProgress = s.goalTurnBegin(userInput, planMode)
	handoverSource = goalHandoverSource{agentID: o.ID, runID: collaborationRun.ID, inputID: currentMsgID, epoch: o.RuntimeEpoch, generation: turnGeneration}
	if userInput.ControlTarget != nil {
		handoverSource.target = userInput.ControlTarget.Clone()
	}
	s.goalMu.Lock()
	s.goalHandoverSource = handoverSource
	s.goalMu.Unlock()
	ag := s.newAgent(turnProvider, effectiveCfg.IsMultiAgentEnabled(), activeCfg.ModelModalities)
	if turnProvider.StandardID() != provider.DrivenProtocolID {
		ag.OpenQuestion = s.openQuestion // an app that drives the agent takes the answer from its call
	}
	ag.Persistent = effectiveCfg.rootPersistent(activeCfg)
	ag.WorkDir = executionRoot
	ag.ToolFn = s.buildToolFnAtRoot(turnProvider, activeCfg.ModelModalities, executionRoot)
	investigationOwner := worktree.Owner{AgentID: o.ID, RunID: collaborationRun.ID}
	if planMode {
		ag.Policy = safety.ReadOnlyPolicy()
		ag.PlanInvestigation = &turnloop.PlanInvestigationPolicy{
			Allows: func(tool string) bool { return planModeAllows(tool, ag.ToolMetadata) },
			HostCommand: func(toolCtx context.Context, tool string, params map[string]any) (*turnloop.PlanInvestigationHostRequest, error) {
				return s.planInvestigationHostRequest(withPlanInvestigationCycle(toolCtx, planningCycle), sourceExecutionID, executionRoot, investigationOwner, tool, params)
			},
		}
	}
	ag.GuidancePaths = append([]string(nil), userInput.ActivePaths...)
	ag.MaxOutputTokens = activeCfg.ModelMaxOutput
	ag.ReasoningContentKind = s.inferredReasoningKind(o.ID, turnProvider.ID, turnProvider.AccountID, turnProvider.Model)
	ag.CompactionProvider = compactionProvider
	ag.CompactionConfigError = compactionConfigErr
	ag.CompactionMaxOutput = compactionCfg.ModelMaxOutput
	_, agentProfile := activeProfileCfg(effectiveCfg)
	ag.CompactionAgentProfile = agentProfile + "/" + CategoryErrand
	ag.Precompaction = s.precompactionSlot(o.ID)
	ag.PriorCheckpointTokens = lastCheckpointTokens(s.CompactionRecords(o.ID))
	ag.AgentID = turnloop.AgentID(o.ID)
	ag.RunID = collaborationRun.ID
	ag.TurnGeneration = turnGeneration
	rootOptions := func(cfg *Config) rootprompt.RootOptions {
		return s.rootOptions(cfg, cfg.IsMultiAgentEnabled(), planMode, ag.Provider, ag.Model, ag.WorkDir)
	}
	var savedPrefix requestPrefix
	if !recoverStep(turnloop.RecoveryFailureStorage, func() error {
		s.msgsMu.Lock()
		defer s.msgsMu.Unlock()
		var err error
		savedPrefix, err = loadRequestPrefix(ctx, s.db, max(1, s.contextGeneration))
		if err == nil && savedPrefix.Root != nil {
			s.promptEpoch = savedPrefix.rootEpoch()
		}
		return err
	}) {
		return
	}
	ag.GuidanceEpoch = savedPrefix.Guidance
	var checkpointEpoch rootPromptEpoch
	ag.CheckpointBasePrompt = func() string {
		cfg := s.runtimeProfile.EffectiveConfig(o.ID)
		checkpointEpoch = newRootPromptEpoch(rootOptions(cfg), 0)
		return checkpointEpoch.base
	}
	var compactionRevision uint64
	ag.PrepareCompaction = func(source turnloop.CompactionSource) error {
		var err error
		compactionRevision, err = s.beginRootCompaction(o.ID, source)
		return err
	}
	ag.CommitCompaction = func(commit turnloop.CompactionCommit) error {
		return s.commitRootCompaction(o.ID, compactionRevision, commit, &checkpointEpoch)
	}
	ag.BindProgramCompactor = func(c turnloop.ProgramCompactor) { o.programCompact.Store(&c) }
	if sender != nil && turnProvider.IsExternalAgent() {
		id := o.ID
		ag.ReportSessionTitle = func(title string) { sender.SendAgentEventWithID("agent_session_title", title, id) }
	}
	if initialRecovery != nil && !ag.Provider.IsExternalAgent() {
		if !recoverStep(turnloop.RecoveryFailureStorage, func() error {
			restored, err := resumeCompactionNote(ctx, s.db, s.sessionID, initialRecovery.ID)
			if err != nil || restored.id == "" {
				return err
			}
			o.turnMu.Lock()
			defer o.turnMu.Unlock()
			if o.turnGeneration == turnGeneration && o.compactionRequest.id == "" && !o.turnCancelling {
				o.compactionRequest = restored
			}
			return nil
		}) {
			return
		}
	}
	ag.CompactionNote = func(id string) string {
		o.turnMu.Lock()
		defer o.turnMu.Unlock()
		return o.compactionRequest.noteFor(id)
	}
	ag.CompactionRequest = func() string { return o.takeCompactionRequest(turnGeneration, ag.Provider.IsExternalAgent()) }
	ag.FinishCompactionRequest = func(id string) { o.finishCompactionRequest(turnGeneration, id) }
	ag.CompactionWake = o.compactionPending
	ag.Checkpoint = func(archive, active []provider.ChatMessage) error {
		s.msgsMu.Lock()
		next := requestPrefix{Generation: max(1, s.contextGeneration), Root: s.promptEpoch.saved(savedPrefix.Root), Guidance: ag.GuidanceSnapshot()}
		s.msgsMu.Unlock()
		if err := recoveryState.stageRequestPrefix(next, &savedPrefix); err != nil {
			return err
		}
		recoveryState.snapshot(archive, active)
		return persistRecoveryBoundary(ctx, supervisor)
	}
	ag.CheckpointTools = func(archive, active, inFlight []provider.ChatMessage) error {
		recoveryState.snapshotTools(archive, active, inFlight)
		return persistRecoveryBoundary(ctx, supervisor)
	}
	ag.ContextCompactionPercent, ag.CompactionRetentionTokens = effectiveCfg.compactionChoice(activeCfg.ContextCompactionPercent, activeCfg.ContextRetentionTokens)
	// The session's current settings, not the run-start copy, decide each
	// step's passive settings: the user can change them while this run works.
	// The compaction connection is rebuilt only when its category changed.
	stepConfig := effectiveCfg // refreshed with tools under the same request-boundary fence
	bindCurrentSettings := func(cfg *Config) {
		s.bindLiveModelSettings(ag, cfg, func() (*Config, CategoryConfig) { return stepConfig, stepConfig.ActiveDefaultCategory() })
	}
	bindCurrentSettings(effectiveCfg)
	// The provider-reported size of the last request seeds the projection of
	// the first one: local estimates can be off by half for dense content. The
	// new human turn is already admitted after that request's final reply.
	lastReply := -1
	for index, f := range slices.Backward(frozenPrefix) {
		if f.Role == "assistant" {
			lastReply = index
			break
		}
	}
	if lastReply >= 0 && s.db != nil {
		if baseline, ok, baselineErr := sessiondb.LatestNormalUsageRecord(s.db, s.sessionID, o.ID); baselineErr != nil {
			l.Warn("COMPACT", "context_baseline_load_failed", "error", baselineErr.Error())
		} else if ok && baseline.ModelID == activeCfg.Model && baseline.ProviderID == turnProvider.ID && baseline.AccountID == turnProvider.AccountID {
			// Agent.Run prepends one system message, so the final reply sits at
			// index lastReply+1 of the new request; messages after it are new.
			ag.SeedContextUsage(baseline.ContextUsed, baseline.CompletionTokens, lastReply+1)
		}
	}
	ag.ContextArchive = archiveCopy
	ag.RefreshConversation = s.conversationReader()
	if s.archive.tailOnly {
		ag.ReviewArchive = func(requests, callRows int) ([]provider.ChatMessage, error) {
			return sessiondb.ArchiveReviewMessages(s.db, s.sessionID, requests, callRows)
		}
	}
	ag.FrozenPrefix = frozenPrefix
	if runner := o.subAgentRunner(); runner != nil {
		runner.SetParentTurnGeneration(turnGeneration)
		ag.SubAgentMgr = runner.Manager()
	}
	// The route's media policy reaches tools through this function; a
	// connection change replaces it between requests.
	type toolFunc = func(context.Context, string, map[string]any) (tools.ToolResult, error)
	var baseTools atomic.Pointer[toolFunc]
	initialTools := toolFunc(ag.ToolFn)
	baseTools.Store(&initialTools)
	baseToolFn := func(toolCtx context.Context, tool string, params map[string]any) (tools.ToolResult, error) {
		return (*baseTools.Load())(toolCtx, tool, params)
	}
	ag.ToolFn = func(toolCtx context.Context, tool string, params map[string]any) (tools.ToolResult, error) {
		toolCtx = withDelegationOwner(toolCtx, o.ID, turnGeneration)
		if planMode {
			if tool == "open_plan_investigation" || planInvestigationFileTool(tool) || planInvestigationCommandTool(tool) || tool == "write_stdin" {
				return s.executePlanInvestigationTool(withPlanInvestigationCycle(toolCtx, planningCycle), sourceExecutionID, executionRoot, investigationOwner, turnGeneration, tool, params)
			}
			if err := planModeRefusal(tool, params, ag.ToolMetadata, s.logger, s.agentShell().Syntax); err != nil {
				return tools.ToolResult{AgentHint: rootprompt.HintPlanMode, Outcome: toolresult.Outcome{State: toolresult.Denied}}, err
			}
		}
		return baseToolFn(toolCtx, tool, params)
	}
	// A saved model or account change applies between requests: the request
	// in flight and its tool round finish on the route they started with. The
	// turn loop then applies the user's context choice before the new route's
	// first request.
	installed := connectionSelection(activeCfg)
	displayTracker := &displayMetaTracker{
		metas:    make(map[string]*sessiondb.DisplayMeta),
		recovery: recoveryState,
	}
	displayTracker.observeRoute(turnProvider)
	defer s.runtimeProfile.endRouteWatch(o.ID)
	ag.RequestBoundary = func() bool {
		cfg, changed := s.runtimeProfile.configAndRouteWake(o.ID)
		ag.RetryRouteChanged = changed
		next := cfg.rootInferenceCategory()
		if connectionSelection(next) == installed {
			// A local mode change does not require a new provider.
			ag.Persistent = cfg.rootPersistent(next)
			return false
		}
		p, err := cfg.providerForCategory(next)
		if err != nil {
			l.Warn("CONFIG", "connection_change_rejected", "agent_id", o.ID, "error", err.Error())
			return false
		}
		installed = connectionSelection(next)
		ag.Persistent = cfg.rootPersistent(next)
		displayTracker.observeRoute(p)
		ag.Provider, ag.Model, ag.MaxOutputTokens = p, p.Model, next.ModelMaxOutput
		ag.MediaReadPolicy = &tools.MediaReadPolicy{Model: p.Model, Standard: p.StandardID(), Modalities: slices.Clone(next.ModelModalities)}
		ag.ReasoningContentKind = s.inferredReasoningKind(o.ID, p.ID, p.AccountID, p.Model)
		routeTools := toolFunc(s.buildToolFnAtRoot(p, next.ModelModalities, executionRoot))
		baseTools.Store(&routeTools)
		identity := turnIdentity
		identity.ProviderID, identity.AccountID, identity.ModelID = p.ID, p.AccountID, p.Model
		identity.ThinkingEffort = p.ThinkingEffort()
		sendRuntimeEvent(sender, eventSource.bind(turnloop.AgentEvent{Type: "connection_changed", Data: identity}))
		l.Info("CONFIG", "connection_changed", "agent_id", o.ID, "account", p.AccountID, "model", p.Model, "effort", next.ThinkingEffort)
		return true
	}
	ag.PrepareStep = func() ([]tools.ToolDef, []provider.ChatMessage) {
		// Publish the tool snapshot and its settings notices together, after
		// any concurrent save has completed its launch-admission barrier.
		s.delegationMu.Lock()
		defer s.delegationMu.Unlock()
		current := s.runtimeProfile.EffectiveConfig(o.ID)
		stepConfig = current
		defs, notices := configuredOrchestratorTools(current, current.IsMultiAgentEnabled(), ag.Provider, ag.Model), s.takeDelegationNotices()
		if planModeEnded {
			planModeEnded = false
			notices = append(notices, planModeEndedNotice())
		}
		notices = append(notices, s.takeGoalNotices()...)
		if update := s.rootSettingsUpdate(rootOptions(current)); update != nil {
			notices = append(notices, *update)
		}
		return defs, notices
	}
	s.bindAgentRuntime(ctx, ag, captypes.RuntimeActor{ID: o.ID, SessionID: s.sessionID, AllowedTools: activeCfg.AllowedTools, DeniedTools: activeCfg.DeniedTools, SkillModes: activeCfg.SkillModes}, s.AgentName())
	s.bindAgentControl(ctx, ag, userInput.ControlTarget)
	s.bindCodeIntelligence(ag)
	if !planMode {
		s.bindPlanDiscipline(ag)
	}
	defer s.FileOwnership().Release(turnloop.AgentID(o.ID))
	var pendingCollaboration []collaboration.PendingDelivery
	defer func() {
		s.releaseCollaborationReservations(o.ID, o.RuntimeEpoch, pendingCollaboration, "turn ended before context admission")
	}()
	childrenDigest := ""
	memoryNotices, standingNotices := s.memoryModeNotices(), s.standingMemoryNotices(ctx)
	ag.PrepareRuntimeNotices = func(active []provider.ChatMessage) []provider.ChatMessage {
		if ctx.Err() != nil || s.isHardCancelled() {
			return nil
		}
		notices := append(memoryNotices(active), standingNotices(active)...)
		if len(pendingCollaboration) == 0 {
			reserved, err := s.reserveCollaboration(ctx, o.ID, o.RuntimeEpoch, 20)
			if err != nil && !errors.Is(err, collaboration.ErrUnavailable) {
				l.Warn("COLLAB", "active_reserve_failed", "agent_id", o.ID, "error", err.Error())
			} else {
				for _, item := range reserved {
					if item.DispatchAllowed() {
						pendingCollaboration = append(pendingCollaboration, item)
					} else {
						s.releaseCollaborationReservations(o.ID, o.RuntimeEpoch, []collaboration.PendingDelivery{item}, "automatic investigation paused")
					}
				}
			}
		}
		for _, delivery := range pendingCollaboration {
			notices = append(notices, collaborationMessage(delivery))
		}
		if notice, digest := s.childrenStatusNotice(ctx, o.ID, childrenDigest); notice != nil {
			notices = append(notices, *notice)
			childrenDigest = digest
		}
		return notices
	}
	ag.CommitRuntimeNotices = func(messages []provider.ChatMessage) error {
		if len(pendingCollaboration) == 0 {
			return nil
		}
		contextMessages := messages
		if len(contextMessages) > 0 && contextMessages[0].Role == "system" {
			contextMessages = contextMessages[1:]
		}
		if _, err := s.commitCollaborationAdmissions(
			s.db, s.sessionID, s.sessionID, o.ID, collaborationRun.ID, o.RuntimeEpoch,
			s.contextRevision, collaborationDeltas(pendingCollaboration, contextMessages, o.ID), pendingCollaboration,
		); err != nil {
			s.releaseCollaborationReservations(o.ID, o.RuntimeEpoch, pendingCollaboration, "context admission failed")
			pendingCollaboration = nil
			return err
		}
		for _, delivery := range pendingCollaboration {
			sender.SendAgentEventWithID("collaboration_message", delivery.Event, o.ID)
		}
		pendingCollaboration = nil
		return nil
	}
	var finalContent string
	prompt := s.rootBase(rootOptions(effectiveCfg))

	ag.Ctx = historyCtx
	activeCfg = effectiveCfg.rootInferenceCategory()

	// Stop cancels model work, not the inbox reader. Join that reader after
	// the consumer has finished, so their final context writes cannot race.
	steeringCtx, stopSteering := context.WithCancel(context.WithoutCancel(historyCtx))
	runtimeMessages, runtimeMessagesDone, flushRuntime := s.humanSteeringMessages(
		steeringCtx, s.db, s.sessionID, o.ID, collaborationRun.ID, o.RuntimeEpoch,
		activeCfg.Model, sender,
	)
	defer func() { stopSteering(); <-runtimeMessagesDone }()
	ag.FlushRuntimeMessages = flushRuntime
	ag.SealRuntimeMessages = func(ctx context.Context) error {
		o.turnMu.Lock()
		o.turnSealed = true
		o.turnMu.Unlock()
		if flushRuntime != nil {
			return flushRuntime(ctx)
		}
		return nil
	}
	ag.ResumeRuntimeMessages = func() {
		o.turnMu.Lock()
		o.turnSealed = false
		o.turnMu.Unlock()
	}

	var emitActive atomic.Bool
	emitActive.Store(true)
	var terminalDone *turnloop.AgentEvent
	emit := func(evt turnloop.AgentEvent) {
		evt = eventSource.bind(evt)
		if evt.AgentID == "" || evt.AgentID == o.ID {
			goalProgress.observe(evt)
			o.observeRetryWait(evt.Type)
		}
		if evt.Type == "error" && ctx.Err() == nil {
			turnFinalState = sessiondb.TurnFailed
		}
		if evt.Type == "done" {
			if data, ok := evt.Data.(map[string]any); ok && data["reason"] == "completed" {
				turnFinalState = sessiondb.TurnCompleted
			}
		}
		if !emitActive.Load() {
			return
		}
		if evt.Type == "blocking" {
			data, _ := evt.Data.(map[string]string)
			if o.handleBlockingEvent(data, evt, sender) {
				return
			}
		}
		if evt.Type == "confirmation_always" {
			if data, ok := evt.Data.(map[string]string); ok {
				s.handleConfirmationAlways(data)
			}
			return
		}
		agentID := evt.AgentID
		if agentID == "" {
			agentID = o.ID
		}
		if err := s.persistCompactionEvent(s.db, s.sessionID, agentID, evt); err != nil {
			s.logger.Warn("COMPACT", "lifecycle_persist_failed", "agent_id", agentID, "error", err.Error())
		}
		if agentID == o.ID {
			recoveryState.observeDisplay(evt)
		}
		if evt.Type == "done" {
			copy := evt
			copy.AgentID = agentID
			terminalDone = &copy
		} else {
			sendRuntimeEvent(sender, evt)
		}
		s.updateDisplayFromEvent(evt, displayTracker)
		if evt.Type == "usage" {
			s.processUsageEvent(evt.Data, activeCfg.Model, agentID, "")
			if goalProgress != nil {
				s.enforceGoalBudget()
			}
		}
		if evt.Type == "done" {
			if content, ok := evt.Data.(string); ok {
				finalContent = content
			} else if m, ok := evt.Data.(map[string]any); ok {
				if c, ok := m["content"].(string); ok {
					finalContent = c
				}
			}
		}
	}
	ag.Emit = emit
	prepareAttempt := func() (string, error) {
		o.turnMu.Lock()
		o.turnSealed = false
		o.turnMu.Unlock()
		current := s.runtimeProfile.EffectiveConfig(o.ID)
		if current == nil {
			return "", errors.New("session configuration is unavailable")
		}
		if err := current.ValidateSelectedAgent(); err != nil {
			return "", err
		}
		category := current.rootInferenceCategory()
		currentProvider, err := current.providerForCategory(category)
		if err != nil {
			return "", err
		}
		currentCompactionCfg := current.CategoryConfig(CategoryErrand)
		currentCompactionProvider, err := current.providerForCategory(currentCompactionCfg)
		ag.CompactionConfigError = err
		if err != nil && currentProvider.CompactionMethod() == provider.CompactionErrandOnly {
			return "", err
		}
		activeCfg = category
		displayTracker.observeRoute(currentProvider)
		ag.Provider, ag.Model = currentProvider, currentProvider.Model
		installed = connectionSelection(category)
		ag.Persistent = current.rootPersistent(category)
		ag.MaxOutputTokens = category.ModelMaxOutput
		ag.CompactionProvider = currentCompactionProvider
		ag.CompactionMaxOutput = currentCompactionCfg.ModelMaxOutput
		bindCurrentSettings(current)
		ag.ContextCompactionPercent, ag.CompactionRetentionTokens = current.compactionChoice(category.ContextCompactionPercent, category.ContextRetentionTokens)
		turnIdentity = conversation.TurnIdentity{
			ExecutionID: sourceExecutionID,
			Generation:  turnGeneration, ProviderID: currentProvider.ID,
			AccountID: currentProvider.AccountID, ModelID: currentProvider.Model,
			ThinkingEffort: currentProvider.ThinkingEffort(),
		}
		return s.rootBase(rootOptions(current)), nil
	}
	runResult := ag.RunSupervised(
		historyCtx, contextMsgs, prompt, emit, o.BlockResolveCh, s.sessionID, runtimeMessages,
		turnloop.SupervisedRunOptions{
			Supervisor: supervisor,
			Prepare:    prepareAttempt,
			Snapshot:   recoveryState.snapshot,
			// A permanent provider verdict (refusal, auth, quota, schema) ends the
			// turn with its reason, as Codex and Claude Code do: the session is
			// idle and the next message continues. Waiting for Retry cannot fix
			// it. Local preparation faults keep waiting with their pending input.
			OnAttention: func(failure turnloop.RecoveryFailure) turnloop.AttentionDisposition {
				if failure.Kind == turnloop.RecoveryFailureConfiguration && failure.ProviderVerdict {
					return turnloop.AttentionEndTurn
				}
				return turnloop.AttentionWait
			},
			DeferSettlement: true,
		},
	)
	agentMsgs := runResult.Archive
	stopSteering()
	<-runtimeMessagesDone
	emitActive.Store(false)

	l.Info("AGENT", "loop_end", "len", len(finalContent))
	activeContext := runResult.Active
	s.msgsMu.Lock()
	committed := append([]provider.ChatMessage(nil), s.activeContext...)
	if retainsContextSource(committed, activeContext) {
		activeContext = committed
		for _, message := range s.msgs {
			if message.InternalID != "" && !slices.ContainsFunc(agentMsgs, func(existing provider.ChatMessage) bool { return existing.InternalID == message.InternalID }) {
				agentMsgs = append(agentMsgs, message)
			}
		}
	}
	s.msgsMu.Unlock()
	recoveryState.snapshot(agentMsgs, activeContext)
	finalize := func() error {
		s.msgsMu.Lock()
		err := s.reconcileRootRecoveryLocked(recoveryState)
		if err != nil {
			s.msgsMu.Unlock()
			return err
		}
		agentMsgs, activeContext = recoveryState.contexts()
		var seal *sessiondb.RecoveryCheckpoint
		if s.archive.tailOnly {
			checkpoint := recoveryState.checkpoint(supervisor.CheckpointStatus())
			checkpoint.Archive = nil
			seal = &checkpoint
		}
		return s.finalizeTurnLocked(agentMsgs, persistedPrefixLen, displayTracker, finalContent, currentMsgID, collaborationRun.ID, turnIdentity, seal, activeContext)
	}
	finalizeErr := finalize()
	for finalizeErr != nil {
		if !supervisor.Await(ctx, turnloop.AttentionRecovery(turnloop.RecoveryFailureStorage, finalizeErr)) {
			if cancelErr := supervisor.Cancel(); cancelErr != nil {
				status := supervisor.Park(turnloop.AttentionRecovery(turnloop.RecoveryFailureStorage, cancelErr))
				s.parkRecovery(recoveryState.checkpoint(status))
				recoveryParked = true
				return
			}
			turnFinalState = sessiondb.TurnInterrupted
			sender.SendAgentEventWithID("done", map[string]any{
				"content": "Cancelled.", "reason": "cancelled",
			}, o.ID)
			return
		}
		finalizeErr = finalize()
	}
	s.msgsMu.Lock()
	if s.archive.tailOnly && s.archive.local == 0 && len(s.msgs) == 0 {
		prefix := s.archive.head
		recoveryState.mu.Lock()
		recoveryState.archivePrefix = &prefix
		recoveryState.mu.Unlock()
		recoveryState.snapshot(nil, s.activeContext)
	} else {
		recoveryState.snapshot(agentMsgs, s.activeContext)
	}
	recoveryState.setContext(s.sessionID, s.contextRevision, s.contextGeneration, s.contextReason)
	s.msgsMu.Unlock()
	cancelled := false
	if terminalDone != nil {
		cancelled = terminalReasonFromEvent(*terminalDone) == "cancelled"
	}
	// Transcript finalization has released msgsMu. Commit the review before
	// publishing terminal success so the completion and its agent snapshot
	// cannot reach a shell without the new revision.
	if planMode && runResult.State == turnloop.SupervisedRunCompleted && terminalDone != nil && terminalDone.AgentID == o.ID {
		if !recoverStep(turnloop.RecoveryFailureStorage, func() error {
			return s.recordProposedPlan(turnGeneration, finalContent, planningCycle, sourceExecutionID)
		}) {
			return
		}
	}
	// Do not discard the recovery envelope or acknowledge success while the
	// durable turn/collaboration lifecycle still says running.
	if !recoverStep(turnloop.RecoveryFailureStorage, finishTurn) {
		return
	}
	if runResult.State == turnloop.SupervisedRunFailed {
		if err := supervisor.Fail(runResult.Failure); err != nil {
			status := supervisor.Park(turnloop.AttentionRecovery(turnloop.RecoveryFailureStorage, err))
			s.parkRecovery(recoveryState.checkpoint(status))
			recoveryParked = true
			return
		}
		turnFailure = supervisor.CheckpointStatus().Detail
	} else if cancelled {
		if err := supervisor.Cancel(); err != nil {
			status := supervisor.Park(turnloop.AttentionRecovery(turnloop.RecoveryFailureStorage, err))
			s.parkRecovery(recoveryState.checkpoint(status))
			recoveryParked = true
			return
		}
	} else {
		for {
			if err := supervisor.Resolve(); err == nil {
				break
			} else if !supervisor.Await(ctx, turnloop.AttentionRecovery(turnloop.RecoveryFailureStorage, err)) {
				if cancelErr := supervisor.Cancel(); cancelErr != nil {
					status := supervisor.Park(turnloop.AttentionRecovery(turnloop.RecoveryFailureStorage, cancelErr))
					s.parkRecovery(recoveryState.checkpoint(status))
					recoveryParked = true
					return
				}
				turnFinalState = sessiondb.TurnInterrupted
				sender.SendAgentEventWithID("done", map[string]any{
					"content": "Cancelled.", "reason": "cancelled",
				}, o.ID)
				return
			}
		}
		handoverNatural = supervisor.CheckpointStatus().Attempt == 0
		s.msgsMu.Lock()
		handoverRevision = s.contextRevision
		s.msgsMu.Unlock()
	}
	// A compaction the turn accepted but did not reach runs now, before any
	// other turn: it registers while this turn still owns admission. Stop
	// ends the turn's execution, not the user's /compact, and a failed turn
	// keeps its context, so both still compact. After Stop the compaction
	// does not admit queued input either.
	launchCompaction := func() {}
	if requested := o.sealCompactionRequests(turnGeneration); requested.id != "" {
		launchCompaction = s.startTurnEndCompaction(o.ID, requested, !cancelled)
	} else if !cancelled && runResult.State == turnloop.SupervisedRunCompleted && s.isErrandSession() {
		// The workspace Errand's loop ended: the model gave its answer with no
		// further tool calls. Compact now so the permanent agent stays small.
		launchCompaction = s.startLoopEndCompaction(o.ID)
	}
	releasePlanTurn()
	o.endTurn(turnGeneration)
	if terminalDone != nil {
		// A fast turn can finish before the first periodic jobs update.
		// Publish its live commands before the shell sees the terminal event.
		if s.asyncMgr.Running() {
			sender.SendAgentEventWithID("async_command_status", s.asyncMgr.List(), o.ID)
		}
		sendRuntimeEvent(sender, *terminalDone)
	}
	// Its boundary follows the turn's terminal event, so the shells settle the
	// turn first and then show the compaction.
	launchCompaction()
	// A natural completion admits the next queued prompt; Stop never does.
	if !cancelled {
		go s.AdmitQueuedInputs(o.ID)
	}
}

func (s *Session) preserveUnstartedInput(request turnRequest, o *Orchestrator) {
	if s == nil || s.db == nil || o == nil || strings.TrimSpace(request.input.Text) == "" {
		return
	}
	if request.recovery != nil && request.recovery.InputAdmitted {
		return
	}
	input := cloneUserInput(request.input)
	if input.InternalID == "" {
		input.InternalID = newMessageID()
	}
	message := inputMessage(provider.NewTextMessage("user", input.Text), input)
	message.InternalID = input.InternalID
	message.DisplayContent = input.DisplayContent()
	meta := canonicalizeDisplayMeta(message, sessiondb.DisplayMeta{
		DisplayRole: "user", DisplayContent: message.DisplayContent,
	}, "", 0, time.Now())
	createdAt := time.Now()
	s.msgsMu.Lock()
	_, err := s.publishRootContext(sessiondb.ContextPublication{Mutation: sessiondb.ContextMutation{Append: []sessiondb.ContextMessageDelta{
		contextDelta(message, meta, s.turnNumber, createdAt, o.ID),
	}}})
	if err == nil {
		s.msgs = append(s.msgs, message)
		s.msgTurns = append(s.msgTurns, s.turnNumber)
		s.displayMetas = append(s.displayMetas, meta)
		s.createdAts = append(s.createdAts, createdAt.UnixNano())
	}
	s.msgsMu.Unlock()
	if err != nil && s.logger != nil {
		s.logger.Error("INPUT", "preserve_unstarted_failed", "agent_id", o.ID, "error", err.Error())
	}
}

func terminalReasonFromEvent(event turnloop.AgentEvent) string {
	data, _ := event.Data.(map[string]any)
	reason, _ := data["reason"].(string)
	return reason
}

func (o *Orchestrator) handleBlockingEvent(data map[string]string, evt turnloop.AgentEvent, sender EventSender) bool {
	s := o.session
	if data != nil && data["operation"] != conversation.PlanInvestigationHostOperation && data["operation"] != conversation.ModelSwitchOperation && data["plan_investigation_path"] != "true" {
		op := safety.CRUDEOp(data["operation"])
		tool := data["tool"]
		target := data["target"]
		allowed := s.permStore.IsAlwaysAllowed(op, tool, target)
		if tool == "apply_patch" {
			allowed = s.patchAlwaysAllowed(data["patch_input"])
		}
		// Capability publication carries its own immutable preimage. A generic
		// Read/Always permission cannot approve another install or changed grant.
		if allowed && tool != "capability_activate" {
			s.logger.Debug("PERM", "auto_allowed", "operation", op, "tool", tool, "target", target)
			o.ResolveBlock(conversation.BlockResponse{RequestID: data["block_id"], Outcome: conversation.BlockAnswered, Value: "allow"})
			agentID := evt.AgentID
			if agentID == "" {
				agentID = o.ID
			}
			evt.Type, evt.AgentID = "blocking_auto", agentID
			sendRuntimeEvent(sender, evt)
			return true
		}
	}
	// Question prompts carry map[string]any; log the same fields for both
	// shapes so a long human wait stays diagnosable.
	field := func(key string) string {
		if data != nil {
			return data[key]
		}
		values, _ := evt.Data.(map[string]any)
		value, _ := values[key].(string)
		return value
	}
	s.logger.Info("BLOCK", "prompt", "block_id", field("block_id"), "operation", field("operation"), "tool", field("tool"), "target", field("target"), "question", field("question"))
	agentID := evt.AgentID
	if agentID == "" {
		agentID = o.ID
	}
	evt.AgentID = agentID
	sendRuntimeEvent(sender, evt)
	return true
}

func (s *Session) handleConfirmationAlways(data map[string]string) {
	opStr := data["operation"]
	tool := data["tool"]
	target := data["target"]
	s.logger.Info("PERM", "grant", "operation", opStr, "tool", tool, "target", target)

	switch tool {
	case "apply_patch":
		s.grantPatchAlways(data["patch_input"])
	case "write_file", "edit_file", "delete_file", "move_file", "copy_file":
		s.permStore.GrantAlways(safety.CRUDEOp(opStr), tool, target)
	}
}

func (s *Session) processUsageEvent(evtData any, model, agentID, parentAgentID string) {
	record, ok := sessiondb.UsageRecordFromEvent(evtData, s.sessionID, agentID, parentAgentID, model)
	if !ok {
		return
	}
	s.usageMu.Lock()
	previous, exists := s.usageRecords[record.RequestID]
	if exists && previous.UpdatedAt >= record.UpdatedAt {
		s.usageMu.Unlock()
		return
	}
	if previous.Outcome.Known() {
		record.Outcome = previous.Outcome
	}
	if s.usageRecords == nil {
		s.usageRecords = make(map[string]sessiondb.UsageRecord)
	}
	s.usageRecords[record.RequestID] = record
	s.usageMu.Unlock()
	if err := sessiondb.UpsertUsageRecord(s.db, record); err != nil {
		s.logger.Warn("COST", "request_usage_persist_failed", "request_id", record.RequestID, "error", err.Error())
	}
	if !record.Estimated && !exists && s.tokens != nil {
		s.tokens.Record(record.PromptTokens, record.CompletionTokens)
	}
	s.logger.Info("COST", "turn_usage", "request_id", record.RequestID, "model", record.ModelID,
		"prompt", record.PromptTokens, "completion", record.CompletionTokens, "cached", record.CachedTokens,
		"turn_cost", record.CostUSD, "session_total", s.CostSnapshot().TotalCost, "estimated", record.Estimated)
}

func (s *Session) updateDisplayFromEvent(evt turnloop.AgentEvent, tracker *displayMetaTracker) {
	switch evt.Type {
	case "tool_call_streaming", "tool_call":
		if data, ok := evt.Data.(map[string]any); ok {
			toolID, _ := data["tool_id"].(string)
			internalID, _ := data["internal_id"].(string)
			name, _ := data["name"].(string)
			if name != "" && toolID != "" {
				args, _ := data["args"].(string)
				tracker.updateToolCall(toolID, internalID, name, args)
				if round, _ := data["request_id"].(string); round != "" {
					ensureToolSnapshot(tracker.metas[toolCallKey(toolID, internalID)]).ToolRoundID = round
				}
				label, _ := data["target"].(string)
				if label == "" {
					label, _ = data["path"].(string)
				}
				if label != "" {
					tracker.updateToolProgress(toolID, internalID, name, "streaming", "", label,
						eventInt(data["content_lines_int"]), 0, eventInt(data["est_tokens_int"]))
				}
			}
		}
	case "tool_result":
		if data, ok := evt.Data.(map[string]any); ok {
			toolID, _ := data["tool_id"].(string)
			internalID, _ := data["internal_id"].(string)
			if toolID != "" {
				name, _ := data["name"].(string)
				result, _ := data["result"].(string)
				errFlag, _ := data["error"].(string)
				status := "success"
				if errFlag == "true" {
					status = "error"
				}
				tracker.updateToolResult(toolID, internalID, name, result, status, int64(eventInt(data["tool_dur_ms"])),
					eventInt(data["tool_est_tokens"]), eventInt(data["lines_added"]), eventInt(data["lines_removed"]))
				snapshot := ensureToolSnapshot(tracker.metas[toolCallKey(toolID, internalID)])
				snapshot.ToolOutcome = toolOutcomeFromEvent(data)
				snapshot.ToolStatus = snapshot.ToolOutcome.Status(errFlag == "true")
				snapshot.ToolPreviewPhase = snapshot.ToolOutcome.PreviewPhase(errFlag == "true")
				tracker.metas[toolCallKey(toolID, internalID)].ToolStatus = snapshot.ToolStatus
			}
		}
	case "tool_progress":
		if data, ok := evt.Data.(map[string]any); ok {
			toolID, _ := data["tool_id"].(string)
			internalID, _ := data["internal_id"].(string)
			if toolID == "" {
				return
			}
			name, _ := data["name"].(string)
			phase, _ := data["phase"].(string)
			detail, _ := data["detail"].(string)
			label, _ := data["path"].(string)
			tracker.updateToolProgress(toolID, internalID, name, phase, detail, label,
				eventInt(data["lines_added"]), eventInt(data["lines_removed"]), eventInt(data["tool_est_tokens"]))
		}
	case "blocking_auto":
		if data, ok := evt.Data.(map[string]any); ok {
			tool, _ := data["tool"].(string)
			tracker.setPendingPermTag(tool, "auto")
		} else if data, ok := evt.Data.(map[string]string); ok {
			tool := data["tool"]
			tracker.setPendingPermTag(tool, "auto")
		}
	case "blocking":
		if data, ok := evt.Data.(map[string]string); ok {
			tracker.setPendingPermTag(data["tool"], "")
		}
	case "confirmation_always":
		if data, ok := evt.Data.(map[string]string); ok {
			tracker.setPendingPermTag(data["tool"], "always")
		}
	case "permission_resolved":
		if data, ok := evt.Data.(map[string]any); ok {
			toolID, _ := data["tool_id"].(string)
			internalID, _ := data["internal_id"].(string)
			tool, _ := data["tool"].(string)
			decision, _ := data["decision"].(string)
			tracker.setPermTag(toolID, internalID, tool, decision)
		}
	}
}

func eventInt(value any) int {
	switch typed := value.(type) {
	case int:
		return typed
	case int64:
		return int(typed)
	case float64:
		return int(typed)
	default:
		return 0
	}
}

func (s *Session) finalizeTurn(
	agentMsgs []provider.ChatMessage,
	contextPrefixLen int,
	tracker *displayMetaTracker,
	finalContent string,
	msgID string,
	turnIdentity conversation.TurnIdentity,
	activeContext ...[]provider.ChatMessage,
) (resultErr error) {
	s.msgsMu.Lock()
	return s.finalizeTurnLocked(agentMsgs, contextPrefixLen, tracker, finalContent, msgID, "", turnIdentity, nil, activeContext...)
}

// finalizeTurnLocked owns release of msgsMu, including before the off-UI memory
// mirror. Root reconciliation and this publication must share one lock boundary:
// a control admitted between them would otherwise strand an already stopped run.
func (s *Session) finalizeTurnLocked(
	agentMsgs []provider.ChatMessage,
	contextPrefixLen int,
	tracker *displayMetaTracker,
	finalContent string,
	msgID string,
	runID string,
	turnIdentity conversation.TurnIdentity,
	seal *sessiondb.RecoveryCheckpoint,
	activeContext ...[]provider.ChatMessage,
) (resultErr error) {
	previousMessages := append([]provider.ChatMessage(nil), s.msgs...)
	previousTurns := append([]int(nil), s.msgTurns...)
	previousMetas := append([]sessiondb.DisplayMeta(nil), s.displayMetas...)
	previousCreated := append([]int64(nil), s.createdAts...)
	previousActive := append([]provider.ChatMessage(nil), s.activeContext...)
	previousRevision, previousGeneration, previousReason := s.contextRevision, s.contextGeneration, s.contextReason
	locked := true
	defer func() {
		if !locked {
			return
		}
		if resultErr != nil {
			s.msgs = previousMessages
			s.msgTurns = previousTurns
			s.displayMetas = previousMetas
			s.createdAts = previousCreated
			s.activeContext = previousActive
			s.contextRevision, s.contextGeneration, s.contextReason = previousRevision, previousGeneration, previousReason
		}
		s.msgsMu.Unlock()
	}()
	returned := append([]provider.ChatMessage(nil), agentMsgs...)
	if len(returned) > 0 && returned[0].Role == "system" {
		returned = returned[1:]
	}
	if contextPrefixLen > len(returned) {
		s.logger.Warn(
			"COMPACT", "prefix_mismatch",
			"expected", contextPrefixLen, "returned", len(returned),
		)
		contextPrefixLen = len(returned)
	}
	existing := make(map[string]provider.ChatMessage, len(s.msgs))
	for _, message := range s.msgs {
		if message.InternalID != "" {
			existing[message.InternalID] = message
		}
	}
	additions := make([]provider.ChatMessage, 0, len(returned)-contextPrefixLen)
	for i := contextPrefixLen; i < len(returned); i++ {
		message := returned[i]
		earlier, found := existing[message.InternalID]
		if !found && s.archive.tailOnly && message.InternalID != "" {
			// A later turn can carry a control outcome from the accepted
			// archive. Check its exact identity as we do for the live tail.
			var err error
			earlier, found, err = sessiondb.LoadAcceptedArchiveMessage(s.db, s.sessionID, message.InternalID)
			if err != nil {
				return err
			}
		}
		if found {
			if !reflect.DeepEqual(canonicalContextMessage(message), canonicalContextMessage(earlier)) {
				return &sessiondb.ContextMessageConflictError{InternalID: message.InternalID, Location: "live transcript"}
			}
			continue
		}
		if message.InternalID == "" {
			message.InternalID = newMessageID()
			returned[i].InternalID = message.InternalID
		}
		additions = append(additions, message)
	}
	additions = sanitizeMessages(additions)
	rawToolArgs := toolCallArgsIndex(returned)
	toolNames := make(map[string]string)
	toolProducers := make(map[string]conversation.TurnIdentity)
	for _, earlier := range returned {
		for _, call := range earlier.ToolCalls {
			toolNames[call.ID] = call.Function.Name
			toolProducers[toolCallKey(call.ID, call.InternalID)] = tracker.producer(earlier, turnIdentity)
			if call.InternalID != "" {
				toolNames[call.InternalID] = call.Function.Name
			}
		}
	}

	additionTurns := make([]int, 0, len(additions))
	additionMetas := make([]sessiondb.DisplayMeta, 0, len(additions))
	additionCreated := make([]time.Time, 0, len(additions))
	for i, m := range additions {
		createdAt := time.Now()
		if m.InternalID == "" {
			m.InternalID = newMessageID()
			additions[i].InternalID = m.InternalID
		}
		additionTurns = append(additionTurns, s.turnNumber)
		var dm sessiondb.DisplayMeta
		if isProviderControlMessage(m) {
			dm = sessiondb.DisplayMeta{
				SnapshotVersion: sessiondb.ConversationSnapshotVersion,
				DisplayRole:     "hidden_wire_context",
				ContextOnly:     true,
			}
			additionMetas = append(additionMetas, dm)
			additionCreated = append(additionCreated, createdAt)
			continue
		}
		switch m.Role {
		case "tool":
			dm = tracker.get(toolResultKey(m))
			if name := toolNames[toolResultKey(m)]; name != "" {
				dm.ToolName = name
			}
			dm.ToolStatus = persistedToolStatus(m, dm.ToolStatus)
		case "assistant":
			dm.DisplayRole = "assistant"
			if m.ReasoningContent != "" || m.Reasoning != "" {
				dm.DisplayRole = "thinking"
				dm.DurationMs = m.ReasoningDuration.Milliseconds()
			}
		case "user":
			dm.DisplayRole = "user"
			dm.DisplayContent = m.DisplayContent
			dm.ReferenceLabels = append([]string(nil), m.ReferenceLabels...)
			dm.Attachments = slices.Clone(m.Attachments)
		case "system":
			dm = sessiondb.DisplayMeta{
				SnapshotVersion: sessiondb.ConversationSnapshotVersion,
				DisplayRole:     "hidden_wire_context",
				ContextOnly:     true,
			}
		}
		if m.Role == "assistant" || m.Role == "tool" {
			producer := tracker.producer(m, turnIdentity)
			if route, ok := toolProducers[toolResultKey(m)]; m.Role == "tool" && ok {
				producer = route
			}
			dm.RunID = runID
			dm.TurnGeneration = turnIdentity.Generation
			dm.ProviderID = producer.ProviderID
			dm.AccountID = producer.AccountID
			dm.ModelID = producer.ModelID
			dm.ExecutionID = turnIdentity.ExecutionID
		}
		if m.Role != "system" {
			if tracker != nil {
				dm.Observed = tracker.recovery.displayTime(m)
			}
			dm = canonicalizeDisplayMeta(m, dm, rawToolArgs[toolResultKey(m)], len(s.msgs)+i, createdAt)
		}
		additionMetas = append(additionMetas, dm)
		additionCreated = append(additionCreated, createdAt)
	}

	if len(additions) > 0 {
		s.msgs = append(s.msgs, additions...)
		s.msgTurns = append(s.msgTurns, additionTurns...)
		s.displayMetas = append(s.displayMetas, additionMetas...)
		for _, when := range additionCreated {
			s.createdAts = append(s.createdAts, when.UnixNano())
		}
	}
	nextContext := returned
	if len(activeContext) > 0 && activeContext[0] != nil {
		nextContext = activeContext[0]
	}
	if s.contextGeneration == 0 {
		s.contextGeneration = 1
	}
	if s.contextReason == "" {
		s.contextReason = "session_start"
	}
	nextContext = canonicalContextMessages(inheritContextMessageIDs(canonicalContextMessages(nextContext), canonicalContextMessages(returned)))
	if !retainsContextSource(nextContext, s.activeContext) {
		return fmt.Errorf("finalization does not retain committed context revision %d", s.contextRevision)
	}
	nextCheckpoint := contextCheckpointContent(nextContext)
	checkpointChanged := nextCheckpoint != "" && contextCheckpointContent(s.activeContext) != nextCheckpoint
	expectedAppendContext := append(append([]provider.ChatMessage(nil), s.activeContext...), canonicalContextMessages(additions)...)
	contextChanged := !reflect.DeepEqual(nextContext, expectedAppendContext)
	if checkpointChanged {
		s.contextGeneration++
		s.contextReason = "automatic_compaction"
		contextChanged = true
	}
	s.activeContext = append([]provider.ChatMessage(nil), nextContext...)
	contextRevision := s.contextRevision
	deltas := make([]sessiondb.ContextMessageDelta, 0, len(additions))
	for i, message := range additions {
		deltas = append(deltas, contextDelta(message, additionMetas[i], additionTurns[i], additionCreated[i], s.sessionID))
	}

	turnMsgs := s.messagesForTurnLocked(s.turnNumber)
	turnNumber := s.turnNumber

	if s.db != nil {
		publication := sessiondb.ContextPublication{SessionID: s.sessionID, AgentID: s.sessionID,
			ExpectedRevision: contextRevision, ArchiveAdvance: s.archiveAdvanceLocked()}
		if seal != nil && publication.ArchiveAdvance != nil {
			publication.Recovery = seal
			publication.SealRecovery = true
			publication.RuntimeAgentID = seal.Status.AgentID
		}
		if contextChanged {
			for i, delta := range deltas {
				if !additionMetas[i].ContextOnly {
					publication.TranscriptAppend = append(publication.TranscriptAppend, delta)
				}
			}
			publication.Mutation.Replace = &sessiondb.ContextReplacement{Generation: s.contextGeneration, Reason: s.contextReason, Messages: append([]provider.ChatMessage(nil), nextContext...)}
			publication.ArchivePrevious = checkpointChanged
		} else {
			publication.Mutation.Append = deltas
		}
		state, err := sessiondb.PublishContext(s.db, publication)
		if err != nil {
			s.logger.Error("COMPACT", "context_state_persist_failed", "error", err.Error())
			return err
		}
		s.contextRevision, s.contextGeneration, s.contextReason = state.Revision, state.Generation, state.Reason
		if state.ArchiveHead != nil {
			s.archive.head, s.archive.local = *state.ArchiveHead, len(s.msgs)
			if s.archive.tailOnly {
				s.msgs, s.msgTurns, s.displayMetas, s.createdAts = nil, nil, nil, nil
				s.archive.local = 0
			}
		}
		s.activeContext = append([]provider.ChatMessage(nil), state.Messages...)
	} else if len(s.msgs) > 0 {
		return errors.New("session database is unavailable")
	}
	s.msgsMu.Unlock()
	locked = false

	if err := s.afterTurnMemory(turnNumber, turnMsgs, finalContent); err != nil {
		return err
	}

	if finalContent != "" {
		s.logger.Info("CONV", "assistant_msg", "msg_id", msgID, "len", len(finalContent))
	}
	return nil
}

// Agent request projection may copy canonical messages before locally assigned
// transcript IDs are attached. When the returned active context is otherwise
// byte-for-byte the expected append, retain those authoritative IDs so ordinary
// finalization stays an append rather than falsely replacing immutable history.
func inheritContextMessageIDs(actual, expected []provider.ChatMessage) []provider.ChatMessage {
	if len(actual) != len(expected) {
		return actual
	}
	result := append([]provider.ChatMessage(nil), actual...)
	for i := range result {
		if result[i].InternalID != "" || expected[i].InternalID == "" {
			continue
		}
		candidate := result[i]
		candidate.InternalID = expected[i].InternalID
		if reflect.DeepEqual(candidate, expected[i]) {
			result[i].InternalID = expected[i].InternalID
		}
	}
	return result
}

func contextCheckpointContent(messages []provider.ChatMessage) string {
	for _, message := range messages {
		if message.EffectiveOrigin() == provider.OriginCheckpoint {
			return message.ContentString()
		}
	}
	return ""
}

func persistedToolStatus(message provider.ChatMessage, current string) string {
	if message.ToolOutcome != nil && message.ToolOutcome.State != "" {
		return message.ToolOutcome.Status(message.ToolError)
	}
	if !message.ToolError {
		if current == "calling" || current == "streaming" {
			return "success"
		}
		return current
	}
	return "error"
}

// messagesForTurnLocked snapshots this turn's messages for its memory mirror.
// Caller holds msgsMu. Context copies carry no display text, so the human's
// own words for a steering message come from its transcript metadata, not
// from its wrapped prompt.
func (s *Session) messagesForTurnLocked(turn int) []provider.ChatMessage {
	var out []provider.ChatMessage
	for i, msgTurn := range s.msgTurns {
		if msgTurn == turn && i < len(s.msgs) {
			message := s.msgs[i]
			if message.DisplayContent == "" && i < len(s.displayMetas) {
				message.DisplayContent = s.displayMetas[i].DisplayContent
			}
			out = append(out, message)
		}
	}
	return out
}

type preparedInput struct {
	Message          provider.ChatMessage
	ReferenceLabels  []string
	Attachments      []attachment.Target
	Enrichment       []provider.ChatMessage
	AttachmentIssues []string
}

// inputPreparationError keeps the technical cause separate from the repair
// that is available while an unsent message is waiting.
type inputPreparationError struct {
	cause  error
	repair string
}

func (e inputPreparationError) Error() string    { return e.cause.Error() }
func (e inputPreparationError) Unwrap() error    { return e.cause }
func (e inputPreparationError) UserText() string { return e.repair }

// prepareInput never changes the submitted row. Its suffix is published with
// that row at admission, or appended once when an already-admitted turn starts.
func (s *Session) prepareInput(ctx context.Context, input provider.UserInput, cfg *Config, o *Orchestrator, retained ...provider.ChatMessage) (preparedInput, error) {
	result := preparedInput{Message: inputMessage(provider.NewTextMessage("user", input.Text), input)}
	result.Message.InternalID = input.InternalID
	if len(input.AttachmentSpans) > 0 {
		if !attachment.ValidSelection(input.Text, input.AttachmentSpans, input.ReferenceIDs) {
			return result, inputPreparationError{errors.New("invalid authored attachment selection"), "Remove or reattach the changed attachment."}
		}
		result.Attachments = slices.Clone(input.AttachmentSpans)
	} else if s.db != nil && len(input.ReferenceIDs) > 0 {
		refs, err := sessiondb.LoadPromptReferencesByIDs(s.db, input.ReferenceIDs)
		if err == nil {
			var selected []attachment.Target
			for _, ref := range refs {
				if ref.SessionID == s.sessionID && ref.Active() {
					selected = append(selected, attachment.Target{ReferenceID: ref.ID, Label: ref.DisplayName()})
				}
			}
			result.Attachments = attachment.Locate(input.Text, selected)
		}
	}
	result.Message.Attachments = slices.Clone(result.Attachments)
	if input.InternalID == "" {
		return result, errors.New("input preparation requires the immutable submitted input identity")
	}
	// A preflight Continue may follow a settings repair while its caller still
	// holds the old snapshot. Validate against the exact owning agent's selection.
	if o != nil && s.runtimeProfile != nil {
		cfg = s.runtimeProfile.EffectiveConfig(o.ID)
	}
	if cfg == nil {
		return result, errors.New("input preparation requires the selected session configuration")
	}
	if err := cfg.ValidateSelectedAgent(); err != nil {
		return result, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	category := cfg.ActiveDefaultCategory()
	var references, turnContext *provider.ChatMessage
	for i := range retained {
		message := &retained[i]
		var target **provider.ChatMessage
		switch message.InternalID {
		case input.InternalID + provider.InputReferencesSuffix:
			target = &references
		case input.InternalID + "-context":
			target = &turnContext
		default:
			continue
		}
		if message.Role != "user" || message.EffectiveOrigin() != provider.OriginRuntimeContext || message.EffectiveVisibility() != provider.VisibilityContextOnly {
			return result, fmt.Errorf("input %q has invalid retained preparation ownership", input.InternalID)
		}
		if *target != nil && (*target).Content != message.Content {
			return result, fmt.Errorf("input %q has conflicting immutable preparation data", input.InternalID)
		}
		*target = message
	}
	if s.archive.tailOnly && len(retained) != 0 {
		for _, replacement := range []struct {
			suffix string
			target **provider.ChatMessage
		}{{provider.InputReferencesSuffix, &references}, {"-context", &turnContext}} {
			suffix, target := replacement.suffix, replacement.target
			if *target != nil {
				continue
			}
			message, found, err := sessiondb.LoadAcceptedArchiveMessage(s.db, s.sessionID, input.InternalID+suffix)
			if err != nil {
				return result, err
			}
			if found {
				if message.Role != "user" || message.EffectiveOrigin() != provider.OriginRuntimeContext || message.EffectiveVisibility() != provider.VisibilityContextOnly {
					return result, fmt.Errorf("input %q has invalid archived preparation ownership", input.InternalID)
				}
				*target = &message
			}
		}
	}
	var message provider.ChatMessage
	var err error
	if len(input.ReferenceIDs) > 0 {
		if references != nil {
			message = *references
		} else {
			if turnContext != nil {
				return result, fmt.Errorf("input %q is missing its captured selected references; restore the exact preparation before Continue", input.InternalID)
			}
			selection := input
			selection.Text = ""
			message, result.ReferenceLabels, result.AttachmentIssues, err = s.buildUserMessageWithDisplay(selection, category.Model)
			if err != nil {
				if _, known := errors.AsType[inputPreparationError](err); known {
					return result, err
				}
				return result, inputPreparationError{err, "Stop the run. Send a new message with the attachments."}
			}
			message.InternalID = input.InternalID + provider.InputReferencesSuffix
			message.Origin, message.Visibility = provider.OriginRuntimeContext, provider.VisibilityContextOnly
			message.Collaboration = nil
		}
		// Capture precedes capability validation: an unsupported selection still
		// has an immutable preimage for repair, Stop and passive resume.
		result.Enrichment = append(result.Enrichment, message)
		var connection *provider.Provider
		parts := message.Content.Parts()
		var projected []provider.ContentPart
		copied := 0
		for index, part := range parts {
			modality := mediaPartModality(part)
			if modality == "" {
				continue
			}
			if connection == nil {
				connection, err = cfg.providerForCategory(category)
				if err != nil {
					return result, err
				}
			}
			// Project only new selections; never resample retained evidence.
			policy := tools.MediaReadPolicy{Model: category.Model, Standard: connection.ProtocolID(), Modalities: category.ModelModalities}
			if policy.CanReadVideo(part) {
				// Project at the request boundary so a model can request other
				// intervals without reopening the selected file.
				continue
			}
			if references == nil && policy.NeedsPreview(modality, part.MimeType) {
				summary, images, previewErr := policy.Preview(ctx, part.MimeType, part.Data, 0)
				if previewErr != nil {
					return result, inputPreparationError{previewErr, "Check FFmpeg or choose a model with native support."}
				}
				projected = append(projected, parts[copied:index]...)
				projected = append(projected, provider.ContentPart{Type: "text", Text: summary})
				projected = append(projected, images...)
				copied = index + 1
				continue
			}
			supported, known := provider.ModalityCapability(category.Model, modality)
			if category.ModelModalities != nil {
				supported, known = slices.Contains(category.ModelModalities, modality), true
			}
			if known && !supported {
				return result, inputPreparationError{
					fmt.Errorf("selected %s attachment is unsupported by model %q", modality, category.Model),
					"Choose a model that supports this attachment in Session Settings.",
				}
			}
			if !provider.ProtocolSupportsMedia(connection.ProtocolID(), modality, part.MimeType) {
				return result, inputPreparationError{
					fmt.Errorf("selected %s attachment (%s) is unsupported by protocol %q", modality, part.MimeType, connection.ProtocolID()),
					"Choose an account that supports this attachment in Session Settings.",
				}
			}
		}
		if copied != 0 {
			message.Content = provider.PartsContent(append(projected, parts[copied:]...))
			result.Enrichment[len(result.Enrichment)-1] = message
		}
	} else if references != nil {
		return result, fmt.Errorf("input %q has captured references without a selected reference identity", input.InternalID)
	}
	if turnContext != nil {
		result.Enrichment = append(result.Enrichment, *turnContext)
		return result, nil
	}
	parts := append([]string(nil), input.ContextParts...)
	if origin := input.EffectiveOrigin(); origin == provider.OriginHuman || origin == provider.OriginHumanSteering {
		if origin == provider.OriginHuman {
			// Steering carries the mentions it captured before its receipt.
			agentID := ""
			if o != nil {
				agentID = o.ID
			}
			mentions, err := s.captureMentionContext(ctx, agentID, "", input)
			if err != nil {
				if _, known := errors.AsType[inputPreparationError](err); !known {
					err = inputPreparationError{err, "Stop the run. Send a new message and pick the @ mention again."}
				}
				return result, err
			}
			parts = append(parts, mentions...)
			currentPlan, err := s.activePlanTurnContext(ctx)
			if err != nil {
				return result, fmt.Errorf("prepare current plan: %w", err)
			}
			if currentPlan != "" {
				parts = append(parts, currentPlan)
			}
		}
	}
	var runtimeParts []string
	if s.asyncMgr != nil {
		if status := turnloop.BuildAsyncCommandStatus(s.asyncMgr); status != "" {
			runtimeParts = append(runtimeParts, status)
		}
	}
	if o != nil {
		if runner := o.subAgentRunner(); runner != nil {
			if status := turnloop.BuildSubAgentStatus(runner.Manager()); status != "" {
				runtimeParts = append(runtimeParts, status)
			}
		}
	}
	if len(runtimeParts) > 0 {
		parts = append(parts, "## Runtime Status\n\n"+strings.Join(runtimeParts, "\n\n"))
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	// Even an empty snapshot marks preparation complete, avoiding mutable rereads
	// after Stop/Continue or passive resume of this same input identity.
	message = provider.NewTextMessage("user", rootprompt.TurnContext(strings.Join(parts, "\n\n")))
	message.InternalID = input.InternalID + "-context"
	message.Origin, message.Visibility = provider.OriginRuntimeContext, provider.VisibilityContextOnly
	result.Enrichment = append(result.Enrichment, message)
	return result, nil
}

func (s *Session) buildUserMessageWithDisplay(input provider.UserInput, model string) (provider.ChatMessage, []string, []string, error) {
	if len(input.ReferenceIDs) == 0 {
		return inputMessage(provider.NewTextMessage("user", input.Text), input), nil, nil, nil
	}
	if s.db == nil {
		return provider.ChatMessage{}, nil, nil, errors.New("selected references cannot be prepared: session database is unavailable; restore storage before Continue")
	}
	refs, err := sessiondb.LoadPromptReferencesByIDs(s.db, input.ReferenceIDs)
	if err != nil {
		return provider.ChatMessage{}, nil, nil, inputPreparationError{fmt.Errorf("load selected references: %w", err), referenceStorageRepair}
	}
	byID := make(map[string]sessiondb.Reference, len(refs))
	for _, ref := range refs {
		byID[ref.ID] = ref
	}
	authoredNames := make(map[string]string, len(input.AttachmentSpans))
	for _, span := range input.AttachmentSpans {
		authoredNames[span.ReferenceID] = span.Label
	}
	seen := make(map[string]bool, len(input.ReferenceIDs))
	var labels, issues []string
	var parts []provider.ContentPart
	omit := func(ref sessiondb.Reference, reason string) {
		labels = append(labels, ref.DisplayName())
		issues = append(issues, fmt.Sprintf("Attachment %s (%s) excluded: %s. Original message preserved; work continues.", ref.DisplayName(), ref.ID, reason))
		parts = append(parts, provider.ContentPart{Type: "text", Text: rootprompt.UnavailableAttachment(ref.ID, ref.DisplayName(), reason)})
	}
	if input.Text != "" {
		parts = append(parts, provider.ContentPart{Type: "text", Text: input.Text})
	}
referencesLoop:
	for _, id := range input.ReferenceIDs {
		if seen[id] {
			continue
		}
		seen[id] = true
		ref, found := byID[id]
		if !found || !ref.Active() {
			return provider.ChatMessage{}, nil, nil, fmt.Errorf("selected reference %q is missing or inactive; restore that exact reference before Continue", id)
		}
		if s.sessionID != "" && ref.SessionID != s.sessionID {
			return provider.ChatMessage{}, nil, nil, fmt.Errorf("selected reference %q belongs to another session; reselect it for this input owner", id)
		}
		if name, ok := authoredNames[id]; ok {
			ref.Label = name
		}
		var media *provider.ContentPart
		switch ref.Kind {
		case sessiondb.KindSkillMention, sessiondb.KindMCPServerMention:
			// The separate immutable input context carries the resolved
			// selection. Do not send the reference's private revision payload.
			labels = append(labels, ref.DisplayName())
			parts = append(parts, provider.ContentPart{Type: "text", Text: rootprompt.CapabilityMentionLabel(ref.DisplayName())})
			continue referencesLoop
		case sessiondb.KindPastedText, sessiondb.KindMCPTool, sessiondb.KindMCPContext:
			if ref.Content == "" {
				return provider.ChatMessage{}, nil, nil, fmt.Errorf("selected reference %q has no captured content; restore its preview before Continue", id)
			}
			if (ref.Kind == sessiondb.KindMCPTool || ref.Kind == sessiondb.KindMCPContext) && ref.Title == "" {
				return provider.ChatMessage{}, nil, nil, fmt.Errorf("selected MCP reference %q has no exact source identity; restore its preview before Continue", id)
			}
		case sessiondb.KindCodeSelection:
			// Captured lines may be empty for a range too large to attach; the
			// agent text then names the lines to read.
			if ref.Content == "" && ref.SourcePath == "" {
				return provider.ChatMessage{}, nil, nil, fmt.Errorf("selected code reference %q has no captured text or source path; reselect the code before Continue", id)
			}
		case sessiondb.KindPastedImage, sessiondb.KindPastedTextFile, sessiondb.KindSelectedFile:
			var info os.FileInfo
			if ref.FilePath != "" && (ref.Kind == sessiondb.KindPastedImage || ref.Content == "") {
				info, err = os.Lstat(ref.FilePath)
				if err != nil {
					if ref.Kind == sessiondb.KindPastedImage && os.IsNotExist(err) {
						omit(ref, "The captured image file is missing")
						continue referencesLoop
					}
					repair := "Check access to " + filepath.Base(ref.FilePath) + ", then select Continue run."
					if os.IsNotExist(err) {
						repair = "Restore " + filepath.Base(ref.FilePath) + ", then select Continue run."
					}
					return provider.ChatMessage{}, nil, nil, inputPreparationError{
						fmt.Errorf("selected reference %q at %q is unreadable: %w", id, ref.FilePath, err), repair,
					}
				}
				if !info.Mode().IsRegular() {
					return provider.ChatMessage{}, nil, nil, fmt.Errorf("selected reference %q must be a regular file; repair %q before Continue", id, ref.FilePath)
				}
			}
			modality, mime, isMedia := "", "", false
			if ref.Kind == sessiondb.KindPastedImage {
				modality, mime, isMedia = provider.ModalityImage, ref.Mime, true
			} else if ref.Kind == sessiondb.KindSelectedFile && ref.Content == "" && ref.FilePath != "" {
				modality, mime, isMedia = provider.MediaModalityFromPath(ref.FilePath)
			}
			limit := provider.MaxTextFileSizeFor(model)
			if isMedia {
				limit = provider.MaxImageFileSizeFor(model)
			}
			keep := limit
			if modality == provider.ModalityImage {
				limit = max(limit, provider.MaxPictureSource) // A large picture is made smaller below.
			}
			var data []byte
			if info != nil {
				if info.Size() > limit {
					return provider.ChatMessage{}, nil, nil, fmt.Errorf("selected reference %q exceeds the %d-byte model limit; repair %q before Continue", id, limit, ref.FilePath)
				}
				if isMedia {
					file, err := os.Open(ref.FilePath)
					if err != nil {
						return provider.ChatMessage{}, nil, nil, fmt.Errorf("read selected reference %q before Continue: %w", id, err)
					}
					data, err = io.ReadAll(io.LimitReader(file, limit+1))
					err = errors.Join(err, file.Close())
					if err != nil {
						return provider.ChatMessage{}, nil, nil, fmt.Errorf("read selected reference %q before Continue: %w", id, err)
					}
					if int64(len(data)) > limit {
						return provider.ChatMessage{}, nil, nil, fmt.Errorf("selected reference %q grew beyond its %d-byte model limit; repair its capture before Continue", id, limit)
					}
				} else if ext := strings.ToLower(filepath.Ext(ref.FilePath)); docconv.SupportedExt(ext) {
					markdown, metadata, err := docconv.ConvertFile(ref.FilePath)
					if err != nil {
						return provider.ChatMessage{}, nil, nil, fmt.Errorf("convert selected reference %q before Continue: %w", id, err)
					}
					ref.Content = docconv.Header(ref.FilePath, metadata) + markdown
				} else {
					preview, err := fileio.InspectFile(ref.FilePath, limit, fileio.DefaultHexHeadBytes)
					if err != nil {
						return provider.ChatMessage{}, nil, nil, fmt.Errorf("read selected reference %q before Continue: %w", id, err)
					}
					if preview.Truncated {
						return provider.ChatMessage{}, nil, nil, fmt.Errorf("selected reference %q grew beyond its %d-byte model limit; repair its capture before Continue", id, limit)
					}
					ref.Content = preview.ReadableText()
				}
			} else if isMedia && ref.Content != "" {
				if int64(len(ref.Content)) > provider.MaxInlineContentSizeFor(model) {
					return provider.ChatMessage{}, nil, nil, fmt.Errorf("selected reference %q exceeds the inline media limit; repair its captured media before Continue", id)
				}
				data, err = base64.StdEncoding.DecodeString(ref.Content)
				if err != nil {
					if ref.Kind == sessiondb.KindPastedImage {
						omit(ref, "The captured image encoding is invalid")
						continue referencesLoop
					}
					return provider.ChatMessage{}, nil, nil, fmt.Errorf("selected reference %q contains invalid Base64 media; repair its capture before Continue: %w", id, err)
				}
			} else if ref.Content == "" {
				if ref.Kind == sessiondb.KindPastedImage {
					omit(ref, "The image capture is empty")
					continue referencesLoop
				}
				return provider.ChatMessage{}, nil, nil, fmt.Errorf("selected reference %q has no readable content or file; restore its capture before Continue", id)
			}
			if isMedia {
				if len(data) == 0 && ref.Kind == sessiondb.KindPastedImage {
					omit(ref, "The image capture is empty")
					continue referencesLoop
				}
				if modality == provider.ModalityImage {
					if int64(len(data)) > keep {
						smaller, _, err := provider.PreparePicture(context.Background(), "", data, keep)
						if err != nil {
							omit(ref, "The image is too large and cannot be made smaller")
							continue referencesLoop
						}
						data = smaller
					}
					// The bytes decide, not the name of the file.
					if actual := provider.MediaMIME(data); strings.HasPrefix(actual, "image/") {
						mime = actual
					}
				}
				if len(data) == 0 || int64(len(data)) > limit {
					return provider.ChatMessage{}, nil, nil, fmt.Errorf("selected reference %q has empty or oversized media; repair its capture before Continue", id)
				}
				if mime == "" {
					mime = provider.MediaMIME(data)
				}
				if (modality == provider.ModalityAudio || modality == provider.ModalityVideo) && provider.MediaMIME(data) != mime {
					return provider.ChatMessage{}, nil, nil, fmt.Errorf("selected %s attachment does not match %q", modality, mime)
				}
				part := provider.ContentPart{MimeType: mime, Filename: filepath.Base(ref.FilePath)}
				switch modality {
				case provider.ModalityImage:
					if err := provider.ValidateImageBytes(mime, data); err != nil {
						omit(ref, err.Error())
						continue referencesLoop
					}
					part.Type, part.ImageURL = "image_url", &provider.ImageURL{URL: "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)}
				case provider.ModalityPDF:
					part.Type, part.Data = "document", data
				case provider.ModalityAudio:
					part.Type, part.Data = "audio", data
				case provider.ModalityVideo:
					part.Type, part.Data = "video", data
				}
				media = &part
				ref.Mime = mime
				ref.Content = ""
			}
		default:
			return provider.ChatMessage{}, nil, nil, fmt.Errorf("selected reference %q has unsupported kind %q; repair its capture before Continue", id, ref.Kind)
		}
		if !utf8.ValidString(ref.Content) || int64(len(ref.Content)) > provider.MaxTextFileSizeFor(model) {
			return provider.ChatMessage{}, nil, nil, fmt.Errorf("selected reference %q requires complete UTF-8 text within the model limit; repair its capture before Continue", id)
		}
		labels = append(labels, ref.DisplayName())
		parts = append(parts, provider.ContentPart{Type: "text", Text: ref.AgentText()})
		if media != nil {
			parts = append(parts, *media)
		}
	}
	return inputMessage(provider.NewMultiPartMessage("user", parts), input), labels, issues, nil
}

func inputMessage(message provider.ChatMessage, input provider.UserInput) provider.ChatMessage {
	message.Origin = input.EffectiveOrigin()
	if input.Collaboration != nil {
		attribution := *input.Collaboration
		attribution.RecipientIDs = append([]string(nil), input.Collaboration.RecipientIDs...)
		attribution.RecipientNames = append([]string(nil), input.Collaboration.RecipientNames...)
		message.Collaboration = &attribution
	}
	if message.Origin == provider.OriginHuman || message.Origin == provider.OriginHumanSteering || message.Origin == provider.OriginPeer {
		message.Visibility = provider.VisibilityConversation
	} else {
		message.Visibility = provider.VisibilityContextOnly
	}
	return message
}

// compactionChoice is when an agent compacts and how much it keeps: its own
// choice, or else the one for every agent.
func (c *Config) compactionChoice(percent, keep *int) (int, int) {
	if c != nil {
		percent, keep = cmp.Or(percent, c.Agents.Compaction.Percent), cmp.Or(keep, c.Agents.Compaction.KeepTokens)
	}
	return turnloop.CompactionPercentSetting(percent), turnloop.RetentionSetting(keep)
}
