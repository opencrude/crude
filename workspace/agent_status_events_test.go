package workspace

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"crude/workspace/agentstate"
	"crude/workspace/workstatus"

	"crude/workspace/transcript"

	"crude/agent/session"
	"crude/agent/sessiondb"
	"crude/types/conversation"
	"crude/types/recovery"
	"crude/types/statuscenter"
)

func newAgentStatusEventWorkspace(t *testing.T) (*Workspace, *agentstate.Node) {
	t.Helper()
	w := &Workspace{AgentMgr: agentstate.NewManager(), Status: workstatus.New(nil, nil), SessionsByAgent: map[string]*Session{}}
	t.Cleanup(w.Status.Close)
	node := w.AgentMgr.AddOrchestrator("root", agentstate.New("root", transcript.New(), nil))
	w.SessionsByAgent[node.ID] = &Session{SessionID: "session", AgentID: node.ID, backend: &session.Session{}}
	return w, node
}

func requireAgentStatusPhase(t *testing.T, w *Workspace, id string, phase statuscenter.AgentPhase, detail string, action bool) statuscenter.AgentStatusSnapshot {
	t.Helper()
	got, ok := w.Status.Agent(id)
	if !ok || got.Phase != phase || got.Detail != detail || got.NeedsAction != action {
		t.Fatalf("status=%+v, want %s %q action=%v", got, phase, detail, action)
	}
	return got
}

func TestApplyAgentStatusEventLifecycleAndRequestDetails(t *testing.T) {
	w, node := newAgentStatusEventWorkspace(t)
	identity := conversation.TurnIdentity{Generation: 9, ModelID: "runtime-model", AccountID: "account", ProviderID: "provider"}
	node.Model, node.State.TurnIdentity, node.State.Running = "configured-model", identity, true
	apply := func(kind string, data any) {
		w.ApplyAgentStatusEvent(agentstate.Event{AgentID: node.ID, Type: kind, Data: data})
	}
	apply("turn_started", identity)
	got := requireAgentStatusPhase(t, w, node.ID, statuscenter.AgentPreparing, "Preparing context", false)
	if got.Ref.SessionID != "session" || got.Label != "Main Agent" || got.TurnGeneration != 9 || got.ModelID != "runtime-model" || got.AccountID != "account" || got.ProviderID != "provider" || got.StartedAt.IsZero() {
		t.Fatalf("lost owner/request identity: %+v", got)
	}
	apply("phase", map[string]any{"name": "preparing", "request_id": "request-1", "provider": "Gateway", "uploaded_bytes": int64(32), "total_bytes": int64(128), "progress": 25})
	got = requireAgentStatusPhase(t, w, node.ID, statuscenter.AgentUploading, "Uploading context", false)
	if got.UploadedBytes != 32 || got.TotalBytes != 128 || !got.ProgressKnown || got.Progress != 25 {
		t.Fatalf("upload telemetry lost: %+v", got)
	}
	apply("phase", map[string]any{"name": "waiting_provider", "request_id": "request-1", "provider": "Gateway"})
	requireAgentStatusPhase(t, w, node.ID, statuscenter.AgentWaiting, "Waiting for Gateway", false)
	ops := w.Status.Operations()
	if len(ops) != 1 || ops[0].ID != "request-1" || ops[0].Owner.SessionID != "session" || ops[0].Progress != 32 || ops[0].Total != 128 || ops[0].Unit != "bytes" || ops[0].State != statuscenter.OperationWaiting || !ops[0].Cancellable {
		t.Fatalf("request operation lost exact telemetry: %+v", ops)
	}
	apply("thinking", nil)
	requireAgentStatusPhase(t, w, node.ID, statuscenter.AgentThinking, "Reasoning", false)
	apply("stream_token", "response")
	requireAgentStatusPhase(t, w, node.ID, statuscenter.AgentResponding, "Receiving response", false)
	for _, kind := range []string{"tool_call_streaming", "tool_call", "tool_update", "tool_result"} {
		apply(kind, map[string]any{"name": "execute_command", "args": `{"command":"printf exact"}`})
		requireAgentStatusPhase(t, w, node.ID, statuscenter.AgentTool, "Running execute_command", false)
	}
	apply("phase", map[string]any{"name": "preparing", "request_id": "request-2"})
	got = requireAgentStatusPhase(t, w, node.ID, statuscenter.AgentPreparing, "Preparing context", false)
	if got.ProgressKnown || got.UploadedBytes != 0 || got.TotalBytes != 0 {
		t.Fatalf("new request retained previous upload: %+v", got)
	}
	apply("done", map[string]any{"reason": "cancelled"})
	requireAgentStatusPhase(t, w, node.ID, statuscenter.AgentCancelled, "Cancelled", false)
	for _, op := range w.Status.Operations() {
		if op.State != statuscenter.OperationCancelled || op.EndedAt.IsZero() {
			t.Fatalf("cancelled turn did not settle its requests as cancelled: %+v", op)
		}
	}
}

func TestBackgroundSummaryStatusSettlesAndRejectsStaleProgress(t *testing.T) {
	w, node := newAgentStatusEventWorkspace(t)
	node.State.Running = true
	w.ApplyAgentStatusEvent(agentstate.Event{AgentID: node.ID, Type: "thinking"})
	apply := func(id, phase string) {
		w.ApplyAgentStatusEvent(agentstate.Event{AgentID: node.ID, Type: "context_precompaction", Data: map[string]any{"phase": phase, "request_id": id, "stage_label": "Summarizing prior work"}})
	}
	apply("old", "started")
	apply("old", "discarded")
	if state, _ := w.Status.Agent(node.ID); state.Checkpoint != "" || state.Phase != statuscenter.AgentThinking {
		t.Fatalf("discarded background work remained active: %+v", state)
	}
	apply("new", "started")
	apply("old", "progress")
	apply("old", "ready")
	if state, _ := w.Status.Agent(node.ID); state.Checkpoint != "preparing" {
		t.Fatalf("stale completion changed replacement job: %+v", state)
	}
	apply("new", "cancelled")
	apply("new", "progress")
	apply("new", "started")
	if state, _ := w.Status.Agent(node.ID); state.Checkpoint != "" || state.CheckpointDetail != "" {
		t.Fatalf("late progress resurrected cancelled work: %+v", state)
	}
	apply("ready", "started")
	apply("ready", "ready")
	apply("ready", "progress")
	if state, _ := w.Status.Agent(node.ID); state.Checkpoint != "ready" || state.Phase != statuscenter.AgentThinking {
		t.Fatalf("late progress replaced readiness or changed agent work: %+v", state)
	}
	w.ApplyAgentStatusEvent(agentstate.Event{AgentID: node.ID, Type: "context_compacted", Data: map[string]any{"request_id": "ready"}})
	apply("ready", "ready")
	if state, _ := w.Status.Agent(node.ID); state.Checkpoint != "" || state.CheckpointDetail != "" {
		t.Fatalf("adopted summary remained in details: %+v", state)
	}
	apply("failed", "started")
	apply("failed", "failed")
	if state, _ := w.Status.Agent(node.ID); state.Checkpoint != "" || state.CheckpointDetail != "" {
		t.Fatalf("failed background work remained active: %+v", state)
	}
}

func TestCompletedChildDoesNotRetainBackgroundSummaryDetails(t *testing.T) {
	w := newIngressWorkspace(t)
	w.ApplyAgentEvent(agentstate.Event{AgentID: "child", Type: "sub_agent_started", Data: map[string]string{"agent_id": "child", "parent_id": "root"}})
	w.ApplyAgentEvent(agentstate.Event{AgentID: "child", Type: "context_precompaction", Data: map[string]any{"phase": "started", "request_id": "summary"}})
	if state, _ := w.Status.Agent("child"); state.Checkpoint != "preparing" {
		t.Fatal("setup: child summary never started")
	}
	w.ApplyAgentEvent(agentstate.Event{AgentID: "child", Type: "sub_agent_completed", Data: map[string]string{"agent_id": "child", "status": "completed"}})
	w.ApplyAgentEvent(agentstate.Event{AgentID: "child", Type: "context_precompaction", Data: map[string]any{"phase": "progress", "request_id": "summary"}})
	if state, _ := w.Status.Agent("child"); state.Checkpoint != "" || state.CheckpointDetail != "" || state.Phase != statuscenter.AgentCompleted {
		t.Fatalf("terminal child retained or reopened background work: %+v", state)
	}
}

func TestApplyAgentStatusEventPermissionsUseFamilyPolicy(t *testing.T) {
	w, root := newAgentStatusEventWorkspace(t)
	child := w.AgentMgr.AddSubAgent("child", root.ID, "Edward", "model", "crafter", agentstate.New("child", transcript.New(), nil))
	apply := func(kind string, data any) {
		w.ApplyAgentStatusEvent(agentstate.Event{AgentID: child.ID, Type: kind, Data: data})
	}
	apply("blocking", map[string]string{"operation": "execute"})
	got := requireAgentStatusPhase(t, w, child.ID, statuscenter.AgentApproval, "Needs approval", true)
	if got.Hidden || got.Ref.ParentID != root.ID || got.Ref.SessionID != "session" || got.Label != "Edward" {
		t.Fatalf("core inventory lost its owner or acquired shell visibility: %+v", got)
	}
	for _, kind := range []string{"blocking_auto", "permission_resolved", "blocking_complete"} {
		apply(kind, nil)
		requireAgentStatusPhase(t, w, child.ID, statuscenter.AgentTool, "Working", false)
	}
	if !w.SetYoloForAgent(root.ID, true) {
		t.Fatal("could not update owning policy")
	}
	// A different selected root must not supply this family's permission policy.
	w.AgentMgr.AddOrchestrator("foreground", agentstate.New("foreground", nil, nil))
	apply("confirmation", map[string]any{"operation": "execute"})
	requireAgentStatusPhase(t, w, child.ID, statuscenter.AgentTool, "Working", false)
	for _, operation := range []string{conversation.PlanInvestigationHostOperation, conversation.ModelSwitchOperation} {
		child.State.PendingBlockID = "consent"
		w.agentPrompts = map[string]agentstate.Prompt{child.ID: {BlockID: "consent", Operation: operation}}
		apply("blocking", map[string]string{"operation": operation})
		requireAgentStatusPhase(t, w, child.ID, statuscenter.AgentApproval, "Needs approval", true)
		w.SyncAgentStatusInventory()
		requireAgentStatusPhase(t, w, child.ID, statuscenter.AgentApproval, "Needs approval", true)
		child.State.PendingBlockID = ""
	}
	apply("blocking", map[string]any{"operation": "questions"})
	requireAgentStatusPhase(t, w, child.ID, statuscenter.AgentQuestion, "Needs answer", true)
	apply("blocking_complete", nil)
	requireAgentStatusPhase(t, w, child.ID, statuscenter.AgentTool, "Working", false)
}

func TestApplyAgentStatusEventRecoveryAcknowledgementAndError(t *testing.T) {
	w, node := newAgentStatusEventWorkspace(t)
	node.State.Running = true
	node.State.TurnIdentity.Generation = 3
	status := recovery.Status{ID: "incident", AgentID: node.ID, Generation: 3, State: recovery.NeedsAttention, Summary: "Check account", Detail: "Exact diagnostic", Action: "Repair account"}
	applyRecovery := func() {
		node.State.Recovery = status
		w.ApplyAgentStatusEvent(agentstate.Event{AgentID: node.ID, Type: "recovery", Data: status})
	}
	applyRecovery()
	requireAgentStatusPhase(t, w, node.ID, statuscenter.AgentNeedsAttention, "Check account", true)
	if issues := w.Status.Issues(); len(issues) != 1 || issues[0].Detail != "Repair account" ||
		!strings.HasSuffix(issues[0].Summary, ": Check account") {
		t.Fatalf("missing actionable issue: %+v", issues)
	}
	if notices := w.Status.Notifications(false); len(notices) != 1 ||
		notices[0].Detail != "Repair account" || !strings.HasSuffix(notices[0].Summary, ": Check account") ||
		len(notices[0].Actions) != 1 || notices[0].Actions[0].ID != "status.switch" {
		t.Fatalf("recovery notice did not match the issue: %+v", notices)
	}
	status.State, status.Summary, status.RetryAt = recovery.Recovering, "Recovering", time.Now().Add(time.Minute)
	applyRecovery()
	requireAgentStatusPhase(t, w, node.ID, statuscenter.AgentRecovering, "Recovering", false)
	status.RetryAt = time.Time{}
	applyRecovery()
	requireAgentStatusPhase(t, w, node.ID, statuscenter.AgentPreparing, "Resuming run", false)
	w.ApplyAgentStatusEvent(agentstate.Event{AgentID: node.ID, Type: "phase", Data: map[string]any{"name": "waiting_provider"}})
	requireAgentStatusPhase(t, w, node.ID, statuscenter.AgentWaiting, "Waiting for provider", false)
	w.ApplyAgentStatusEvent(agentstate.Event{AgentID: node.ID, Type: "thinking"})
	before := requireAgentStatusPhase(t, w, node.ID, statuscenter.AgentThinking, "Reasoning", false)
	stale := status
	stale.State = recovery.NeedsAttention
	w.ApplyAgentStatusEvent(agentstate.Event{AgentID: node.ID, Type: "recovery", Data: stale})
	if after, _ := w.Status.Agent(node.ID); after != before {
		t.Fatal("unaccepted recovery rewound current phase")
	}
	w.ApplyAgentStatusEvent(agentstate.Event{AgentID: node.ID, Type: "error", Data: "Exact provider failure"})
	requireAgentStatusPhase(t, w, node.ID, statuscenter.AgentFailed, "Exact provider failure", false)
	for _, op := range w.Status.Operations() {
		if op.State != statuscenter.OperationFailed {
			t.Fatalf("error left request running: %+v", op)
		}
	}
	notices := w.Status.Notifications(false)
	if len(notices) != 2 {
		t.Fatalf("recovery/failure history=%+v", notices)
	}
	for _, notice := range notices {
		if notice.Owner.ID != node.ID || notice.Read || notice.Dismissed {
			t.Fatalf("history acknowledged or misattributed: %+v", notice)
		}
	}
}

func TestApplyAgentStatusEventSafetyAndMissingOwners(t *testing.T) {
	w, node := newAgentStatusEventWorkspace(t)
	w.ApplyAgentStatusEvent(agentstate.Event{AgentID: "missing", Type: "error", Data: "missing"})
	if len(w.Status.Agents()) != 0 || len(w.Status.Notifications(false)) != 0 {
		t.Fatal("unknown owner created status")
	}
	w.ApplyAgentStatusEvent(agentstate.Event{AgentID: node.ID, Type: "done"})
	before, _ := w.Status.Agent(node.ID)
	const reason = "Blocked exact command: rm /protected"
	w.ApplyAgentStatusEvent(agentstate.Event{AgentID: node.ID, Type: "safety_alert", Data: map[string]any{"risk": "blocked", "reason": reason}})
	if after, _ := w.Status.Agent(node.ID); after != before {
		t.Fatal("safety history replaced terminal status")
	}
	notices := w.Status.Notifications(false)
	if len(notices) != 1 || notices[0].Detail != reason || notices[0].Severity != statuscenter.SeverityCritical || len(w.Status.Issues()) != 0 {
		t.Fatalf("safety lost exact evidence or became pending decision: %+v", notices)
	}
	if got := AgentToolDetail(map[string]any{"name": `{"private_id":"agent-8f21"}`}); got != "Running tool" {
		t.Fatalf("structured tool name leaked: %q", got)
	}
}

// A turn's preflight (history, guidance, configuration) runs before
// turn_started. When it needs attention right after a completed turn, the
// status must reach the agent and the status center; it used to be dropped as
// late output of the finished turn, leaving the shell on "Preparing" forever.
func TestPreflightRecoveryAfterACompletedTurnNeedsAttention(t *testing.T) {
	w, node := newAgentStatusEventWorkspace(t)
	w.ApplyAgentEvent(agentstate.Event{AgentID: node.ID, Type: "turn_started", Data: conversation.TurnIdentity{Generation: 1, ModelID: "model"}})
	w.ApplyAgentEvent(agentstate.Event{AgentID: node.ID, Type: "stream_token", Data: "pong"})
	w.ApplyAgentEvent(agentstate.Event{AgentID: node.ID, Type: "done", Data: map[string]any{"content": "pong", "reason": "completed"}})
	if node.State.IsActive() {
		t.Fatal("the first turn did not finish")
	}
	status := recovery.Status{ID: "incident", AgentID: node.ID, Generation: 2, State: recovery.NeedsAttention,
		Summary: "Recovery state could not be saved", Detail: "open mutation.lock: no such file or directory"}
	if reduction := w.ApplyAgentEvent(agentstate.Event{AgentID: node.ID, Type: "recovery", Data: status}); !reduction.Accepted {
		t.Fatal("the next turn's preflight recovery was dropped")
	}
	if node.State.Recovery.ID != "incident" || !node.State.IsActive() {
		t.Fatalf("agent state did not take the recovery: %+v active=%v", node.State.Recovery, node.State.IsActive())
	}
	requireAgentStatusPhase(t, w, node.ID, statuscenter.AgentNeedsAttention, "Recovery state could not be saved", true)
	// The finished turn's own late status stays rejected.
	stale := status
	stale.ID, stale.Generation = "stale", 1
	if reduction := w.ApplyAgentEvent(agentstate.Event{AgentID: node.ID, Type: "recovery", Data: stale}); reduction.Accepted && node.State.Recovery.ID == "stale" {
		t.Fatal("a finished turn's recovery replaced the current one")
	}
}

// Session facts (a recorded status row, the goal) arrive while the agent is
// idle; they apply then, once, exactly as hydration paints the stored row.
func TestSessionFactsApplyWhileTheAgentIsIdle(t *testing.T) {
	w, node := newAgentStatusEventWorkspace(t)
	w.ApplyAgentEvent(agentstate.Event{AgentID: node.ID, Type: "turn_started", Data: conversation.TurnIdentity{Generation: 1, ModelID: "model"}})
	w.ApplyAgentEvent(agentstate.Event{AgentID: node.ID, Type: "done", Data: map[string]any{"content": "", "reason": "completed"}})
	row := sessiondb.StatusRow{ID: "plan_mode_on:1", Phase: "plan_mode_on", Content: "Plan mode on.", CreatedAt: time.Unix(10, 0)}
	for range 2 {
		if !w.ApplyAgentEvent(agentstate.Event{AgentID: node.ID, Type: "status_row", Data: row}).Accepted {
			t.Fatal("an idle agent dropped a status row")
		}
	}
	goal := conversation.Goal{ID: "g", Objective: "Ship it", Status: conversation.GoalPaused}
	w.ApplyAgentEvent(agentstate.Event{AgentID: node.ID, Type: "goal", Data: goal})
	if node.State.Goal == nil || node.State.Goal.Status != conversation.GoalPaused {
		t.Fatalf("idle agent dropped the goal: %+v", node.State.Goal)
	}
	var rows []conversation.Message
	for _, message := range node.State.Messages.Messages() {
		if message.LifecyclePhase == "plan_mode_on" {
			rows = append(rows, message)
		}
	}
	if len(rows) != 1 || !reflect.DeepEqual(rows[0], agentstate.StatusRow(row)) {
		t.Fatalf("live row %+v differs from the hydrated row or repeated", rows)
	}
}

// A run that failed leaves a notice. The next run of the agent that ends well
// corrects it: the notice is resolved and asks for nothing. Notices of another
// agent and about other subjects stay.
func TestAGoodRunResolvesTheFailuresOfItsAgent(t *testing.T) {
	w, node := newAgentStatusEventWorkspace(t)
	node.State.Running = true
	w.Status.Notify(statuscenter.NotificationRecord{Owner: statuscenter.ResourceRef{Kind: statuscenter.ResourceAgent, ID: "other"}, Severity: statuscenter.SeverityError, Source: "agent", Summary: "Other failed"})
	w.Status.Notify(statuscenter.NotificationRecord{Owner: statuscenter.ResourceRef{Kind: statuscenter.ResourceAgent, ID: node.ID}, Severity: statuscenter.SeverityWarning, Source: "safety", Summary: "Risky command"})
	w.ApplyAgentStatusEvent(agentstate.Event{AgentID: node.ID, Type: "error", Data: "Provider failure"})
	if n := w.Status.UnreadCount(); n != 3 {
		t.Fatalf("%d notices are unread after the failure, want 3", n)
	}
	w.ApplyAgentStatusEvent(agentstate.Event{AgentID: node.ID, Type: "done", Data: map[string]any{"reason": "completed"}})
	for _, notice := range w.Status.Notifications(false) {
		corrected := notice.Source == "agent" && notice.Owner.ID == node.ID
		if corrected == notice.ResolvedAt.IsZero() || corrected != notice.Read {
			t.Errorf("%q of %s: resolved %v, read %v", notice.Summary, notice.Owner.ID, !notice.ResolvedAt.IsZero(), notice.Read)
		}
	}
}
