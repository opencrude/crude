package workspace

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"crude/workspace/agentstate"
	"crude/workspace/subpane"
	"crude/workspace/workstatus"

	"crude/agent/provider"
	"crude/agent/session"
	"crude/types/conversation"
	"crude/types/reasoning"
	"crude/types/statuscenter"
)

func newIngressWorkspace(t *testing.T) *Workspace {
	t.Helper()
	w := &Workspace{AgentMgr: agentstate.NewManager(), PaneMgr: subpane.NewPaneManager(), Status: workstatus.New(nil, nil),
		SessionsByAgent: map[string]*Session{"root": {SessionID: "session", AgentID: "root"}}}
	t.Cleanup(w.Status.Close)
	w.RegisterAgentRoot("root")
	return w
}

func ingressEnvelope(agentID, ownerID, kind string, sequence uint64, data any) agentstate.Event {
	return agentstate.Event{AgentID: agentID, Type: kind, Data: data, Identity: conversation.RuntimeEventIdentity{
		EventID: fmt.Sprintf("%s-%d", agentID, sequence), OwnerID: ownerID, AgentID: agentID,
		RunID: "run-" + agentID, RuntimeEpoch: 1, Generation: 1, Sequence: sequence,
	}}
}

func TestAgentIngressAdvancesRootAndChildWithoutShell(t *testing.T) {
	w := newIngressWorkspace(t)
	root := w.AgentMgr.Node("root")
	for _, event := range []agentstate.Event{
		ingressEnvelope("root", "session", "turn_started", 1, conversation.TurnIdentity{Generation: 1, ModelID: "model"}),
		ingressEnvelope("root", "session", "tool_call", 2, map[string]any{"tool_id": "launch", "internal_id": "launch-row", "name": "agent_start", "args": `{"category":"crafter"}`}),
		{AgentID: "child", Type: "sub_agent_started", Data: map[string]string{"agent_id": "child", "parent_id": "root", "agent_name": "Child", "category": "crafter", "prompt": "bounded assignment", "parent_tool_id": "launch"}},
		ingressEnvelope("child", "child", "thinking", 1, reasoning.Delta{Text: "reasoned once", Kind: reasoning.Raw}),
		ingressEnvelope("child", "child", "stream_token", 2, "child response"),
		ingressEnvelope("root", "session", "stream_token", 3, "root response"),
	} {
		if result := w.ApplyAgentEvent(event); !result.Accepted {
			t.Fatalf("event rejected: %+v", event)
		}
	}
	if root.State.LastTokenTime.IsZero() || w.AgentMgr.Node("child").State.LastTokenTime.IsZero() {
		t.Fatal("semantic output still requires a shell tick")
	}
	snapshot := w.SnapshotAgents()
	if len(snapshot.Agents) != 2 || snapshot.Agents[1].SessionID != "session" || snapshot.Agents[1].ParentID != "root" {
		t.Fatalf("headless inventory = %+v", snapshot)
	}
	childMessages := snapshot.Agents[1].Messages
	if len(childMessages) != 3 || childMessages[0].Content != "bounded assignment" || childMessages[1].Content != "reasoned once" || childMessages[2].Content != "child response" {
		t.Fatalf("headless child evidence = %+v", childMessages)
	}
	if got := snapshot.Agents[0].Messages; len(got) != 2 || got[0].SubPaneID != "child" || got[1].Content != "root response" {
		t.Fatalf("headless root evidence = %+v", got)
	}
	w.ApplyAgentEvent(agentstate.Event{AgentID: "child", Type: "sub_agent_completed", Data: map[string]string{"agent_id": "child", "status": "completed"}})
	child := w.AgentMgr.Node("child")
	if !child.State.Completed || child.State.IsActive() {
		t.Fatal("headless completion did not settle child")
	}
	status, ok := w.Status.Agent("child")
	if !ok || status.Phase != statuscenter.AgentCompleted || status.Ref.SessionID != "session" {
		t.Fatalf("completion lost retained shared status: %+v", status)
	}
}

func TestAgentIngressRejectsInvalidOwnersBeforeMutation(t *testing.T) {
	for _, invalid := range []string{"first-owner", "wrong-agent", "incomplete", "unknown-root", "unknown-parent", "child-payload"} {
		t.Run(invalid, func(t *testing.T) {
			w := newIngressWorkspace(t)
			event := ingressEnvelope("root", "session", "stream_token", 1, "must not appear")
			switch invalid {
			case "first-owner":
				event.Identity.OwnerID = "foreign"
			case "wrong-agent":
				event.Identity.AgentID = "other"
			case "incomplete":
				event.Identity.Generation = 0
			case "unknown-root":
				event.AgentID, event.Identity.AgentID = "missing", "missing"
			case "unknown-parent":
				event = agentstate.Event{Type: "sub_agent_started", AgentID: "child", Data: map[string]string{"agent_id": "child", "parent_id": "missing"}}
			case "child-payload":
				event = agentstate.Event{Type: "sub_agent_started", AgentID: "child", Data: map[string]string{"agent_id": "different", "parent_id": "root"}}
			}
			before := w.SnapshotAgents()
			if result := w.ApplyAgentEvent(event); result.Accepted {
				t.Fatal("invalid owner admitted")
			}
			if after := w.SnapshotAgents(); !reflect.DeepEqual(after, before) {
				t.Fatal("rejection changed inventory or evidence")
			}
		})
	}
}

func TestAgentIngressDuplicateAndLateTerminalEvidence(t *testing.T) {
	w := newIngressWorkspace(t)
	w.ApplyAgentEvent(ingressEnvelope("root", "session", "turn_started", 1, conversation.TurnIdentity{Generation: 1, ModelID: "model"}))
	w.ApplyAgentEvent(ingressEnvelope("root", "session", "stream_token", 2, "before"))
	w.ApplyAgentEvent(ingressEnvelope("root", "session", "done", 3, map[string]any{"reason": "cancelled"}))
	late := ingressEnvelope("root", "session", "stream_token", 4, " after")
	if !w.ApplyAgentEvent(late).Accepted {
		t.Fatal("same-owner terminal evidence was lost")
	}
	before := w.SnapshotAgents()
	if w.ApplyAgentEvent(late).Accepted || !reflect.DeepEqual(before, w.SnapshotAgents()) {
		t.Fatal("duplicate evidence changed accepted state")
	}
	state := w.AgentMgr.Node("root").State
	status, _ := w.Status.Agent("root")
	if state.IsActive() || status.Phase != statuscenter.AgentCancelled {
		t.Fatal("late evidence reactivated terminal runtime")
	}
	var body string
	for _, message := range state.Messages.Messages() {
		if message.Role == conversation.RoleAssistant {
			body += message.Content
		}
	}
	if strings.Count(body, "after") != 1 {
		t.Fatalf("retained response = %q", body)
	}
}

func TestAgentIngressRetainsExactPromptForObservers(t *testing.T) {
	w := newIngressWorkspace(t)
	first := w.ApplyAgentEvent(agentstate.Event{AgentID: "root", Type: "blocking", Data: map[string]string{"block_id": "block", "tool": "execute_command", "question": "Run exact command?"}})
	if !first.Accepted || first.Effects.Prompt == nil {
		t.Fatal("prompt was not reduced")
	}
	first.Effects.Prompt.Question = "observer changed effect"
	snapshot := w.SnapshotAgents()
	if snapshot.Agents[0].Prompt == nil || snapshot.Agents[0].Prompt.Question != "Run exact command?" {
		t.Fatal("observer changed pending decision")
	}
	snapshot.Agents[0].Prompt.Question = "observer changed snapshot"
	if w.ApplyAgentEvent(agentstate.Event{AgentID: "root", Type: "blocking_complete", Data: map[string]string{"block_id": "other"}}).Accepted {
		t.Fatal("stale completion resolved replacement block")
	}
	if w.SnapshotAgents().Agents[0].Prompt.Question != "Run exact command?" {
		t.Fatal("snapshot or stale completion changed prompt")
	}
	w.ApplyAgentEvent(agentstate.Event{AgentID: "root", Type: "blocking_complete", Data: map[string]string{"block_id": "block"}})
	if w.SnapshotAgents().Agents[0].Prompt != nil {
		t.Fatal("resolved block remains available to reconnecting observer")
	}
}

func TestAgentIngressInputReceiptPublishesOnce(t *testing.T) {
	w := newIngressWorkspace(t)
	intent := &session.InputAdmissionIntent{SessionID: "session", AgentID: "root", InputID: "input", DraftRevision: 7, OwnerEpoch: 1, TurnGeneration: 1}
	result := session.InputAdmissionResult{Status: InputAdmissionAccepted, Receipt: session.InputAdmissionReceipt{
		SessionID: "session", AgentID: "root", InputID: "input", DraftRevision: 7, OwnerEpoch: 1, TurnGeneration: 1, ContextRevision: 1, AcceptedAt: time.Now(),
	}}
	input := provider.UserInput{Text: "<tool_setup_task>accepted full order</tool_setup_task>",
		DisplayText: "Set up the requested tool.", Origin: provider.OriginHuman}
	if !w.ApplyAgentInputAdmission(intent, result, input, []string{"image"}) {
		t.Fatal("receipt rejected")
	}
	revision := w.agentRevision
	if !w.ApplyAgentInputAdmission(intent, result, input, []string{"image"}) || revision != w.agentRevision {
		t.Fatal("duplicate receipt was not idempotent")
	}
	count := 0
	for _, message := range w.SnapshotAgents().Agents[0].Messages {
		if message.Role == conversation.RoleUser {
			count++
			if message.Content != "Set up the requested tool." || message.Origin != provider.OriginHuman {
				t.Fatalf("the accepted task lost its readable summary or origin: %+v", message)
			}
		}
	}
	if count != 1 {
		t.Fatalf("input appeared %d times", count)
	}
}

func TestAgentIngressCompletedChildRetainsLateUsageAndClassification(t *testing.T) {
	w := newIngressWorkspace(t)
	w.ApplyAgentEvent(agentstate.Event{AgentID: "child", Type: "sub_agent_started", Data: map[string]string{"agent_id": "child", "parent_id": "root"}})
	w.ApplyAgentEvent(ingressEnvelope("child", "child", "thinking", 1, reasoning.Delta{Text: "accepted reasoning", Kind: reasoning.Provisional}))
	usage := map[string]any{"request_id": "request", "reported_at": int64(1), "prompt": 90, "completion": 10}
	w.ApplyAgentEvent(ingressEnvelope("child", "child", "usage", 2, usage))
	w.ApplyAgentEvent(agentstate.Event{AgentID: "child", Type: "sub_agent_completed", Data: map[string]string{"agent_id": "child", "status": "cancelled"}})
	usage["reported_at"], usage["completion"] = int64(2), 20
	if !w.ApplyAgentEvent(ingressEnvelope("child", "child", "usage", 3, usage)).Accepted {
		t.Fatal("completed child rejected late authoritative usage revision")
	}
	w.ApplyAgentEvent(ingressEnvelope("child", "child", "reasoning_classified", 4, reasoning.InferredSummary))
	child := w.AgentMgr.Node("child").State
	summary, _ := w.UsageSummary("root", statuscenter.UsageSession)
	status, _ := w.Status.Agent("child")
	if summary.Output.Value != 20 || w.PaneMgr.Get("child").TokenCount != 110 || status.Phase != statuscenter.AgentCancelled || child.IsActive() {
		t.Fatalf("late revision lost accounting or revived lifecycle: usage=%+v status=%+v", summary, status)
	}
	if got := child.Messages.Messages()[0].ThinkingDisplay.Kind; got != reasoning.InferredSummary {
		t.Fatalf("terminal classification correction lost: %s", got)
	}
}

func TestManualCompactionAfterTerminalTurnKeepsIndependentLifecycle(t *testing.T) {
	for _, reason := range []string{"completed", "cancelled"} {
		t.Run(reason, func(t *testing.T) {
			w := newIngressWorkspace(t)
			w.ApplyAgentEvent(ingressEnvelope("root", "session", "turn_started", 1, conversation.TurnIdentity{Generation: 1, ModelID: "model"}))
			w.ApplyAgentEvent(ingressEnvelope("root", "session", "done", 2, map[string]any{"reason": reason}))
			state := w.AgentMgr.Node("root").State
			data := map[string]any{"request_id": "manual-after-turn", "trigger": "manual", "stage_count": 4, "stage_label": "Capturing intent"}
			w.ApplyAgentEvent(agentstate.Event{AgentID: "root", Type: "context_compaction_started", Data: data})
			w.ApplyAgentEvent(agentstate.Event{AgentID: "root", Type: "context_compaction_stage", Data: data})
			status, _ := w.Status.Agent("root")
			if state.ActiveCompaction.Phase != "compaction_extracting" || !state.IsActive() || status.Phase != statuscenter.AgentCompacting {
				t.Fatalf("real terminal fence hid new compaction: active=%+v status=%+v", state.ActiveCompaction, status)
			}
			// The independent operation must not reopen animation for old accepted
			// model output; that turn is still terminal until a new generation.
			w.ApplyAgentEvent(ingressEnvelope("root", "session", "thinking", 3, reasoning.Delta{Text: "late old thought", Kind: reasoning.Raw}))
			if _, active := state.Messages.ActiveThinking(); active {
				t.Fatal("manual operation reactivated the terminal model turn")
			}
			w.ApplyAgentEvent(agentstate.Event{AgentID: "root", Type: "context_compacted", Data: data})
			status, _ = w.Status.Agent("root")
			if state.ActiveCompaction.Phase != "" || state.IsActive() || status.Phase != statuscenter.AgentCompactionResult {
				t.Fatalf("manual operation did not settle: active=%+v status=%+v", state.ActiveCompaction, status)
			}
			for _, kind := range []string{"context_compaction_started", "context_compaction_stage"} {
				if w.ApplyAgentEvent(agentstate.Event{AgentID: "root", Type: kind, Data: data}).Accepted || state.IsActive() {
					t.Fatal("late lifecycle reopened settled compaction")
				}
			}
		})
	}
}

func TestTurnOwnedCompactionResultDoesNotReleaseStop(t *testing.T) {
	for _, trigger := range []string{"requested", "threshold", "background"} {
		t.Run(trigger, func(t *testing.T) {
			w := newIngressWorkspace(t)
			w.ApplyAgentEvent(ingressEnvelope("root", "session", "turn_started", 1, conversation.TurnIdentity{Generation: 1, ModelID: "model"}))
			data := map[string]any{"request_id": "turn-checkpoint", "trigger": trigger}
			w.ApplyAgentEvent(ingressEnvelope("root", "session", "context_compaction_started", 2, data))
			if !w.BeginAgentCancellation("root") {
				t.Fatal("Stop could not target the turn during compaction")
			}
			w.ApplyAgentEvent(ingressEnvelope("root", "session", "context_compaction_cancelled", 3, data))
			w.ApplyAgentEvent(ingressEnvelope("root", "session", "phase", 4, map[string]any{"name": "waiting_provider"}))
			a := w.AgentActivity("root")
			if a.Active || a.Status.Phase != statuscenter.AgentCancelling || a.CompactionPhase != "" {
				t.Fatalf("the checkpoint result released Stop before the turn settled: %+v", a)
			}
			w.ApplyAgentEvent(ingressEnvelope("root", "session", "done", 5, map[string]any{"reason": "cancelled"}))
			if a := w.AgentActivity("root"); a.Active || a.Status.Phase != statuscenter.AgentCancelled {
				t.Fatalf("the terminal turn did not release Stop: %+v", a)
			}
		})
	}
}

// A parent's model change for a running child shows as pending in the child's
// activity until its next request boundary installs it; a finished child shows
// nothing pending.
func TestChildPendingModelChangeShowsUntilItsBoundary(t *testing.T) {
	w := newIngressWorkspace(t)
	w.ApplyAgentEvent(agentstate.Event{AgentID: "child", Type: "sub_agent_started", Data: map[string]string{"agent_id": "child", "parent_id": "root", "model": "model-a"}})
	w.ApplyAgentEvent(agentstate.Event{AgentID: "child", Type: "turn_started", Data: conversation.TurnIdentity{Generation: 1, ModelID: "model-a", ThinkingEffort: "high"}})
	w.ApplyAgentEvent(ingressEnvelope("child", "child", "thinking", 1, reasoning.Delta{Text: "working", Kind: reasoning.Provisional}))
	if !w.AgentMgr.Node("child").IsActive() {
		t.Fatal("child is not working")
	}
	w.ApplyAgentEvent(agentstate.Event{AgentID: "child", Type: "connection_pending", Data: conversation.TurnIdentity{ModelID: "model-b"}})
	if got := w.AgentActivity("child").PendingModel; got != "model-b" {
		t.Fatalf("pending model = %q, want model-b", got)
	}
	if got := w.AgentModelIdentity("child").ThinkingEffort; got != "high" {
		t.Fatalf("still running at high effort, got %q", got)
	}
	w.ApplyAgentEvent(agentstate.Event{AgentID: "child", Type: "connection_changed", Data: conversation.TurnIdentity{Generation: 1, ModelID: "model-b", ThinkingEffort: "low"}})
	if got := w.AgentModelIdentity("child").ThinkingEffort; got != "low" {
		t.Fatalf("new connection should use low effort, got %q", got)
	}
	if got := w.AgentActivity("child").PendingModel; got != "" || w.AgentModelIdentity("child").ModelID != "model-b" {
		t.Fatalf("after the boundary pending=%q model=%q", got, w.AgentModelIdentity("child").ModelID)
	}
	w.ApplyAgentEvent(agentstate.Event{AgentID: "child", Type: "connection_pending", Data: conversation.TurnIdentity{ModelID: "model-c"}})
	w.ApplyAgentEvent(agentstate.Event{AgentID: "child", Type: "sub_agent_completed", Data: map[string]string{"agent_id": "child", "status": "completed"}})
	if got := w.AgentActivity("child").PendingModel; got != "" {
		t.Fatalf("a finished child still shows a pending model %q", got)
	}
}

func TestAgentConnectionChangeClearsOldRetryCountdown(t *testing.T) {
	w := newIngressWorkspace(t)
	a := conversation.TurnIdentity{Generation: 1, ModelID: "model-a", AccountID: "account-a"}
	b := conversation.TurnIdentity{Generation: 1, ModelID: "model-b", AccountID: "account-b"}
	apply := func(seq uint64, kind string, data any) {
		t.Helper()
		if !w.ApplyAgentEvent(ingressEnvelope("root", "session", kind, seq, data)).Accepted {
			t.Fatalf("%s was not admitted", kind)
		}
	}
	apply(1, "turn_started", a)
	apply(2, "phase", map[string]any{"name": "waiting_provider", "request_id": "old-request"})
	apply(3, "retry", map[string]any{"request_id": "old-request", "attempt": 1, "backoff": 120.0, "limit": 6})
	node := w.AgentMgr.Node("root")
	if rows := node.State.Messages.Messages(); len(rows) != 1 || rows[0].LifecyclePhase != "retrying" {
		t.Fatalf("the trace did not enter the retry countdown: %+v", rows)
	}
	apply(4, "connection_changed", b)
	status := requireAgentStatusPhase(t, w, "root", statuscenter.AgentPreparing, "Preparing context", false)
	if status.ModelID != b.ModelID || status.AccountID != b.AccountID || status.RequestID != "" || !status.RetryAt.IsZero() {
		t.Fatalf("old request remains visible after the switch: %+v", status)
	}
	if rows := node.State.Messages.Messages(); len(rows) != 0 {
		t.Fatalf("stale countdown remains in the transcript: %+v", rows)
	}
	if operations := w.Status.Operations(); len(operations) != 1 || operations[0].ID != "old-request" || operations[0].State != statuscenter.OperationCancelled {
		t.Fatalf("old request was not settled: %+v", operations)
	}
}
