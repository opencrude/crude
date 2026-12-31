package core

import (
	"context"
	"fmt"
	"testing"
	"time"

	"crude/workspace/agentstate"
	"crude/workspace/transcript"

	"crude/agent/collaboration"
	"crude/agent/memory"
	"crude/core/coreprotocol"
	"crude/internal/metrics"
	"crude/types/statuscenter"
	"crude/workspace"
	"crude/workspace/document"
)

func idleEventActor(t *testing.T) *actor {
	t.Helper()
	r := failureRuntime(t)
	c, id := resourceConnection(t, r, t.TempDir(), "idle-events")
	c.mu.Lock()
	a := c.attached[id]
	c.mu.Unlock()
	return a
}

func awaitIdleState(t *testing.T, a *actor, topic string, check func(coreprotocol.WorkspaceState) bool) coreprotocol.WorkspaceState {
	t.Helper()
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	for {
		entry, wake := a.states.slots[topic].hub.Latest()
		var state coreprotocol.WorkspaceState
		if len(entry.Body) > 0 {
			if err := coreprotocol.Decode(entry.Body, &state); err != nil {
				t.Fatal(err)
			}
			if check(state) {
				return state
			}
		}
		select {
		case <-wake:
		case <-timer.C:
			t.Fatalf("%s did not publish authoritative external mutation", topic)
		}
	}
}

func TestIdleActorExternalOwnersPublishWithoutMaintenanceDeadline(t *testing.T) {
	a := idleEventActor(t)
	assertIdle := func() {
		t.Helper()
		if err := a.inspect(t.Context(), func() {
			if a.maintenance.ready != nil || a.maintenance.timer != nil {
				t.Error("settled actor allocated an idle maintenance clock")
			}
		}); err != nil {
			t.Fatal(err)
		}
	}
	assertIdle()
	// No actor request/job completion announces these mutations. The real
	// select must hear the authoritative owner broadcasts, including bursts
	// arriving while earlier state derivation/publication is in progress.
	for round := range 20 {
		summary := fmt.Sprintf("external-%d", round)
		a.ws.Status.Notify(statuscenter.NotificationRecord{Summary: summary})
		awaitIdleState(t, a, coreprotocol.TopicStatus, func(state coreprotocol.WorkspaceState) bool {
			return state.Status != nil && len(state.Status.Notifications) > 0 && state.Status.Notifications[0].Summary == summary
		})
	}
	for round := range 20 {
		path := fmt.Sprintf("external-%d.go", round)
		a.ws.LSPMgr.SetActiveFile(path)
		version := a.ws.LSPMgr.Version()
		awaitIdleState(t, a, coreprotocol.TopicLSP, func(state coreprotocol.WorkspaceState) bool {
			return state.LSP != nil && state.LSP.Version >= version
		})
	}
	a.ws.LSPMgr.Stop()
	version := a.ws.LSPMgr.Version()
	awaitIdleState(t, a, coreprotocol.TopicLSP, func(state coreprotocol.WorkspaceState) bool {
		// This idle fixture has no execution grant. Stop still broadcasts its
		// version, but must not replace the default execution-ceiling guidance.
		return state.LSP != nil && state.LSP.Version >= version && state.LSP.Insights.Language.Label == "Restricted mode"
	})
	assertIdle()
}

func TestIdleActorPendingToolsArmAdvanceAndDisarm(t *testing.T) {
	a := idleEventActor(t)
	since := a.topic.hub.Sequence()
	if err := a.inspect(t.Context(), func() { a.ws.RegisterAgentRoot("tool-owner") }); err != nil {
		t.Fatal(err)
	}
	a.SendAgentEventWithID("tool_call", map[string]any{"tool_id": "tool", "internal_id": "tool", "name": "read_file", "args": "a.go"}, "tool-owner")
	a.SendAgentEventWithID("tool_result", map[string]any{"tool_id": "tool", "internal_id": "tool", "name": "read_file", "result": "complete result"}, "tool-owner")
	// Commands and ingress are separate select cases: use a publication fence
	// rather than assuming an inspection command ran after the agent events.
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	for {
		entry, wake, _ := a.topic.hub.Next(since)
		if entry.Sequence > since {
			since = entry.Sequence
			var update coreprotocol.WorkspaceUpdate
			if err := coreprotocol.Decode(entry.Body, &update); err != nil {
				t.Fatal(err)
			}
			for _, conversation := range update.Conversations {
				for _, message := range conversation.Delta.Upserts {
					if message.InternalID == "tool" && message.ToolPreviewPhase == "done" && message.Content == "complete result" {
						if err := a.inspect(t.Context(), func() {
							if a.maintenance.timer == nil {
								t.Error("queued lifecycle never armed maintenance")
							}
							if a.maintenance.ready != nil || a.ws.AgentMgr.Node("tool-owner").State.Messages.HasPendingToolLifecycles() {
								t.Error("settled tool kept maintenance deadline")
							}
						}); err != nil {
							t.Fatal(err)
						}
						return
					}
				}
			}
			continue
		}
		select {
		case <-wake:
		case <-timer.C:
			t.Fatal("pending lifecycle did not publish terminal tool result")
		}
	}
}

func TestIdleActorFullLaneDocumentReleaseRetriesThenDisarms(t *testing.T) {
	a := idleEventActor(t)
	gate, started := make(chan struct{}), make(chan struct{})
	if !a.resourceLane.Submit(func(context.Context) { close(started); <-gate }) {
		t.Fatal("could not block lane")
	}
	<-started
	for range a.resourceLane.Observation().Capacity {
		if !a.resourceLane.Submit(func(context.Context) {}) {
			t.Fatal("could not fill lane")
		}
	}
	owner := document.Owner{ClientID: "detached", Epoch: 1}
	if err := a.inspect(t.Context(), func() {
		a.documentReleases = append(a.documentReleases, owner)
		a.drainDocumentReleases()
		a.refreshMaintenance()
		if len(a.documentReleases) != 1 || a.maintenance.ready == nil {
			t.Error("refused release lost its pending deadline")
		}
	}); err != nil {
		t.Fatal(err)
	}
	close(gate)
	// The lane has no completion event for plain callbacks. Only this pending
	// release permits bounded retry; once admitted it must not leave idle ticks.
	deadline := time.NewTimer(time.Second)
	defer deadline.Stop()
	for {
		var pending bool
		if err := a.inspect(t.Context(), func() {
			pending = len(a.documentReleases) != 0
			if !pending && a.maintenance.ready != nil {
				t.Error("admitted release kept idle deadline")
			}
		}); err != nil {
			t.Fatal(err)
		}
		if !pending {
			return
		}
		select {
		case <-time.After(20 * time.Millisecond):
		case <-deadline.C:
			t.Fatal("full-lane detached release was never retried")
		}
	}
}

func TestActorMaintenanceCancellationStopsPendingDeadline(t *testing.T) {
	mgr := agentstate.NewManager()
	c := transcript.New()
	state := agentstate.New("agent", c, nil)
	mgr.AddOrchestrator("agent", state)
	a := &actor{ws: &workspace.Workspace{AgentMgr: mgr}}
	defer a.maintenance.stop()
	c.UpdateToolCall("tool", "tool", "read_file", "a.go")
	c.UpdateToolResult("tool", "tool", "result", transcript.ToolResult{})
	a.refreshMaintenance()
	if a.maintenance.ready == nil {
		t.Fatal("new tool phases did not arm maintenance")
	}
	state.BeginCancellation()
	a.refreshMaintenance()
	if a.maintenance.ready != nil {
		t.Fatal("cancelled lifecycle retained an idle deadline")
	}
	select {
	case <-a.maintenance.timer.C:
		t.Fatal("stopped lifecycle timer fired")
	case <-time.After(150 * time.Millisecond):
	}
}

func TestMaintenanceReportsQueueDelaySeparatelyFromWork(t *testing.T) {
	a := &actor{ws: &workspace.Workspace{AgentMgr: agentstate.NewManager()}}
	start := time.Now()
	// A delayed timer carries its deadline, not the time the actor starts.
	// Use a deliberately old deadline, not a sleep or a machine-speed gate.
	a.maintain(start.Add(-time.Hour))
	found := false
	for _, event := range metrics.EventsSince(start) {
		if event.Series == "core.maintenance.wait" && event.Micros >= time.Hour.Microseconds() {
			found = true
		}
		if event.Series == "core.actor" && event.Label == "maintenance" && event.Micros >= (time.Hour/2).Microseconds() {
			t.Fatal("maintenance work was charged the time it waited to start")
		}
	}
	if !found {
		t.Fatal("the delayed deadline was hidden instead of reported as queue delay")
	}
}

func TestSessionRegistryPublishesSummaryOnlyCommit(t *testing.T) {
	a := idleEventActor(t)
	db := a.ws.WorkspaceDB
	if err := db.RegisterSession("saved", a.ws.RootPath, "Project", "model", "provider"); err != nil {
		t.Fatal(err)
	}
	if err := a.inspect(t.Context(), func() { a.queueState(coreprotocol.TopicRegistry) }); err != nil {
		t.Fatal(err)
	}
	awaitIdleState(t, a, coreprotocol.TopicRegistry, func(state coreprotocol.WorkspaceState) bool {
		return state.Registry != nil && len(*state.Registry) == 1 && (*state.Registry)[0].HistoryTitle == ""
	})
	if err := db.Memory.SaveSessionSummary(t.Context(), memory.SessionSummary{SessionID: "saved", Title: "Fix viewport", Summary: "Split the timing owners", Outcome: "completed", TurnCount: 1}); err != nil {
		t.Fatal(err)
	}
	if err := a.inspect(t.Context(), func() {
		notice, _ := workspace.NoticeFromEvent(agentstate.Event{Type: workspace.NoticeMemorySaved, Data: map[string]any{"summary_changed": true}})
		a.notice(notice)
	}); err != nil {
		t.Fatal(err)
	}
	state := awaitIdleState(t, a, coreprotocol.TopicRegistry, func(state coreprotocol.WorkspaceState) bool {
		return state.Registry != nil && len(*state.Registry) == 1 && (*state.Registry)[0].HistoryTitle == "Fix viewport"
	})
	meta := (*state.Registry)[0]
	if meta.HistorySummary != "Split the timing owners" || meta.HistoryOutcome != "completed" {
		t.Fatalf("registry lost committed summary: %+v", meta)
	}
}

func TestSessionRegistryPublishesClosedChildLinks(t *testing.T) {
	a := idleEventActor(t)
	if err := a.ws.WorkspaceDB.RegisterSession("saved", a.ws.RootPath, "Project", "model", "provider"); err != nil {
		t.Fatal(err)
	}
	board := a.ws.Collaboration
	if _, err := board.RegisterAgent(t.Context(), collaboration.AgentRegistration{ID: "root", SessionID: "saved", Name: "Mira"}); err != nil {
		t.Fatal(err)
	}
	awaitIdleState(t, a, coreprotocol.TopicRegistry, func(state coreprotocol.WorkspaceState) bool {
		return state.Registry != nil && len(*state.Registry) == 1 && len((*state.Registry)[0].HistoryChildren) == 0
	})
	for _, child := range []collaboration.AgentRegistration{
		{ID: "api", SessionID: "api-log", ParentID: "root", Name: "Review API"},
		{ID: "links", SessionID: "links-log", ParentID: "api", Name: "Review links", State: collaboration.AgentClosed},
	} {
		if _, err := board.RegisterAgent(t.Context(), child); err != nil {
			t.Fatal(err)
		}
	}
	state := awaitIdleState(t, a, coreprotocol.TopicRegistry, func(state coreprotocol.WorkspaceState) bool {
		return state.Registry != nil && len(*state.Registry) == 1 && len((*state.Registry)[0].HistoryChildren) == 2
	})
	children := (*state.Registry)[0].HistoryChildren
	if children[0].ID != "api" || children[0].ParentID != "" || children[1].ID != "links" ||
		children[1].ParentID != "api" || children[1].Name != "Review links" {
		t.Fatalf("registry lost durable relationships: %+v", children)
	}
}

func TestProgramTitlePublishesWithoutAConversationSummary(t *testing.T) {
	r := newInvocationRuntime(t)
	defer r.Close()
	c, id := resourceConnection(t, r, t.TempDir(), "program-title")
	var root workspace.NewSessionResult
	decodeResource(t, callCore(t, c, "create", id, coreprotocol.NewSession, coreprotocol.InvocationSessionRequest{}), &root)
	if root.SessionID == "" || root.OrchID == "" {
		t.Fatal(root)
	}
	c.mu.Lock()
	a := c.attached[id]
	c.mu.Unlock()
	a.SendAgentEventWithID("agent_session_title", "  First\n title  ", root.OrchID)
	state := awaitIdleState(t, a, coreprotocol.TopicRegistry, func(state coreprotocol.WorkspaceState) bool {
		return state.Registry != nil && len(*state.Registry) == 1 && (*state.Registry)[0].HistoryTitle == "First title"
	})
	row := (*state.Registry)[0]
	if row.HistorySummary != "" || row.ID != root.SessionID || row.NameChosen {
		t.Fatalf("registry: %+v", row)
	}
	db := a.ws.WorkspaceDB
	if changed, err := db.RecordProgramTitle(t.Context(), root.SessionID, "Replacement"); err != nil || changed {
		t.Fatal(changed, err)
	}
	if err := db.Memory.SaveSessionSummary(t.Context(), memory.SessionSummary{SessionID: root.SessionID, Title: "Curated", Summary: "Context", TurnCount: 1}); err != nil {
		t.Fatal(err)
	}
	rows, err := db.ListSessions()
	if err != nil || len(rows) != 1 || rows[0].HistoryTitle != "Curated" || rows[0].LastUsedAt != row.LastUsedAt {
		t.Fatalf("summary: %+v %v", rows, err)
	}
}
