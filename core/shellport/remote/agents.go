package remote

import (
	"context"
	"errors"
	"sync"
	"time"

	"crude/agent/provider"
	"crude/agent/session"
	"crude/core/coreprotocol"
	"crude/types/conversation"
	"crude/types/statuscenter"
	"crude/workspace"
	"crude/workspace/fileio"
)

func (w *Workspace) AgentMgr() *workspace.AgentManager { return w.view.AgentMgr }
func (w *Workspace) PaneMgr() *workspace.PaneManager   { return w.view.PaneMgr }

// AdvanceAgentState runs on the core owner loop; replicas receive its results.
func (w *Workspace) AdvanceAgentState(time.Time) workspace.AgentReduction {
	return workspace.AgentReduction{}
}

// AgentActivity returns the agent's activity, marked stopping after a requested stop.
func (w *Workspace) AgentActivity(agentID string) statuscenter.AgentActivityView {
	view := w.view.AgentActivity(agentID)
	if w.stops.held(agentID) {
		view.Active = false
		view.Status = workspace.StoppingStatus(view.Status)
	}
	return view
}

// AgentModelIdentity returns the turn model identity of an agent.
func (w *Workspace) AgentModelIdentity(agentID string) conversation.TurnIdentity {
	return w.view.AgentModelIdentity(agentID)
}

func (w *Workspace) AgentTurnActive(agentID string) bool { return w.view.AgentTurnActive(agentID) }

// UsageSummary returns the token usage of an agent or of its subtree.
func (w *Workspace) UsageSummary(agentID string, scope statuscenter.UsageScope) (statuscenter.UsageSummary, bool) {
	return w.view.UsageSummary(agentID, scope)
}

func (w *Workspace) YoloForAgent(agentID string) bool { return w.view.YoloForAgent(agentID) }

func (w *Workspace) PlanModeForAgent(agentID string) bool { return w.view.PlanModeForAgent(agentID) }

func (w *Workspace) SetPlanModeForAgent(agentID string, enabled bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	var out coreprotocol.BoolResult
	if err := w.call(ctx, coreprotocol.AgentPlanMode, coreprotocol.AgentPlanModeRequest{AgentID: agentID, Enabled: enabled}, &out); err != nil {
		return err
	}
	if out.Error != "" {
		return errors.New(out.Error)
	}
	return nil
}

// PlanReviewForAgent returns the plan review of an agent.
func (w *Workspace) PlanReviewForAgent(agentID string) (conversation.PlanReview, bool) {
	return w.view.PlanReviewForAgent(agentID)
}

func (w *Workspace) ReadPlanEvidence(ctx context.Context, agentID string, revision int, digest string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	var out coreprotocol.AgentPlanEvidenceResult
	if err := w.call(ctx, coreprotocol.AgentPlanEvidence, coreprotocol.AgentPlanEvidenceRequest{AgentID: agentID, Revision: revision, Digest: digest}, &out); err != nil {
		return "", err
	}
	if out.Error != "" {
		return "", errors.New(out.Error)
	}
	return out.Text, nil
}

func (w *Workspace) OpenPlanRevision(agentID string, revision int) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	var out coreprotocol.AgentPlanReviewOpenResult
	if err := w.call(ctx, coreprotocol.AgentPlanReviewOpen, coreprotocol.AgentPlanReviewOpenRequest{AgentID: agentID, Revision: revision}, &out); err != nil {
		return "", err
	}
	if out.Error != "" {
		return "", errors.New(out.Error)
	}
	return out.Path, nil
}

// EditPlanComment adds, edits or removes a comment on a plan review.
func (w *Workspace) EditPlanComment(agentID string, edit conversation.PlanCommentEdit) error {
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	var out coreprotocol.BoolResult
	if err := w.call(ctx, coreprotocol.AgentPlanComment, &coreprotocol.AgentPlanCommentRequest{AgentID: agentID, Edit: edit}, &out); err != nil {
		return err
	}
	if out.Error != "" {
		return errors.New(out.Error)
	}
	return nil
}

// SettlePlanReview accepts or rejects a plan revision and returns the settlement.
func (w *Workspace) SettlePlanReview(agentID string, settle conversation.PlanReviewSettle) (conversation.PlanReviewSettlement, error) {
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	var out coreprotocol.AgentPlanSettleResult
	if err := w.call(ctx, coreprotocol.AgentPlanSettle, &coreprotocol.AgentPlanSettleRequest{AgentID: agentID, Settle: settle}, &out); err != nil {
		return conversation.PlanReviewSettlement{}, err
	}
	if out.Error != "" {
		return conversation.PlanReviewSettlement{}, errors.New(out.Error)
	}
	return out.Settlement, nil
}

// GoalForAgent returns the goal of an agent.
func (w *Workspace) GoalForAgent(agentID string) (conversation.Goal, bool) {
	return w.view.GoalForAgent(agentID)
}

// GoalAction starts, completes or clears an agent goal.
func (w *Workspace) GoalAction(agentID, action, objective string) (conversation.Goal, bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*callTimeout)
	defer cancel()
	var out coreprotocol.AgentGoalResult
	if err := w.call(ctx, coreprotocol.AgentGoal, coreprotocol.AgentGoalRequest{AgentID: agentID, Action: action, Objective: objective}, &out); err != nil {
		return conversation.Goal{}, false, err
	}
	if out.Error != "" {
		return conversation.Goal{}, false, errors.New(out.Error)
	}
	if out.Goal == nil {
		return conversation.Goal{}, false, nil
	}
	return *out.Goal, true, nil
}

// LoopsForAgent returns the review loops of an agent.
func (w *Workspace) LoopsForAgent(agentID string) []conversation.Loop {
	return w.view.LoopsForAgent(agentID)
}

func (w *Workspace) LoopAction(agentID, action, id, task string, interval time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*callTimeout)
	defer cancel()
	var out coreprotocol.BoolResult
	if err := w.call(ctx, coreprotocol.AgentLoop, &coreprotocol.AgentLoopRequest{
		AgentID: agentID, Action: action, ID: id, Prompt: task, Interval: int64(interval),
	}, &out); err != nil {
		return err
	}
	if out.Error != "" {
		return errors.New(out.Error)
	}
	if !out.OK {
		return errors.New("loop action was not accepted")
	}
	return nil
}

func (w *Workspace) SetYoloForAgent(agentID string, enabled bool) bool {
	if w.view.AgentMgr.OrchestratorFor(agentID) == nil {
		return false
	}
	w.view.SetYolo(agentID, enabled)
	w.commands.push(func(ctx context.Context) {
		var out coreprotocol.BoolResult
		if err := w.call(ctx, coreprotocol.AgentYolo, coreprotocol.AgentYoloRequest{AgentID: agentID, Enabled: enabled}, &out); err != nil || !out.OK {
			w.requestResync()
		}
	})
	return true
}

// ApplyAgentEvent: the core is the only semantic reducer. A connected shell
// never feeds events into its replica; reductions arrive from the core.
func (w *Workspace) ApplyAgentEvent(workspace.AgentEvent) workspace.AgentReduction {
	return workspace.AgentReduction{}
}

func (w *Workspace) ApplyAgentStatusEvent(workspace.AgentEvent) {}

// AppendAgentMessages publishes shell-authored evidence (status rows) through
// the core so every shell and the persisted transcript agree.
func (w *Workspace) AppendAgentMessages(id string, messages []conversation.Message, stopped bool) bool {
	if w.view.AgentMgr.Get(id) == nil || len(messages) == 0 {
		return false
	}
	payload := coreprotocol.AppendMessagesRequest{AgentID: id, Messages: append([]conversation.Message(nil), messages...), Stopped: stopped}
	w.commands.push(func(ctx context.Context) {
		if err := w.call(ctx, coreprotocol.AgentAppendMessages, &payload, &coreprotocol.BoolResult{}); err != nil {
			w.logger.Warn("REMOTE", "append_messages_failed", "agent", id, "error", err.Error())
		}
	})
	// The canonical rows arrive with the next conversation delta.
	return false
}

// RegisterAgentRoot returns replicated inventory; the core registered it.
func (w *Workspace) RegisterAgentRoot(id string) *workspace.AgentNode { return w.view.AgentMgr.Get(id) }

// ForgetAgentInventory is performed by the core when it terminates the subtree.
func (w *Workspace) ForgetAgentInventory(string) {}

func (w *Workspace) SyncAgentStatusInventory() {}

func (w *Workspace) generation(agentID string) uint64 {
	if node := w.view.AgentMgr.Get(agentID); node != nil && node.State != nil {
		return node.State.TurnIdentity.Generation
	}
	return 0
}

func (w *Workspace) CancelAgent(agentID string) {
	request := coreprotocol.AgentRequest{AgentID: agentID, Generation: w.generation(agentID)}
	if node := w.view.AgentMgr.Get(agentID); node != nil && node.State != nil {
		request.OperationID = node.State.ActiveCompaction.OperationID
	}
	w.commands.push(func(ctx context.Context) {
		var out coreprotocol.DecisionResult
		if err := w.call(ctx, coreprotocol.CancelAgent, request, &out); err != nil {
			w.logger.Warn("REMOTE", "cancel_failed", "agent", agentID, "error", err.Error())
			// The core may not have seen Stop: release the optimistic boundary
			// and reinstall the authoritative state.
			w.stops.release(agentID, request.Generation)
			w.requestResync()
		}
	})
}

// BeginAgentCancellation shows the stopping boundary immediately. Only the core
// may settle transcript rows: AgentState.BeginCancellation also mutates its
// Conversation, which would advance this replica beyond the next core delta.
// The boundary is fenced: publications the core produced before it admitted
// Stop cannot resume the turn's animation (see stopFence).
func (w *Workspace) BeginAgentCancellation(id string) bool {
	node := w.view.AgentMgr.Get(id)
	if node == nil || !node.State.CanStop() {
		return false
	}
	w.stops.hold(id, node.State.TurnIdentity.Generation)
	showStopping(node.State)
	return true
}

func showStopping(state *workspace.AgentState) {
	state.Running, state.Thinking, state.Streaming = false, false, false
	state.Cancelling = true
}

// stopFence holds this shell's optimistic Stop per agent turn until the core's
// published state reflects it (Cancelling), supersedes it (a newer turn) or
// leaves nothing to stop (the turn ended). Without it, every publication that
// was already in flight when the user pressed Stop reinstalls the running turn,
// so Stop flashes and invites repeated presses.
type stopFence struct {
	mu      sync.Mutex
	pending map[string]uint64
}

func (f *stopFence) hold(id string, generation uint64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.pending == nil {
		f.pending = make(map[string]uint64)
	}
	f.pending[id] = generation
}

func (f *stopFence) release(id string, generation uint64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if held, ok := f.pending[id]; ok && held == generation {
		delete(f.pending, id)
	}
}

func (f *stopFence) held(id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.pending[id]
	return ok
}

// reconcile runs on Update after each installed publication.
func (f *stopFence) reconcile(agents *workspace.AgentManager) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for id, generation := range f.pending {
		node := agents.Get(id)
		if node == nil || node.State.TurnIdentity.Generation != generation || node.State.Cancelling || !node.State.CanStop() {
			delete(f.pending, id)
			continue
		}
		showStopping(node.State)
	}
}

func (w *Workspace) CloseAgent(agentID string) {
	request := coreprotocol.AgentRequest{AgentID: agentID, Generation: w.generation(agentID)}
	w.commands.push(func(ctx context.Context) {
		if err := w.call(ctx, coreprotocol.TerminateAgent, request, &coreprotocol.Empty{}); err != nil {
			w.logger.Warn("REMOTE", "terminate_failed", "agent", agentID, "error", err.Error())
		}
	})
}

func (w *Workspace) SteerAgent(agentID string, input provider.UserInput) bool {
	if w.view.AgentMgr.Get(agentID) == nil || input.InternalID == "" {
		return false
	}
	request := coreprotocol.InputRequest{AgentID: agentID, Text: input.Text, ReferenceIDs: append([]string(nil), input.ReferenceIDs...),
		ActivePaths: append([]string(nil), input.ActivePaths...), DisplayText: input.DisplayText, ContextParts: append([]string(nil), input.ContextParts...)}
	w.commands.push(func(ctx context.Context) {
		var out coreprotocol.DecisionResult
		if err := w.call(ctx, coreprotocol.SteerInput, &request, &out); err != nil {
			w.logger.Warn("REMOTE", "steer_failed", "agent", agentID, "error", err.Error())
		}
	})
	return true
}

func (w *Workspace) decide(request coreprotocol.DecisionRequest) bool {
	node := w.view.AgentMgr.Get(request.AgentID)
	if node == nil || node.State == nil || request.BlockID == "" {
		return false
	}
	w.commands.push(func(ctx context.Context) {
		var out coreprotocol.DecisionResult
		err := w.call(ctx, coreprotocol.Decide, &request, &out)
		if err == nil && !out.Accepted {
			err = errors.New("the request no longer accepts this answer")
		}
		if err != nil {
			w.logger.Warn("REMOTE", "decision_failed", "agent", request.AgentID, "error", err.Error())
			w.reportFailure("Respond to agent", err)
			w.requestResync()
		}
	})
	return true
}

// ResolveQuestion always reports false: a connected shell resolves questions
// with ResolveQuestionReceipt, which acknowledges the core's decision.
func (w *Workspace) ResolveQuestion(agentID, blockID string, answers, questions map[string]string, references map[string][]string, cancelled bool) bool {
	// A synchronous UI method cannot acknowledge a remote effect. Connected
	// callers use ResolveQuestionReceipt from a command and retain the prompt.
	return false
}

// ResolveQuestionReceipt sends question answers, with each answer's
// attachments by answer key, and reports the core's decision.
func (w *Workspace) ResolveQuestionReceipt(ctx context.Context, agentID, blockID string, answers, questions map[string]string, references map[string][]string, cancelled bool) (coreprotocol.QuestionControlResult, error) {
	var out coreprotocol.DecisionResult
	err := w.call(ctx, coreprotocol.Decide, &coreprotocol.DecisionRequest{AgentID: agentID, BlockID: blockID, Answers: answers, Questions: questions, References: references, Cancelled: cancelled}, &out)
	return coreprotocol.QuestionControlResult{Accepted: out.Accepted, BlockID: blockID}, err
}

func (w *Workspace) ResolveQuestionControl(ctx context.Context, request coreprotocol.QuestionControlRequest) (coreprotocol.QuestionControlResult, error) {
	var out coreprotocol.QuestionControlResult
	err := w.call(ctx, coreprotocol.QuestionControl, &request, &out)
	return out, err
}

func (w *Workspace) RejectQuestion(agentID, blockID, detail string) bool {
	return w.decide(coreprotocol.DecisionRequest{AgentID: agentID, BlockID: blockID, Reject: detail})
}

func (w *Workspace) ResolveConfirmation(agentID, blockID, choice string) bool {
	return w.view.AcceptsConfirmation(agentID, blockID, choice) && w.decide(coreprotocol.DecisionRequest{AgentID: agentID, BlockID: blockID, Choice: choice})
}

func (w *Workspace) recovery(method, agentID, incidentID string, generation uint64) func() error {
	request := coreprotocol.RecoveryRequest{AgentID: agentID, IncidentID: incidentID, Generation: generation}
	return func() error {
		ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
		defer cancel()
		var out coreprotocol.BoolResult
		if err := w.call(ctx, method, request, &out); err != nil {
			return err
		}
		if !out.OK {
			if out.Error == "" {
				return errors.New("the recovery action was not applied")
			}
			return errors.New(out.Error)
		}
		return nil
	}
}

func (w *Workspace) PrepareAgentRecovery(agentID, incidentID string, generation uint64) func() error {
	return w.recovery(coreprotocol.AgentRecover, agentID, incidentID, generation)
}

func (w *Workspace) PrepareCancelAgentRecovery(agentID, incidentID string, generation uint64) func() error {
	return w.recovery(coreprotocol.AgentRecoverCancel, agentID, incidentID, generation)
}

// RejectAgentRecoveryCancellation withdraws this shell's optimistic Stop for
// the exact incident whose cancellation the core refused. The core never
// enters a stopping boundary for a parked recovery, so nothing is sent.
func (w *Workspace) RejectAgentRecoveryCancellation(id, incident string) {
	node := w.view.AgentMgr.Get(id)
	if node == nil || node.State.RecoveryStatus().ID != incident {
		return
	}
	w.stops.release(id, node.State.TurnIdentity.Generation)
	node.State.Cancelling = false
}

func (w *Workspace) PrepareAsyncCommandTermination(agentID string, ref fileio.AsyncCmdRef) (func() error, error) {
	if w.view.AgentMgr.Get(agentID) == nil {
		return nil, errors.New("command owner is unavailable")
	}
	request := coreprotocol.StopCommandRequest{AgentID: agentID, Ref: ref}
	return func() error {
		ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
		defer cancel()
		var out coreprotocol.BoolResult
		if err := w.call(ctx, coreprotocol.AgentStopCommand, &request, &out); err != nil {
			return err
		}
		if out.Error != "" {
			return errors.New(out.Error)
		}
		return nil
	}, nil
}

// PrepareOpenCommandView captures the payload on Update; the core binds it
// to this connection's attachment, never the shell's supplied controller.
func (w *Workspace) PrepareOpenCommandView(agentID string, ref fileio.AsyncCmdRef, _ workspace.TerminalController, cols, rows int) (func(context.Context) (workspace.TerminalInfo, error), error) {
	request := coreprotocol.CommandViewOpenRequest{AgentID: agentID, Ref: ref, Cols: cols, Rows: rows}
	return func(ctx context.Context) (workspace.TerminalInfo, error) {
		var out workspace.TerminalInfo
		err := w.callCancellable(ctx, coreprotocol.CommandViewOpen, &request, &out)
		if err != nil && out.ID != "" {
			w.terminals.Close(out.ID)
		}
		return out, err
	}, nil
}

// PrepareCompactForAgent hands compaction to the core, which reduces its
// boundary row once for every shell. The shell only awaits the result.
func (w *Workspace) PrepareCompactForAgent(agentID string) (session.PreparedCompaction, conversation.CompactResultMsg) {
	if w.view.AgentMgr.Get(agentID) == nil {
		return session.PreparedCompaction{}, conversation.CompactResultMsg{Error: "This agent has no open session. Context was not compacted."}
	}
	request := coreprotocol.AgentIDRequest{AgentID: agentID}
	return session.PreparedCompaction{AgentID: agentID, Run: func() conversation.CompactResultMsg {
		// Compaction runs model work; it is bounded by the core, not a UI timeout.
		var out conversation.CompactResultMsg
		if err := w.call(context.Background(), coreprotocol.AgentCompact, request, &out); err != nil {
			out.Error = err.Error()
		}
		return out
	}}, conversation.CompactResultMsg{}
}

// HydrateSubAgents: the core hydrated children; report the replicated subtree.
func (w *Workspace) HydrateSubAgents(parentID string) []string {
	parent := w.view.AgentMgr.Get(parentID)
	if parent == nil {
		return nil
	}
	ids := make([]string, 0, len(parent.Children))
	for _, child := range parent.Children {
		ids = append(ids, child.ID)
	}
	return ids
}

// PrepareAgentInputAdmission reserves nothing in the core; the identity of the
// accepted input is the core's receipt, filled in by Commit.
func (w *Workspace) PrepareAgentInputAdmission(agentID string, input provider.UserInput, draftRevision uint64) (*session.InputAdmissionIntent, error) {
	owner := w.view.SessionForAgent(agentID)
	if owner == nil || w.view.AgentMgr.Get(agentID) == nil {
		return nil, errors.New("input owner is unavailable")
	}
	intent := &session.InputAdmissionIntent{SessionID: owner.SessionID, AgentID: agentID, DraftRevision: draftRevision}
	w.admissionsMu.Lock()
	w.admissions[intent] = input
	w.admissionsMu.Unlock()
	return intent, nil
}

// CommitAgentInputAdmission submits once and binds the intent to the exact
// receipt; a lost response is reported, never replayed under a new identity.
func (w *Workspace) CommitAgentInputAdmission(ctx context.Context, intent *session.InputAdmissionIntent) session.InputAdmissionResult {
	w.admissionsMu.Lock()
	input, ok := w.admissions[intent]
	delete(w.admissions, intent)
	w.admissionsMu.Unlock()
	if !ok {
		return session.InputAdmissionResult{Status: workspace.InputAdmissionRejected, ErrorKind: session.InputAdmissionPreLocalRejection, Err: errors.New("input admission intent is unavailable")}
	}
	request := coreprotocol.InputRequest{AgentID: intent.AgentID, Text: input.Text, ReferenceIDs: append([]string(nil), input.ReferenceIDs...),
		ActivePaths: append([]string(nil), input.ActivePaths...), DraftRevision: intent.DraftRevision,
		DisplayText: input.DisplayText, ContextParts: append([]string(nil), input.ContextParts...)}
	var out coreprotocol.InputResult
	if err := w.call(ctx, coreprotocol.SubmitInput, &request, &out); err != nil {
		return session.InputAdmissionResult{Status: workspace.InputAdmissionRejected, Err: err}
	}
	result := session.InputAdmissionResult{Status: out.Status, Receipt: out.Receipt}
	if out.Error != "" {
		result.Err = errors.New(out.Error)
	}
	intent.InputID, intent.OwnerEpoch, intent.TurnGeneration = out.Receipt.InputID, out.Receipt.OwnerEpoch, out.Receipt.TurnGeneration
	return result
}

// ApplyAgentInputAdmission: the accepted message reaches the replica in the
// conversation delta; this only confirms the exact receipt for draft release.
func (w *Workspace) ApplyAgentInputAdmission(intent *session.InputAdmissionIntent, result session.InputAdmissionResult, _ provider.UserInput, _ []string) bool {
	queued := result.Status == workspace.InputAdmissionQueued
	steered := result.Status == workspace.InputAdmissionSteered
	if intent == nil || (result.Status != workspace.InputAdmissionAccepted && result.Status != workspace.InputAdmissionPreservationPending && !queued && !steered) {
		return false
	}
	receipt := result.Receipt
	if steered && (receipt.EventID == "" || receipt.RunID == "" || receipt.OwnerEpoch == 0) {
		return false
	}
	return receipt.InputID == intent.InputID && receipt.AgentID == intent.AgentID && receipt.SessionID == intent.SessionID &&
		receipt.DraftRevision == intent.DraftRevision && (queued || steered || receipt.ContextRevision != 0) && !receipt.AcceptedAt.IsZero()
}

func (w *Workspace) PrepareSkillInput(ctx context.Context, agentID, id, arguments string) (provider.UserInput, error) {
	result, err := w.rpc().PrepareSkillInput(ctx, coreprotocol.SkillInputRequest{AgentID: agentID, ID: id, Arguments: arguments})
	return result.Input, err
}
