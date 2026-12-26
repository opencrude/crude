package workspace

import (
	"testing"
	"time"

	"crude/agent/provider"
	"crude/agent/session"
	"crude/agent/sessiondb"
	"crude/types/conversation"
	"crude/workspace/agentstate"
)

// A receipt, queue event and terminal event travel through different lanes.
// Check every relative order, including replays, with another waiting row.
func TestQueuedInputSettlementOrders(t *testing.T) {
	for _, outcome := range []string{"admit", "cancel"} {
		for _, order := range []string{"rqs", "rsq", "qrs", "qsr", "srq", "sqr"} {
			t.Run(outcome+"/"+order, func(t *testing.T) {
				w := newIngressWorkspace(t)
				state := w.AgentMgr.Node("root").State
				event := func(kind string, data map[string]any) {
					w.ApplyAgentEvent(agentstate.Event{AgentID: "root", Type: kind, Data: data})
				}
				stamp := time.Now()
				intent := &session.InputAdmissionIntent{SessionID: "session", AgentID: "root", InputID: "one"}
				result := session.InputAdmissionResult{Status: InputAdmissionQueued, Receipt: session.InputAdmissionReceipt{
					SessionID: "session", AgentID: "root", InputID: "one", AcceptedAt: stamp}}
				event("context_compaction_started", map[string]any{"request_id": "op", "trigger": "manual"})
				state.Messages.AppendPendingSteering(conversation.Message{Role: conversation.RoleUser, InternalID: "unrelated", Content: "same"})
				for _, step := range order + "qr" {
					switch step {
					case 'r':
						if !w.ApplyAgentInputAdmission(intent, result, provider.PlainInput("same"), nil) {
							t.Fatal("lost original receipt")
						}
					case 'q':
						event("input_queued", map[string]any{"input_id": "one", "text": "same"})
					case 's':
						if outcome == "admit" {
							event("context_compacted", map[string]any{"request_id": "op", "trigger": "manual"})
							event("queued_input_admitted", map[string]any{"input_id": "one", "message": conversation.Message{
								InternalID: "one", Role: conversation.RoleUser, Content: "same", Time: stamp}})
						} else {
							event("context_compaction_cancelled", map[string]any{"request_id": "op", "trigger": "manual",
								"cancelled_inputs": []sessiondb.StatusRow{{ID: "one", Phase: conversation.InputCancelled, CreatedAt: stamp,
									Input: &sessiondb.CancelledInput{Text: "same"}}}})
						}
					}
				}
				row, ok := state.Messages.Message("one")
				peer, _ := state.Messages.Message("unrelated")
				if !ok || row.PendingSteering || row.Content != "same" || (row.LifecyclePhase == conversation.InputCancelled) != (outcome == "cancel") ||
					!peer.PendingSteering || state.Messages.PendingSteeringCount() != 1 || len(state.Messages.Messages()) != 3 {
					t.Fatalf("queued row did not settle once: found=%t waiting=%t phase=%q", ok, row.PendingSteering, row.LifecyclePhase)
				}
			})
		}
	}
}

func TestQueuedInputShowsOnePendingRowAndAdmitsInPlace(t *testing.T) {
	w := newIngressWorkspace(t)
	intent := &session.InputAdmissionIntent{SessionID: "session", AgentID: "root", InputID: "queued-1", DraftRevision: 3}
	result := session.InputAdmissionResult{Status: InputAdmissionQueued, Receipt: session.InputAdmissionReceipt{
		SessionID: "session", AgentID: "root", InputID: "queued-1", DraftRevision: 3, AcceptedAt: time.Now()}}
	if !w.ApplyAgentInputAdmission(intent, result, provider.PlainInput("after compaction"), nil) {
		t.Fatal("queued receipt was not accepted")
	}
	// The session also announces the queued row; it must not duplicate.
	w.ApplyAgentEvent(agentstate.Event{AgentID: "root", Type: "input_queued", Data: map[string]any{"input_id": "queued-1", "text": "after compaction"}})
	rows := 0
	for _, message := range w.AgentMgr.Node("root").State.Messages.Messages() {
		if message.InternalID == "queued-1" {
			rows++
			if !message.PendingSteering || message.Content != "after compaction" {
				t.Fatalf("queued row is not pending: %+v", message)
			}
		}
	}
	if rows != 1 {
		t.Fatalf("queued input rendered %d rows", rows)
	}
	w.ApplyAgentEvent(agentstate.Event{AgentID: "root", Type: "queued_input_admitted", Data: map[string]any{"input_id": "queued-1"}})
	for _, message := range w.AgentMgr.Node("root").State.Messages.Messages() {
		if message.InternalID == "queued-1" && message.PendingSteering {
			t.Fatal("admitted input is still pending")
		}
	}
}

func TestStoppedSteeringReceiptKeepsItsRowAfterReopen(t *testing.T) {
	for _, id := range []string{"root", "child"} {
		t.Run(id, func(t *testing.T) {
			w := newIngressWorkspace(t)
			if id == "child" {
				w.ApplyAgentEvent(agentstate.Event{AgentID: id, Type: "sub_agent_started", Data: map[string]string{"agent_id": id, "parent_id": "root"}})
			}
			state := w.AgentMgr.Node(id).State
			state.Completed = true
			state.Status = "cancelled"
			row := conversation.Message{InternalID: "second", Role: conversation.RoleUser, Content: "hot", Origin: provider.OriginHumanSteering, Time: time.Now(), Collaboration: &provider.CollaborationAttribution{EventID: "event", RunID: "old", RecipientIDs: []string{id}}}
			// The passive admission can finish after the transcript snapshot was read.
			event := agentstate.Event{Type: "collaboration_delivery_admitted", AgentID: id, Data: map[string]any{"event_id": "event", "history_message_id": row.InternalID, "message": row}}
			wrong := event
			wrong.AgentID = "root"
			if id != "root" && w.ApplyAgentEvent(wrong).Accepted {
				t.Fatal("child receipt settled the parent")
			}
			if got := w.ApplyAgentEvent(event); !got.Accepted || !got.EvidenceOnly {
				t.Fatal("completed owner dropped the admission")
			}
			row.PendingSteering = true
			state.Messages.AppendMessageIfAbsent(row)
			if got, ok := state.Messages.Message(row.InternalID); !ok || got.PendingSteering || got.Content != "hot" {
				t.Fatalf("late receipt revived Waiting: %+v", got)
			}
			w.ApplyAgentEvent(event)
			if len(state.Messages.Messages()) != 1 || !state.Completed || state.Status != "cancelled" {
				t.Fatal("a duplicate receipt restarted or duplicated the note")
			}
		})
	}
}
