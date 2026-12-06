package viewmodel

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/types/activity"
	"crude/types/conversation"
	"crude/types/reasoning"
	"crude/types/statuscenter"
	"crude/workspace"
	"crude/workspace/agentstate"
)

func TestManualCompactionShowsOperationStatusInsteadOfIdlePlan(t *testing.T) {
	app := newFullTestApp(t)
	wsOf(app).Logger = stubLogger{}
	id := addBackendTestOrchestrator(t, app)
	app.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
	data := map[string]any{
		"request_id": "compact-status-1", "trigger": "manual", "role": "root",
		"model_id": "errand/model", "stage": 2, "completed_stages": 1,
		"stage_count": 4, "stage_label": "Distilling work", "before_tokens": 510100,
	}
	plan := &activity.Plan{ID: "plan", Status: "active", Total: 4, Completed: 3,
		Current: []activity.Step{{Number: 4, Text: "Run build, tests, and whole-repo lint"}}}
	owner := wsOf(app)
	port := app.ws
	app.ws = compactionPlanFixture{Workspace: app.ws, plan: plan}
	t.Cleanup(func() { app.ws = port })
	paint := func() string {
		app.View()
		return shellBufferRow(app, app.chat.rect.Y+app.chat.rect.H-1)
	}
	send := func(kind string, data any) {
		_, command := app.Update(AgentMsg{AgentID: id, Type: kind, Data: data})
		runAppCommand(t, app, command)
	}
	send("context_compaction_started", data)
	send("context_compaction_stage", data)
	if got := paint(); !strings.Contains(got, "Compacting context") || strings.Contains(got, "Idle") || strings.Contains(got, "3/4 done") {
		t.Fatalf("active compaction strip=%q", got)
	}
	status, _ := app.ws.Status().Agent(id)
	if status.Phase != statuscenter.AgentCompacting || status.RequestID != "compact-status-1" {
		t.Fatalf("active status=%+v", status)
	}
	data["stage"], data["completed_stages"] = 4, 4
	data["after_tokens"] = 20500
	send("context_compacted", data)
	for range 3 {
		if got := paint(); !strings.Contains(got, "Context compacted") || !strings.Contains(got, "Ready to continue") || strings.Contains(got, "Idle") || strings.Contains(got, "3/4 done") {
			t.Fatalf("settled compaction strip=%q", got)
		}
	}
	status, _ = app.ws.Status().Agent(id)
	if status.Phase != statuscenter.AgentCompactionResult || status.NeedsAction {
		t.Fatalf("settled status=%+v", status)
	}
	// A resumed boundary is still the authoritative latest operation even when
	// the transient status center has no event snapshot yet.
	owner.Status.RemoveAgent(id)
	app.Update(workspace.StatusCenterHydratedMsg{})
	if got := paint(); !strings.Contains(got, "Context compacted") || strings.Contains(got, "3/4 done") {
		t.Fatalf("rehydrated boundary strip=%q", got)
	}
	send("turn_started", conversation.TurnIdentity{Generation: 1, ModelID: "model"})
	send("stream_token", "Ready")
	if got := paint(); strings.Contains(got, "Context compacted") || !strings.Contains(got, "3/4 done · Working on 4") {
		t.Fatalf("new turn did not restore the compact current task: %q", got)
	}
}

// Keep a deterministic competing plan in the port's activity projection while
// lifecycle events, frame scheduling and Host painting take their real paths.
type compactionPlanFixture struct {
	shellport.Workspace
	plan *activity.Plan
}

func (w compactionPlanFixture) AgentActivity(id string) statuscenter.AgentActivityView {
	view := w.Workspace.AgentActivity(id)
	view.Plan = w.plan
	return view
}

func TestResumedManualCompactionBoundaryShowsReadyStatus(t *testing.T) {
	app := newFullTestApp(t)
	wsOf(app).Logger = stubLogger{}
	id := addBackendTestOrchestrator(t, app)
	planView := &activity.Plan{ID: "resumed-plan", Status: "active", Total: 4, Completed: 3,
		Current: []activity.Step{{Number: 4, Text: "Run build, tests, and lint"}}}
	app.ws.AgentMgr().Node(id).State.Messages.AppendMessage(conversation.Message{
		InternalID: "resumed-compaction", Role: conversation.RoleStatus,
		LifecyclePhase: "compaction_completed", LifecycleOperationID: "resumed-compaction",
		LifecycleTrigger: "manual", LifecycleCompleted: 4, LifecycleStageCount: 4,
		LifecycleBeforeTokens: 510100, LifecycleAfterTokens: 20500, Time: time.Now(),
	})
	app.syncAgentMessages(id, true)
	wsOf(app).Status.SetAgent(statuscenter.AgentStatusSnapshot{Ref: statuscenter.ResourceRef{ID: id}, Phase: statuscenter.AgentIdle, Detail: "Idle", RequestID: "old-request"})
	if status, found := app.ws.Status().Agent(id); found && status.Phase == statuscenter.AgentCompactionResult {
		t.Fatal("fixture should restore from the durable boundary, not an event snapshot")
	}
	app.configureShell()
	view := app.ws.AgentActivity(id)
	view.Plan = planView
	app.chat.screen.SetActivity(view, app.SpinFrame)
	app.renderShellToSurface()
	got := shellBufferRow(app, app.chat.rect.Y+app.chat.rect.H-1)
	if !strings.Contains(got, "Context compacted") || !strings.Contains(got, "Ready to continue") || strings.Contains(got, "3/4 done") {
		t.Fatalf("resumed boundary strip=%q", got)
	}
	app.appendAgentMessage(id, conversation.ChatMessage{Role: conversation.RoleUser, Content: "continue", Time: time.Now()})
	app.paintShellFrame()
	if got := shellBufferRow(app, app.chat.rect.Y+app.chat.rect.H-1); strings.Contains(got, "Context compacted") {
		t.Fatalf("new input still showed old compaction: %q", got)
	}
}

// Live events and a retained boundary must produce the same tool title and
// the same spacing, regardless of what started the compaction.
func TestCompactionBoundaryPaintsIdenticallyLiveAndHydrated(t *testing.T) {
	for _, tc := range []struct{ trigger, label string }{
		{"manual", "Manual"}, {"requested", "Manual"}, {"automatic", "Auto"},
	} {
		t.Run(tc.trigger, func(t *testing.T) {
			live := compactionBoundaryLines(t, func(app *App, id string) {
				data := map[string]any{
					"request_id": "compact-operation", "trigger": tc.trigger, "role": "root",
					"provider_id": "provider", "model_id": "errand/model",
					"stage": 2, "completed_stages": 1, "stage_count": 4, "stage_label": "Distilling work",
					"before_tokens": 420000,
				}
				_ = app.handleAgentDomainEvent(agentstate.Event{Type: "context_compaction_started", AgentID: id, Data: data})
				_ = app.handleAgentDomainEvent(agentstate.Event{Type: "context_compaction_stage", AgentID: id, Data: data})
			})
			hydrated := compactionBoundaryLines(t, func(app *App, id string) {
				app.ws.AgentMgr().Node(id).State.Messages.AppendMessage(conversation.Message{
					InternalID: "compact-operation", Role: conversation.RoleStatus, LifecyclePhase: "compaction_extracting",
					LifecycleOperationID: "compact-operation", LifecycleTrigger: tc.trigger,
					LifecycleStageName: "Distilling work", LifecycleStageIndex: 2, LifecycleCompleted: 1, LifecycleStageCount: 4,
					LifecycleBeforeTokens: 420000, Time: time.Now(),
				})
			})
			want := "\n│ ● Compacting context (" + tc.label + ") 420K · Distilling work"
			if len(live) != 1 || live[0] != want || len(hydrated) != 1 || hydrated[0] != want {
				t.Fatalf("want one ordinary tool row %q; live=%q hydrated=%q", want, live, hydrated)
			}
		})
	}
}

func compactionBoundaryLines(t *testing.T, seed func(*App, string)) []string {
	t.Helper()
	app := newFullTestApp(t)
	wsOf(app).Logger = stubLogger{}
	id := addBackendTestOrchestrator(t, app)
	seed(app, id)
	app.syncAgentMessages(id, true)
	renderer := app.activeMessageList()
	renderer.SetSize(100, 20)
	renderer.SetChatAreaBounds(0, 20)
	rows := renderer.ExportMessageRowsSnapshot(100).Rows
	lines := make([]string, 0, len(rows))
	for _, row := range rows {
		lines = append(lines, strings.Join(row.Lines, "\n"))
	}
	return lines
}

func TestSubmitProjectsLifecycleIntoChatNotBottomStatus(t *testing.T) {
	app := newFullTestApp(t)
	wsOf(app).Logger = stubLogger{}
	agentID := addBackendTestOrchestrator(t, app)

	runAppCommand(t, app, app.submitInput(agentID, "inspect lifecycle", nil))
	messages := app.ws.AgentMgr().Node(agentID).State.Messages.Messages()
	if len(messages) != 2 || messages[1].Role != conversation.RoleStatus || messages[1].LifecyclePhase != "preparing" {
		t.Fatalf("submitted conversation = %#v", messages)
	}
	if bottom := testStatusText(app); strings.Contains(bottom, "Getting next turn ready") || strings.Contains(bottom, "uploading context") {
		t.Fatalf("per-agent lifecycle leaked into bottom status: %q", bottom)
	}
	if working, _ := app.backgroundAgentCounts(); working != 0 {
		t.Fatalf("selected agent was duplicated as background work: %d", working)
	}
}

func TestPostCompactionThinkingCoalescesAndPaintsAfterBoundary(t *testing.T) {
	app := newFullTestApp(t)
	wsOf(app).Logger = stubLogger{}
	agentID := addBackendTestOrchestrator(t, app)
	base := map[string]any{
		"request_id": "compact-1", "trigger": "manual", "role": "root",
		"provider_id": "provider", "model_id": "errand/model",
		"stage": 4, "completed_stages": 4, "stage_count": 4,
		"before_tokens": 155955, "after_tokens": 10476,
	}
	_ = app.handleAgentDomainEvent(agentstate.Event{Type: "context_compaction_started", AgentID: agentID, Data: base})
	_ = app.handleAgentDomainEvent(agentstate.Event{Type: "context_compacted", AgentID: agentID, Data: base})
	app.appendAgentMessage(agentID, conversation.ChatMessage{Role: conversation.RoleUser, Content: "continue after compact"})
	_ = app.handleAgentDomainEvent(agentstate.Event{Type: "thinking", AgentID: agentID, Data: reasoning.Delta{Text: "first "}})
	_ = app.handleAgentDomainEvent(agentstate.Event{Type: "thinking", AgentID: agentID, Data: reasoning.Delta{Text: "second"}})

	messages := app.ws.AgentMgr().Node(agentID).State.Messages.Messages()
	statusAt, userAt, thinkingAt, thinkingCount := -1, -1, -1, 0
	for index, message := range messages {
		switch {
		case message.LifecycleOperationID == "compact-1":
			statusAt = index
		case message.Content == "continue after compact":
			userAt = index
		case message.Role == conversation.RoleThinking:
			thinkingAt = index
			thinkingCount++
			if message.Content != "first second" {
				t.Fatalf("thinking content=%q", message.Content)
			}
		}
	}
	if thinkingCount != 1 || statusAt < 0 || userAt <= statusAt || thinkingAt <= userAt {
		t.Fatalf("post-compaction order status=%d user=%d thinking=%d count=%d messages=%+v", statusAt, userAt, thinkingAt, thinkingCount, messages)
	}
	app.syncAgentMessages(agentID, true)
	renderer := app.activeMessageList()
	renderer.SetSize(100, 20)
	renderer.SetChatAreaBounds(0, 20)
	rows := renderer.ExportMessageRowsSnapshot(100).Rows
	statusRow, thinkingRow := -1, -1
	for index, row := range rows {
		if strings.Contains(strings.Join(row.Lines, "\n"), "Compacted context") {
			statusRow = index
		}
		if strings.Contains(strings.Join(row.Lines, "\n"), "first second") {
			thinkingRow = index
		}
	}
	if statusRow < 0 || thinkingRow <= statusRow {
		t.Fatalf("paint projection order status=%d thinking=%d", statusRow, thinkingRow)
	}
	if rows[statusRow].ContextBoundary || len(rows[statusRow].Lines) < 2 || strings.TrimSpace(rows[statusRow].Lines[0]) != "" || len(rows[thinkingRow].Lines) < 2 || strings.TrimSpace(rows[thinkingRow].Lines[0]) != "" {
		t.Fatalf("mandatory inter-object spacing missing: boundary=%+v thinking=%+v", rows[statusRow], rows[thinkingRow])
	}
}
