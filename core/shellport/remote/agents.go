package remote

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"crude/workspace/agentstate"
	"crude/workspace/subpane"
	"crude/workspace/terminalruntime"

	"crude/agent/provider"
	"crude/agent/session"
	"crude/core/coreprotocol"
	"crude/internal/retry"
	"crude/types/conversation"
	"crude/types/statuscenter"
	"crude/types/usertext"
	"crude/workspace"
	"crude/workspace/commandrun"
)

// AgentMgr returns the shell's replica of the core agent inventory.
func (w *Workspace) AgentMgr() *agentstate.Manager { return w.view.AgentMgr }

// PaneMgr returns the shell's replica of the core pane inventory.
func (w *Workspace) PaneMgr() *subpane.PaneManager { return w.view.PaneMgr }

// AdvanceAgentState runs on the core owner loop; replicas receive its results.
func (w *Workspace) AdvanceAgentState(time.Time) workspace.AgentReduction {
	return workspace.AgentReduction{}
}

// AgentActivity returns the agent's activity, marked stopping after a requested stop.
func (w *Workspace) AgentActivity(agentID string) statuscenter.AgentActivityView {
	view := w.view.AgentActivity(agentID)
	if target, ok := w.stops.target(agentID); ok {
		view.Active = false
		view.Status = workspace.StoppingStatus(view.Status)
		if target.operation != "" {
			view.CompactionPhase = "compaction_cancelling"
		} else {
			view.CompactionPhase = ""
		}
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

// ReviewOverrideForAgent reads only the confirmed session projection.
func (w *Workspace) ReviewOverrideForAgent(id string) string {
	return w.view.ReviewOverrideForAgent(id)
}

// PrepareAgentReview selects a live session approval policy.
func (w *Workspace) PrepareAgentReview(id, sessionID, mode string) func(context.Context) error {
	return w.prepareAgentChoice(coreprotocol.AgentReview, coreprotocol.AgentReviewRequest{AgentID: id, SessionID: sessionID, Mode: mode})
}

// PrepareChildConnection submits a selection for a specific child generation.
func (w *Workspace) PrepareChildConnection(id, sessionID string, choice conversation.TurnIdentity) func(context.Context) error {
	return w.prepareAgentChoice(coreprotocol.ChildConnection, &coreprotocol.ChildConnectionRequest{AgentID: id, SessionID: sessionID, Choice: choice})
}

func (w *Workspace) prepareAgentChoice(method string, request coreprotocol.Value) func(context.Context) error {
	client, id := w.conn()
	if client == nil {
		return nil
	}
	return func(ctx context.Context) error {
		ctx, cancel := context.WithTimeout(ctx, callTimeout)
		defer cancel()
		var result coreprotocol.BoolResult
		if err := client.Call(ctx, id, method, request, &result); err != nil {
			return err
		}
		if result.Error != nil {
			return result.Error
		}
		if !result.OK {
			return usertext.InputError("The agent is no longer available.")
		}
		return nil
	}
}

// ShellRights reads the host's immutable rights projection.
func (w *Workspace) ShellRights(id string) commandrun.AccessView { return w.view.ShellRights(id) }

// DecideShellAccess submits a single human decision to the exact core.
func (w *Workspace) DecideShellAccess(ctx context.Context, d commandrun.AccessDecision) (terminalruntime.Info, error) {
	var out terminalruntime.Info
	err := w.call(ctx, coreprotocol.ShellAccess, &coreprotocol.ShellAccessRequest{Decision: d}, &out)
	return out, err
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
	if out.Error != nil {
		return out.Error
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
	return out.Text, nil
}

// AgentCommands lists the slash commands of the agent program that an agent
// works with.
func (w *Workspace) AgentCommands(ctx context.Context, agentID string) ([]conversation.AgentCommand, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	var out coreprotocol.AgentCommandsResult
	if err := w.call(ctx, coreprotocol.AgentCommands, coreprotocol.AgentIDRequest{AgentID: agentID}, &out); err != nil {
		return nil, err
	}
	return out.Commands, nil
}

func (w *Workspace) OpenPlanRevision(agentID string, revision int) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	var out coreprotocol.AgentPlanReviewOpenResult
	if err := w.call(ctx, coreprotocol.AgentPlanReviewOpen, coreprotocol.AgentPlanReviewOpenRequest{AgentID: agentID, Revision: revision}, &out); err != nil {
		return "", err
	}
	return out.Path, nil
}

// EditPlanComment adds, edits or removes a comment on a plan review.
func (w *Workspace) EditPlanComment(agentID string, edit conversation.PlanCommentEdit) error {
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	return w.call(ctx, coreprotocol.AgentPlanComment, &coreprotocol.AgentPlanCommentRequest{AgentID: agentID, Edit: edit}, &coreprotocol.Empty{})
}

// SettlePlanReview accepts or rejects a plan revision and returns the settlement.
func (w *Workspace) SettlePlanReview(agentID string, settle conversation.PlanReviewSettle) (conversation.PlanReviewSettlement, error) {
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	var out coreprotocol.AgentPlanSettleResult
	if err := w.call(ctx, coreprotocol.AgentPlanSettle, &coreprotocol.AgentPlanSettleRequest{AgentID: agentID, Settle: settle}, &out); err != nil {
		return conversation.PlanReviewSettlement{}, err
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
	if out.Error != nil {
		return conversation.Goal{}, false, out.Error
	}
	if out.Goal == nil {
		return conversation.Goal{}, false, nil
	}
	return *out.Goal, true, nil
}

// OpenQuestion returns the oldest question of an agent that waits for the person
// while the agent goes on, and how many wait.
func (w *Workspace) OpenQuestion(agentID string) (*agentstate.Prompt, int) {
	return w.view.OpenQuestion(agentID)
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
	if out.Error != nil {
		return out.Error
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
	// A queued request is not an approval. Only the core delta changes
	// the displayed policy or suppresses an ordinary permission prompt.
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
func (w *Workspace) ApplyAgentEvent(agentstate.Event) workspace.AgentReduction {
	return workspace.AgentReduction{}
}

// ApplyAgentStatusEvent has no effect on a replica. The core publishes status.
func (w *Workspace) ApplyAgentStatusEvent(agentstate.Event) {}

// AppendAgentMessages publishes shell-authored evidence (status rows) through
// the core so every shell and the persisted transcript agree.
func (w *Workspace) AppendAgentMessages(id string, messages []conversation.Message, stopped bool) bool {
	if w.view.AgentMgr.Node(id) == nil || len(messages) == 0 {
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
func (w *Workspace) RegisterAgentRoot(id string) *agentstate.Node { return w.view.AgentMgr.Node(id) }

// ForgetAgentInventory is performed by the core when it terminates the subtree.
func (w *Workspace) ForgetAgentInventory(string) {}

func (w *Workspace) SyncAgentStatusInventory() {}

func (w *Workspace) generation(agentID string) uint64 {
	if node := w.view.AgentMgr.Node(agentID); node != nil && node.State != nil {
		return node.State.TurnIdentity.Generation
	}
	return 0
}

func (w *Workspace) CancelAgent(agentID string) {
	request := coreprotocol.AgentRequest{AgentID: agentID, Generation: w.generation(agentID)}
	if node := w.view.AgentMgr.Node(agentID); node != nil && node.State != nil {
		request.OperationID = node.State.ActiveCompaction.OperationID
	}
	target, _ := w.stops.target(agentID)
	w.commands.push(func(ctx context.Context) {
		var out coreprotocol.DecisionResult
		err := w.call(ctx, coreprotocol.CancelAgent, request, &out)
		if err != nil || !out.Accepted {
			if err != nil {
				w.logger.Warn("REMOTE", "cancel_failed", "agent", agentID, "error", err.Error())
			}
			// On refusal as well as transport failure, reinstall the owner view.
			w.stops.release(agentID, target)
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
	node := w.view.AgentMgr.Node(id)
	if node == nil || !node.State.CanStop() {
		return false
	}
	target := stopTarget{turn: node.State.TurnIdentity.Generation, operation: node.State.ActiveCompaction.OperationID}
	if incident, ok := node.State.ActionableRecovery(); ok {
		target.incident, target.recoveryGeneration = incident.ID, incident.Generation
	}
	w.stops.hold(id, target)
	showStopping(node.State)
	return true
}

func showStopping(state *agentstate.State) {
	state.Running, state.Thinking, state.Streaming = false, false, false
	state.Cancelling = true
}

// stopTarget also distinguishes independent operations on the same turn.
type stopTarget struct {
	turn, recoveryGeneration uint64
	operation, incident      string
}

func (t stopTarget) matches(state *agentstate.State) bool {
	if !state.CanStop() || state.TurnIdentity.Generation != t.turn || state.ActiveCompaction.OperationID != t.operation {
		return false
	}
	if t.incident == "" {
		return state.HasCancellableWork()
	}
	r, ok := state.ActionableRecovery()
	return ok && r.ID == t.incident && r.Generation == t.recoveryGeneration
}

// stopFence holds optimistic Stop until the owner acknowledges or replaces the
// exact target. Older publications for the same work cannot make Stop flash.
type stopFence struct {
	mu      sync.Mutex
	pending map[string]stopTarget
}

func (f *stopFence) hold(id string, target stopTarget) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.pending == nil {
		f.pending = make(map[string]stopTarget)
	}
	f.pending[id] = target
}

func (f *stopFence) release(id string, target stopTarget) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if held, ok := f.pending[id]; ok && held == target {
		delete(f.pending, id)
	}
}

func (f *stopFence) target(id string) (stopTarget, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	target, ok := f.pending[id]
	return target, ok
}

// reconcile runs after installing a publication. Only fresh metadata for this
// agent can acknowledge Stop; other deltas leave our optimistic state in place.
func (f *stopFence) reconcile(agents *agentstate.Manager, installed map[string]agentstate.Snapshot) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for id, target := range f.pending {
		node := agents.Node(id)
		if node == nil {
			delete(f.pending, id)
			continue
		}
		if _, ok := installed[id]; !ok {
			continue
		}
		if !target.matches(node.State) {
			delete(f.pending, id)
			continue
		}
		showStopping(node.State)
	}
}

func (w *Workspace) CloseAgent(agentID string) {
	request := coreprotocol.AgentRequest{AgentID: agentID, Generation: w.generation(agentID)}
	w.commands.push(func(ctx context.Context) {
		if err := w.call(ctx, coreprotocol.TerminateAgent, request, &coreprotocol.DecisionResult{}); err != nil {
			w.logger.Warn("REMOTE", "terminate_failed", "agent", agentID, "error", err.Error())
		}
	})
}

// PrepareUnusedAgentClose captures the original attachment. Send through
// the ordered command lane so bulk tab closes do not compete for lifecycle
// admission. Only a workspace publication removes a replica node.
func (w *Workspace) PrepareUnusedAgentClose(agentID string) (func(context.Context) bool, func() bool) {
	client, id := w.conn()
	if client == nil {
		return nil, nil
	}
	request := coreprotocol.AgentRequest{AgentID: agentID, Generation: w.generation(agentID)}
	return func(ctx context.Context) bool {
		done := make(chan bool, 1)
		w.commands.push(func(lane context.Context) {
			call, cancel := context.WithCancel(lane)
			defer cancel()
			stop := context.AfterFunc(ctx, cancel)
			defer stop()
			var result coreprotocol.DecisionResult
			done <- ctx.Err() == nil && client.Call(call, id, coreprotocol.CloseUnusedAgent, request, &result) == nil && result.Accepted
		})
		select {
		case <-ctx.Done():
			return false
		case <-w.stop:
			return false
		case closed := <-done:
			return closed
		}
	}, nil
}

func (w *Workspace) SteerAgent(agentID string, input provider.UserInput) bool {
	if w.view.AgentMgr.Node(agentID) == nil || input.InternalID == "" {
		return false
	}
	request := coreprotocol.InputRequest{AgentID: agentID, Text: input.Text, ReferenceIDs: append([]string(nil), input.ReferenceIDs...),
		AttachmentSpans: slices.Clone(input.AttachmentSpans),
		ActivePaths:     append([]string(nil), input.ActivePaths...), DisplayText: input.DisplayText, ContextParts: append([]string(nil), input.ContextParts...)}
	w.commands.push(func(ctx context.Context) {
		var out coreprotocol.DecisionResult
		if err := w.call(ctx, coreprotocol.SteerInput, &request, &out); err != nil {
			w.logger.Warn("REMOTE", "steer_failed", "agent", agentID, "error", err.Error())
		}
	})
	return true
}

func (w *Workspace) decide(request coreprotocol.DecisionRequest) bool {
	node := w.view.AgentMgr.Node(request.AgentID)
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
			w.reportFailure(w.ctx, "Respond to agent", err)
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
// attachments by answer key, and reports the core's decision. The answer to an
// open question is a message, and a turn that ends just now takes none, so it
// goes again a moment later.
func (w *Workspace) ResolveQuestionReceipt(ctx context.Context, agentID, blockID string, answers, questions map[string]string, references map[string][]string, cancelled bool) (coreprotocol.QuestionControlResult, error) {
	deadline := time.Now().Add(inputBusyWait)
	for {
		var out coreprotocol.DecisionResult
		err := w.call(ctx, coreprotocol.Decide, &coreprotocol.DecisionRequest{AgentID: agentID, BlockID: blockID, Answers: answers, Questions: questions, References: references, Cancelled: cancelled}, &out)
		fault, ok := errors.AsType[*coreprotocol.Fault](err)
		if !ok || fault.Code != coreprotocol.InputBusy || time.Now().After(deadline) || retry.Wait(ctx, 50*time.Millisecond) != nil {
			return coreprotocol.QuestionControlResult{Accepted: out.Accepted, BlockID: blockID}, err
		}
	}
}

// inputBusyWait is how long a message waits for the turn before it to end.
const inputBusyWait = 10 * time.Second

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
			if out.Error == nil {
				return errors.New("the recovery action was not applied")
			}
			return out.Error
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
	node := w.view.AgentMgr.Node(id)
	if node == nil || node.State.RecoveryStatus().ID != incident {
		return
	}
	if target, ok := w.stops.target(id); ok && target.incident == incident {
		w.stops.release(id, target)
		w.requestResync()
	}
}

// PrepareAsyncCommandTermination returns the request that stops the exact command in this attachment.
func (w *Workspace) PrepareAsyncCommandTermination(agentID string, ref commandrun.Ref) (func() error, error) {
	if w.view.AgentMgr.Node(agentID) == nil {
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
		if out.Error != nil {
			return out.Error
		}
		return nil
	}, nil
}

// PrepareOpenCommandView captures the payload on Update; the core binds it
// to this connection's attachment, never the shell's supplied controller.
func (w *Workspace) PrepareOpenCommandView(agentID string, ref commandrun.Ref, _ terminalruntime.Controller, cols, rows int) (func(context.Context) (terminalruntime.Info, error), error) {
	request := coreprotocol.CommandViewOpenRequest{AgentID: agentID, Ref: ref, Cols: cols, Rows: rows}
	return func(ctx context.Context) (terminalruntime.Info, error) {
		var out terminalruntime.Info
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
	if w.view.AgentMgr.Node(agentID) == nil {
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
	parent := w.view.AgentMgr.Node(parentID)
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
	if owner == nil || w.view.AgentMgr.Node(agentID) == nil {
		return nil, session.ErrInputSessionUnavailable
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
		AttachmentSpans: slices.Clone(input.AttachmentSpans),
		ActivePaths:     append([]string(nil), input.ActivePaths...), DraftRevision: intent.DraftRevision,
		DisplayText: input.DisplayText, ContextParts: append([]string(nil), input.ContextParts...)}
	var out coreprotocol.InputResult
	if err := w.call(ctx, coreprotocol.SubmitInput, &request, &out); err != nil {
		return session.InputAdmissionResult{Status: workspace.InputAdmissionRejected, Err: err}
	}
	result := session.InputAdmissionResult{Status: out.Status, Receipt: out.Receipt}
	if out.Error != nil {
		result.Err = out.Error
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
