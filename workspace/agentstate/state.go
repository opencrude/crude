package agentstate

import (
	"encoding/hex"
	"time"
	"unicode/utf8"

	"crude/workspace/transcript"

	"crude/agent/collaboration"
	"crude/agent/sessiondb"
	"crude/agent/turnloop"
	"crude/types/conversation"
	"crude/types/reasoning"
	"crude/types/recovery"
)

// IdleTickInterval is the cadence for the idle typing indicator.
const IdleTickInterval = 400 * time.Millisecond

// State holds one agent's transcript and live turn state.
type State struct {
	ID        string
	Messages  *transcript.Conversation
	Streaming bool
	Thinking  bool
	// Running remains true across provider waits, permission prompts, and tool
	// execution. Streaming/Thinking describe output shape; Running owns the
	// turn lifecycle and prevents tool gaps from being reported as idle.
	Running          bool
	Cancelling       bool
	ActiveCompaction transcript.TurnStatus
	Recovery         recovery.Status
	LastTokenTime    time.Time
	SpinFrame        int
	ActiveTyping     bool
	Completed        bool
	Status           string
	Logger           stateLogger

	ReasoningMode reasoning.Kind

	// Index of the last blocking question message in the message list,
	// so it can be updated in-place when the user confirms/denies.
	// Set to -1 when no blocking message was appended (new compact-tag mode).
	BlockingMsgIdx int

	// PendingPermTag stores a permission result that should be attached to the
	// next tool_call's message as a PermTag suffix. Values: "allowed",
	// "always", "auto". Cleared after being applied.
	PendingPermTag string
	// PendingPermTool stores the tool name that the pending tag applies to,
	// so it's only applied to the correct tool message.
	PendingPermTool string
	PendingBlockID  string
	// Goal is the last goal this main agent reported, for transition rows.
	Goal            *conversation.Goal
	TurnIdentity    conversation.TurnIdentity
	runtimeIdentity conversation.RuntimeEventIdentity
	runtimeEventIDs map[string]struct{}
	terminal        bool
}

// New binds the agent reducer to the supplied transcript, or an empty one.
func New(id string, messages *transcript.Conversation, lg stateLogger) *State {
	if messages == nil {
		messages = transcript.New()
	}
	return &State{
		ID:              id,
		Messages:        messages,
		Logger:          lg,
		runtimeEventIDs: make(map[string]struct{}),
	}
}

// AcceptRuntimeEvent admits one exact backend envelope. Same-run semantic
// evidence remains admissible after terminal UI state, while duplicates,
// replaced runs, wrong owners and non-monotonic sequences fail closed.
func (a *State) AcceptRuntimeEvent(id conversation.RuntimeEventIdentity) bool {
	if a == nil || !id.Valid() || id.AgentID != a.ID || id.OwnerID == "" {
		return false
	}
	if _, duplicate := a.runtimeEventIDs[id.EventID]; duplicate {
		return false
	}
	current := a.runtimeIdentity
	if current.Valid() {
		if id.OwnerID != current.OwnerID || id.RuntimeEpoch < current.RuntimeEpoch || id.Generation < current.Generation {
			return false
		}
		if id.RuntimeEpoch == current.RuntimeEpoch && id.Generation == current.Generation {
			if id.RunID != current.RunID || id.Sequence <= current.Sequence {
				return false
			}
		}
	}
	if current.Valid() && (id.RuntimeEpoch > current.RuntimeEpoch || id.Generation > current.Generation) {
		a.terminal, a.Completed, a.Cancelling = false, false, false
	}
	a.runtimeIdentity = id
	if len(a.runtimeEventIDs) >= 256 {
		a.runtimeEventIDs = make(map[string]struct{})
	}
	a.runtimeEventIDs[id.EventID] = struct{}{}
	return true
}

// Tick updates the typing indicator without changing the turn lifecycle.
func (a *State) Tick(spinFrame int) {
	if a.Messages != nil {
		a.Messages.AdvanceToolLifecycles(time.Now())
	}
	a.SpinFrame = spinFrame
}

// ComputeActiveTyping reports whether recent output should show typing.
func (a *State) ComputeActiveTyping() bool {
	return (a.Streaming || a.Thinking) && !a.LastTokenTime.IsZero() && time.Since(a.LastTokenTime) < 400*time.Millisecond
}

// NewerTurnRecovery reports a recovery status from a turn newer than the last
// announced one. A turn's preflight (history, guidance, configuration) runs
// before turn_started, so it can need attention while the previous turn still
// looks finished; that status must reach the user, never be dropped as late.
// An explicit Stop in progress still wins.
func (a *State) NewerTurnRecovery(evt Event) bool {
	status, ok := evt.Data.(recovery.Status)
	return ok && evt.Type == "recovery" && !a.Cancelling && status.Generation > a.TurnIdentity.Generation
}

// ApplySessionFact applies a fact about the session rather than a turn (its
// goal, a recorded status row). Facts apply whatever state the turn is in.
func (a *State) ApplySessionFact(evt Event) bool {
	switch evt.Type {
	case "goal":
		a.applyGoalEvent(evt.Data)
	case "loops", "session_access", "session_questions":
		// The session remains authoritative; this event invalidates the
		// detached agent snapshot for all connected shells.
	case "voice_dialogue":
		rows, ok := evt.Data.([]conversation.Message)
		if !ok || a.Messages == nil {
			return false
		}
		for _, row := range rows {
			a.Messages.AppendMessageIfAbsent(row)
		}
	case "status_row":
		if row, ok := evt.Data.(sessiondb.StatusRow); ok && a.Messages != nil {
			a.Messages.AppendMessageIfAbsent(StatusRow(row))
		}
	default:
		return false
	}
	return true
}

// ApplyEvent mutates canonical agent state and returns presentation-neutral effects.
func (a *State) ApplyEvent(evt Event) Effects {
	var effects Effects
	if a.ApplySessionFact(evt) {
		return effects
	}
	target := a.Messages
	if !a.AcceptCompactionEvent(evt) {
		return effects
	}
	if evt.Type == "connection_changed" {
		identity, ok := ParseTurnIdentity(evt.Data)
		if !ok || !target.SwitchConnection(identity) {
			return effects
		}
		if a.TurnIdentity.ProviderID != identity.ProviderID || a.TurnIdentity.AccountID != identity.AccountID || a.TurnIdentity.ModelID != identity.ModelID {
			a.ReasoningMode = reasoning.Unknown
		}
		a.TurnIdentity = identity
		return effects
	}
	if evt.Type == "turn_started" {
		identity, ok := ParseTurnIdentity(evt.Data)
		if !ok || identity.Generation < a.TurnIdentity.Generation {
			return effects
		}
		if !target.BeginTurn(identity) {
			return effects
		}
		fresh := identity.Generation > a.TurnIdentity.Generation
		if fresh {
			a.terminal, a.Completed, a.Cancelling = false, false, false
		}
		if a.TurnIdentity.ProviderID != identity.ProviderID || a.TurnIdentity.AccountID != identity.AccountID || a.TurnIdentity.ModelID != identity.ModelID {
			a.ReasoningMode = reasoning.Unknown
		}
		a.TurnIdentity = identity
		// A turn that no person started, such as one for a subagent's result, has
		// no accepted input before it. It runs from here: the first phase can come
		// seconds later, and until then it must not look like a finished turn.
		if fresh && !a.IsActive() {
			a.beginWork()
			effects.setThinking(true, false, false)
		}
		return effects
	}
	if a.TurnIdentity.Generation > 0 {
		target.BeginTurn(a.TurnIdentity)
	}
	// Events already queued before a cancel request must not reactivate the
	// turn while its terminal done/error event catches up through the UI pump.
	cancelledRecovery := false
	if status, ok := evt.Data.(recovery.Status); ok && evt.Type == "recovery" {
		cancelledRecovery = status.State == recovery.Cancelled || status.State == recovery.Continued
	}
	inactive := (a.Cancelling || a.terminal || a.Completed) && !a.NewerTurnRecovery(evt)
	// Manual compaction is a separate session operation, not a new model turn.
	// Keep the old turn terminal so late output cannot animate again, but admit
	// the new operation's lifecycle even after that turn completed or stopped.
	manualCompaction := !a.Cancelling && !a.Completed && isManualCompactionEvent(evt)
	if inactive && !manualCompaction && evt.Type != "done" && evt.Type != "error" && evt.Type != "usage" &&
		evt.Type != "stream_token" && evt.Type != "thinking" && evt.Type != "tool_result" &&
		evt.Type != "context_compaction_cancelled" && evt.Type != "context_compaction_failed" &&
		evt.Type != "context_compacted" && evt.Type != "collaboration_message" && evt.Type != "reasoning_classified" && !cancelledRecovery {
		return effects
	}

	switch evt.Type {
	case "collaboration_message":
		event, ok := evt.Data.(collaboration.Event)
		if !ok || event.ID == "" {
			return effects
		}
		target.AppendMessageIfAbsent(collaboration.TranscriptMessage(event))

	case "context_compaction_started":
		status := parseCompactionStatus("compaction_preparing", evt.Data)
		a.ActiveCompaction = status
		a.Running = true
		a.Thinking = true
		a.Streaming = false
		a.Cancelling = false
		target.UpdateTurnStatus(status)
		effects.setStatus("Preparing context compaction")
		effects.setThinking(true, false, false)

	case "context_compaction_stage":
		status := parseCompactionStatus("compaction_extracting", evt.Data)
		a.ActiveCompaction = status
		a.Running = true
		a.Thinking = true
		a.Streaming = false
		target.UpdateTurnStatus(status)
		effects.setStatus(status.StageName)
		effects.setThinking(true, false, false)

	case "context_compaction_retrying":
		status := parseCompactionStatus("compaction_retrying", evt.Data)
		a.ActiveCompaction = status
		a.Running = true
		a.Thinking = true
		a.Streaming = false
		target.UpdateTurnStatus(status)
		effects.setStatus("Recovering context compaction")
		effects.setThinking(true, false, false)

	case "context_compaction_committing":
		status := parseCompactionStatus("compaction_committing", evt.Data)
		a.ActiveCompaction = status
		a.Running = true
		a.Thinking = true
		a.Streaming = false
		target.UpdateTurnStatus(status)
		effects.setStatus("Saving compacted context")
		effects.setThinking(true, false, false)

	case "context_compacted":
		status := parseCompactionStatus("compaction_completed", evt.Data)
		target.UpdateTurnStatus(status)
		if IsSessionCompactionTrigger(status.Trigger) {
			a.Running = false
			a.Thinking = false
			a.Streaming = false
			a.Cancelling = false
			effects.setThinking(false, false, false)
		}
		a.ActiveCompaction = transcript.TurnStatus{}
		effects.setStatus("Context compacted")

	case "context_compaction_cancelled":
		status := parseCompactionStatus("compaction_cancelled", evt.Data)
		target.UpdateTurnStatus(status)
		// Cancelling a turn-owned checkpoint settles its row, not the turn
		// that is still stopping. Its own terminal event releases that fence.
		if IsSessionCompactionTrigger(status.Trigger) {
			values, _ := evt.Data.(map[string]any)
			rows, _ := values["cancelled_inputs"].([]sessiondb.StatusRow)
			for _, row := range rows {
				target.CancelQueuedInput(StatusRow(row))
			}
			a.Running, a.Thinking, a.Streaming, a.Cancelling = false, false, false, false
			effects.setThinking(false, false, false)
		}
		if a.ActiveCompaction.OperationID == status.OperationID {
			a.ActiveCompaction = transcript.TurnStatus{}
			effects.setStatus("Context compaction cancelled")
		}

	case "context_compaction_failed":
		status := parseCompactionStatus("compaction_failed", evt.Data)
		target.UpdateTurnStatus(status)
		if values, _ := evt.Data.(map[string]any); values != nil {
			if deferred, _ := values["deferred"].(bool); deferred {
				// The run keeps its full context and continues; the boundary row
				// records why, and nothing stays active or needs attention.
				a.ActiveCompaction = transcript.TurnStatus{}
				effects.setStatus("Compaction deferred")
				break
			}
		}
		if IsSessionCompactionTrigger(status.Trigger) {
			a.Running = false
			a.Thinking = false
			a.Streaming = false
			a.Cancelling = false
			effects.setThinking(false, false, false)
			a.ActiveCompaction = transcript.TurnStatus{}
		} else {
			a.ActiveCompaction = status
		}
		effects.setStatus("Compaction failed")

	case "phase":
		status, ok := ParseAgentPhase(evt.Data)
		if ok {
			if status.Phase == "preparing" {
				target.BeginResponse(EventString(evt.Data, "request_id"))
			}
			a.Running = true
			a.Thinking = true
			a.Streaming = false
			if !a.Cancelling {
				switch status.Phase {
				case "preparing", "waiting_provider":
					target.UpdateTurnStatus(status)
				case "executing":
					target.ClearTurnStatus()
				}
			}
			effects.setThinking(true, false, false)
		}

	case "retry":
		if data, ok := evt.Data.(map[string]any); ok && !a.Cancelling {
			reason, _ := data["reason"].(string)
			backoff, _ := data["backoff"].(float64)
			target.UpdateTurnStatus(transcript.TurnStatus{Phase: "retrying", Detail: reason, RetryAttempt: int(phaseInt64(data["attempt"])) + 1, RetryLimit: int(phaseInt64(data["limit"])), RetryAt: time.Now().Add(time.Duration(backoff * float64(time.Second)))})
			effects.setStatus("Recovering provider connection")
		}
	case "recovery":
		status, ok := evt.Data.(recovery.Status)
		if !ok || status.ID == "" || status.AgentID != "" && status.AgentID != a.ID ||
			status.Generation > 0 && status.Generation < a.TurnIdentity.Generation {
			return effects
		}
		target.MarkAllThinkingInterrupted()
		target.MarkStreamingToolsCancelled()
		target.ClearTurnStatus()
		target.UpdateRecovery(status)
		a.Recovery = status
		a.ActiveCompaction = transcript.TurnStatus{}
		a.Thinking, a.Streaming = false, false
		// Waiting for configuration is still an owned, unfinished turn.
		a.Running = status.State != recovery.Interrupted && status.State != recovery.Cancelled &&
			status.State != recovery.Continued && status.State != recovery.Failed
		a.Cancelling, a.Completed = false, false
		effects.setStatus(status.Summary)
		effects.setThinking(a.Running, false, false)
	case "thinking":
		if delta, ok := evt.Data.(reasoning.Delta); ok && delta.Kind != reasoning.Encrypted && target.AcceptsStreamText(conversation.RoleThinking, delta.Text) {
			a.logIfInvalidUTF8("thinking", delta.Text)
			if inactive {
				// Reasoning queued behind Stop or completion is not accepted
				// evidence: it must not open a new thought (and shell pane) per
				// delta or reactivate the stopped turn. The thought already
				// retained keeps its interrupted/settled state.
				break
			}
			target.ClearTurnStatus()
			delta.Text = SanitizeForTerminal(delta.Text)
			target.AppendReasoning(delta)
			if delta.Kind.IsSummary() || delta.Kind.IsRaw() {
				a.ReasoningMode = delta.Kind
			}
			a.Running, a.Thinking = true, true
			effects.setStatus("Thinking")
			effects.setThinking(true, false, false)
			a.LastTokenTime = time.Now()
		}
	case "reasoning_classified":
		if kind, ok := evt.Data.(reasoning.Kind); ok {
			target.SetLatestThinkingKind(kind)
			if kind.IsSummary() || kind.IsRaw() {
				a.ReasoningMode = kind
			}
		}

	case "stream_token":
		if s, ok := evt.Data.(string); ok && target.AcceptsStreamText(conversation.RoleAssistant, s) {
			a.logIfInvalidUTF8("stream_token", s)
			s = SanitizeForTerminal(s)
			if !a.Streaming && !inactive {
				target.MarkAllThinkingDone()
			}
			if !inactive {
				a.Running, a.Streaming = true, true
				effects.setStatus("Receiving response")
				effects.setThinking(true, true, false)
			}
			target.EnsureAssistant()
			target.AppendToken(s)
			a.LastTokenTime = time.Now()
		}

	case "stream_text_end":
		target.EndText()

	case "tool_call_streaming":
		a.Running = true
		a.Thinking = true
		finishThinkingBlocks(target)
		if a.Streaming {
			a.Streaming = false
		}
		effects.setThinking(true, false, false)
		a.handleToolCallStreaming(evt, target, &effects)
		return effects

	case "tool_call":
		a.Running = true
		a.Thinking = true
		finishThinkingBlocks(target)
		if a.Streaming {
			a.Streaming = false
		}
		effects.setThinking(true, false, false)
		a.handleToolCall(evt, target, &effects)
		return effects

	case "tool_progress":
		a.Running = true
		a.Thinking = true
		finishThinkingBlocks(target)
		effects.setThinking(true, false, false)
		a.handleToolProgress(evt, target, &effects)
		return effects

	case "tool_result":
		if !inactive {
			a.Running, a.Thinking = true, true
			finishThinkingBlocks(target)
			effects.setThinking(true, false, false)
		}
		a.handleToolResult(evt, target, &effects)
		return effects

	case "permission_resolved":
		a.Running = true
		a.Thinking = true
		finishThinkingBlocks(target)
		effects.setThinking(true, false, false)
		a.handlePermissionResolved(evt, target, &effects)
		return effects

	case "blocking":
		a.Running = true
		finishThinkingBlocks(target)
		a.handleBlocking(evt, target, &effects)
		return effects

	case "blocking_auto":
		a.handleBlockingAuto(evt, target)
		return effects

	case "blocking_complete":
		blockID := ""
		switch data := evt.Data.(type) {
		case map[string]string:
			blockID = data["block_id"]
		case map[string]any:
			blockID, _ = data["block_id"].(string)
		}
		if blockID != "" && a.PendingBlockID != "" && blockID != a.PendingBlockID {
			return effects
		}
		effects.DismissPrompt, effects.DismissBlockID = true, blockID
		a.PendingBlockID = ""
		a.Running = true
		a.Thinking = true
		effects.setThinking(true, false, false)
		a.BlockingMsgIdx = -1

	case "done":
		a.terminal = true
		a.handleDone(evt, target, &effects)
		return effects

	case "error":
		a.terminal = true
		compactionFailure := a.ActiveCompaction.OperationID != "" && a.ActiveCompaction.Phase == "compaction_failed"
		target.MarkAllThinkingInterrupted()
		target.MarkStreamingToolsCancelled()
		errMsg := FormatErr(evt.Data)
		if !compactionFailure {
			target.MarkError(errMsg)
		}
		a.Thinking = false
		a.Streaming = false
		a.Running = false
		a.Cancelling = false
		a.PendingPermTag = ""
		a.PendingPermTool = ""
		a.PendingBlockID = ""
		a.BlockingMsgIdx = -1
		a.ActiveCompaction = transcript.TurnStatus{}
		effects.setThinking(false, false, false)
		effects.Error = &ErrorResult{AgentID: a.ID, Err: errMsg}
		return effects
	}

	return effects
}

func isManualCompactionEvent(evt Event) bool {
	switch evt.Type {
	case "context_compaction_started", "context_compaction_stage", "context_compaction_retrying", "context_compaction_committing",
		"context_compacted", "context_compaction_cancelled", "context_compaction_failed":
		return IsSessionCompactionTrigger(EventString(evt.Data, "trigger")) && EventString(evt.Data, "request_id") != ""
	}
	return false
}

// IsSessionCompactionTrigger reports a compaction that is its own session
// operation after a turn ended: a human /compact, or the workspace Errand's
// compaction when its agentic loop ends. Other triggers run inside a turn.
func IsSessionCompactionTrigger(trigger string) bool {
	return trigger == turnloop.CompactionTriggerManual || trigger == turnloop.CompactionTriggerLoopEnd
}

// AcceptCompactionEvent reports whether a session compaction may update this
// state. It cannot reopen a settled operation or bypass active cancellation.
func (a *State) AcceptCompactionEvent(evt Event) bool {
	if !isManualCompactionEvent(evt) {
		return true
	}
	id := EventString(evt.Data, "request_id")
	if a.Completed || a.ActiveCompaction.OperationID != "" && a.ActiveCompaction.OperationID != id {
		return false
	}
	switch a.Messages.OperationPhase(id) {
	case "compaction_completed", "compaction_cancelled", "compaction_failed", "compaction_interrupted":
		return false
	}
	if evt.Type == "context_compaction_started" {
		return !a.Cancelling
	}
	return a.ActiveCompaction.OperationID == id
}

func parseCompactionStatus(phase string, data any) transcript.TurnStatus {
	status := transcript.TurnStatus{Phase: phase}
	values, ok := data.(map[string]any)
	if !ok {
		return status
	}
	status.BeforeTokens = int(phaseInt64(values["before_tokens"]))
	status.AfterTokens = int(phaseInt64(values["after_tokens"]))
	status.OperationID, _ = values["request_id"].(string)
	status.Trigger, _ = values["trigger"].(string)
	status.StageName, _ = values["stage_label"].(string)
	status.StageIndex = int(phaseInt64(values["stage"]))
	status.Completed = int(phaseInt64(values["completed_stages"]))
	status.StageCount = int(phaseInt64(values["stage_count"]))
	status.RetryAttempt = int(phaseInt64(values["retry"]))
	status.RetryLimit = int(phaseInt64(values["retry_limit"]))
	status.ContextWindow = int(phaseInt64(values["context_window"]))
	status.Detail, _ = values["error"].(string)
	if phase == "compaction_completed" && status.Detail == "" {
		audit, _ := values["audit"].(string)
		status.Detail = transcript.CompactionDetail(audit, status.AfterTokens)
	}
	status.AccountID, _ = values["account_id"].(string)
	status.ProviderID, _ = values["provider_id"].(string)
	status.ModelID, _ = values["model_id"].(string)
	// The checkpoint writer: "native", "errand" or "model".
	status.Provider, _ = values["writer"].(string)
	if status.StageCount == 0 {
		status.StageCount = 4
	}
	if status.RetryLimit == 0 {
		status.RetryLimit = 3
	}
	return status
}

// ParseTurnIdentity decodes the producing route and generation of a turn.
func ParseTurnIdentity(data any) (conversation.TurnIdentity, bool) {
	identity, ok := data.(conversation.TurnIdentity)
	if ok {
		return identity, identity.Generation > 0 && identity.ModelID != ""
	}
	values, ok := data.(map[string]any)
	if !ok {
		return conversation.TurnIdentity{}, false
	}
	identity.AccountID, _ = values["account_id"].(string)
	identity.ProviderID, _ = values["provider_id"].(string)
	identity.ModelID, _ = values["model_id"].(string)
	identity.ThinkingEffort, _ = values["thinking_effort"].(string)
	identity.Generation = uint64(phaseInt64(values["generation"]))
	return identity, identity.Generation > 0 && identity.ModelID != ""
}

// SubmitInput starts the live state for accepted human input.
func (a *State) SubmitInput(string) { a.beginWork() }

// beginWork shows a turn that runs and has no output yet.
func (a *State) beginWork() {
	a.Running = true
	a.Cancelling = false
	a.Thinking = true
	a.Streaming = false
	a.PendingPermTag = ""
	a.PendingPermTool = ""
	a.PendingBlockID = ""
	a.BlockingMsgIdx = -1
	a.Messages.UpdateTurnStatus(transcript.TurnStatus{Phase: "preparing"})
}

// BeginCancellation transitions live presentation immediately while the
// backend context shuts down. Terminal acknowledgement still owns final turn
// completion, but queued pre-cancel events can no longer resume animation.
func (a *State) BeginCancellation() {
	if a == nil {
		return
	}
	if a.Messages != nil {
		a.Messages.MarkAllThinkingInterrupted()
		a.Messages.MarkStreamingToolsCancelled()
		if a.ActiveCompaction.OperationID != "" {
			status := a.ActiveCompaction
			status.Phase = "compaction_cancelling"
			status.Detail = ""
			a.Messages.UpdateTurnStatus(status)
		} else {
			a.Messages.UpdateTurnStatus(transcript.TurnStatus{Phase: "cancelling"})
		}
	}
	a.Running = false
	a.Thinking = false
	a.Streaming = false
	a.Cancelling = true
	a.PendingPermTag = ""
	a.PendingPermTool = ""
	a.PendingBlockID = ""
	a.BlockingMsgIdx = -1
}

// IsActive reports whether the turn still owns running work.
func (a *State) IsActive() bool {
	return a.Running || a.Streaming || a.Thinking
}

// HasCancellableWork reports a live turn, pending prompt or compaction that a
// cancel can stop. A turn already stopping or a finished agent has none, so
// repeated cancels never re-enter the stopping boundary of an idle agent.
// Recovery parked for retry is decided by its own incident (CanRetry).
func (a *State) HasCancellableWork() bool {
	if a == nil || a.Cancelling || a.Completed {
		return false
	}
	return a.IsActive() || a.PendingBlockID != "" || a.ActiveCompaction.OperationID != ""
}

// CanStop is the single Stop precondition for every entry point: live work,
// or a recovery parked for retry. Entering the stopping boundary without one
// would never receive the terminal acknowledgement that clears it.
func (a *State) CanStop() bool {
	if a == nil || a.Cancelling || a.Completed {
		return false
	}
	return a.HasCancellableWork() || a.RecoveryStatus().CanRetry()
}

func finishThinkingBlocks(target *transcript.Conversation) {
	if target != nil {
		target.MarkAllThinkingDone()
	}
}

// ParseAgentPhase decodes the structured progress phase emitted by the agent.
func ParseAgentPhase(data any) (status transcript.TurnStatus, ok bool) {
	switch value := data.(type) {
	case map[string]any:
		status.Phase, _ = value["name"].(string)
		status.Provider, _ = value["provider"].(string)
		switch number := value["progress"].(type) {
		case int:
			status.Progress = number
		case float64:
			status.Progress = int(number)
		}
		status.UploadedBytes = phaseInt64(value["uploaded_bytes"])
		status.TotalBytes = phaseInt64(value["total_bytes"])
		return status, status.Phase != ""
	default:
		return transcript.TurnStatus{}, false
	}
}

func phaseInt64(value any) int64 {
	switch number := value.(type) {
	case int:
		return int64(number)
	case int64:
		return number
	case float64:
		return int64(number)
	default:
		return 0
	}
}

func (a *State) logIfInvalidUTF8(eventType, s string) {
	if utf8.ValidString(s) {
		return
	}
	badOff := -1
	badBytes := []byte{}
	for i := 0; i < len(s); {
		_, size := utf8.DecodeRuneInString(s[i:])
		if size == 0 {
			break
		}
		if size == 1 && s[i] < 0x80 {
			i++
			continue
		}
		rn := rune(s[i])
		if rn == utf8.RuneError {
			if badOff == -1 {
				badOff = i
			}
			end := min(i+8, len(s))
			badBytes = append(badBytes, s[i:end]...)
		}
		i += size
	}
	ctx := ""
	if badOff >= 0 {
		start := max(badOff-16, 0)
		end := min(badOff+32, len(s))
		ctx = s[start:end]
	}
	a.Logger.Warn("UTF8", "invalid_runes_in_event", "event_type", eventType, "agent_id", a.ID, "string_len", len(s), "first_bad_offset", badOff, "bad_bytes_hex", hex.EncodeToString(badBytes), "context", ctx)
}

// stateLogger receives warnings about malformed agent events.
type stateLogger interface {
	Warn(tag, msg string, pairs ...any)
}

// RuntimeIdentity is the backend run whose events this state last admitted.
func (a *State) RuntimeIdentity() conversation.RuntimeEventIdentity {
	return a.runtimeIdentity
}

// FinishChild settles the child's state and transcript at assignment end.
func (a *State) FinishChild(status string) {
	a.Status = status
	if status == "completed" {
		a.Messages.MarkAllThinkingDone()
	} else {
		a.Messages.MarkAllThinkingInterrupted()
		a.Messages.MarkStreamingToolsCancelled()
	}
	a.Completed, a.terminal = true, true
	a.Running, a.Thinking, a.Streaming, a.Cancelling = false, false, false, false
	a.PendingBlockID = ""
}

// AllowsStatusProgress reports whether an ordinary event may update status
// without making a stopped or finished turn look active again.
func (a *State) AllowsStatusProgress(evt Event) bool {
	if a.Cancelling || a.Completed {
		return false
	}
	return !a.terminal || isManualCompactionEvent(evt)
}

// applyGoalEvent records the goal the session last published. Its transcript
// row arrives separately as a status_row the session stored.
func (a *State) applyGoalEvent(data any) {
	if goal, ok := data.(conversation.Goal); ok {
		a.Goal = &goal
		return
	}
	a.Goal = nil
}

// RecoveryStatus returns the newest recovery incident for the current turn.
func (a *State) RecoveryStatus() recovery.Status {
	status := a.Recovery
	if latest := a.Messages.LatestRecovery(); status.ID == "" || latest.UpdatedAt.After(status.UpdatedAt) {
		status = latest
	}
	if status.Generation > 0 && status.Generation < a.TurnIdentity.Generation {
		return recovery.Status{}
	}
	return status
}

// ActionableRecovery is the incident a run control may target now. Compaction
// owns the controls while it runs, without settling a parked incident.
func (a *State) ActionableRecovery() (recovery.Status, bool) {
	if a == nil || a.Cancelling || a.Completed || a.ActiveCompaction.OperationID != "" {
		return recovery.Status{}, false
	}
	status := a.RecoveryStatus()
	return status, status.CanRetry()
}

// EventString reads a string field from a runtime event payload.
func EventString(data any, key string) string {
	switch values := data.(type) {
	case map[string]string:
		return values[key]
	case map[string]any:
		value, _ := values[key].(string)
		return value
	default:
		return ""
	}
}

// StatusRow is the transcript row of a session status change, identical
// whether it arrives live or is hydrated from the session.
func StatusRow(row sessiondb.StatusRow) conversation.Message {
	if row.Phase == conversation.InputCancelled && row.Input != nil {
		return conversation.Message{InternalID: row.ID, Role: conversation.RoleUser, Origin: row.Input.Origin,
			Content: row.Input.Text, Attachments: row.Input.Attachments, LifecyclePhase: row.Phase, Time: row.CreatedAt}
	}
	return conversation.Message{InternalID: row.ID, Role: conversation.RoleStatus, LifecyclePhase: row.Phase,
		LifecycleOperationID: row.ID, Content: row.Content, Time: row.CreatedAt}
}
