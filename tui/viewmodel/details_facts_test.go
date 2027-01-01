package viewmodel

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/screens/details"
	"crude/tui/screens/workspacehub"
	"crude/tui/ui"
	"crude/types/conversation"
	"crude/types/statuscenter"
	"crude/workspace"
	"crude/workspace/agentstate"
	"crude/workspace/commandrun"
)

type detailsReadings struct {
	shellport.Workspace
	usage statuscenter.UsageSummary
}

func (w *detailsReadings) UsageSummary(id string, scope statuscenter.UsageScope) (statuscenter.UsageSummary, bool) {
	u := w.usage
	if scope != statuscenter.UsageThisAgent {
		u.Cost.USD += 3
	}
	return u, true
}

func (w *detailsReadings) GoalForAgent(id string) (conversation.Goal, bool) {
	return conversation.Goal{Objective: "Finish it\nLong explanation"}, true
}

func (w *detailsReadings) LoopsForAgent(id string) []conversation.Loop {
	return make([]conversation.Loop, 2)
}

func (w *detailsReadings) AgentActivity(id string) statuscenter.AgentActivityView {
	v := w.Workspace.AgentActivity(id)
	v.Plan = hoverPlanFixture("Finish it", 7)
	return v
}

func TestDetailsChatReadingsAndDestinations(t *testing.T) {
	app := detailsTestApp(t, 180)
	owner := workspace.NewSession("topic", "", nil, nil)
	owner.AgentID = "lead"
	selectDeckSession(t, app, owner, "lead")
	node := app.ws.AgentMgr().Node("lead")
	app.ws.AgentMgr().AddSubAgent("worker", "lead", "Helper", "test-worker", "crafter", agentstate.New("worker", nil, nil))
	app.ensureAgentProjection("worker")
	id := app.ws.AgentModelIdentity("lead")
	value := func(n int64) statuscenter.UsageValue { return statuscenter.UsageValue{Known: true, Value: n} }
	w := &detailsReadings{Workspace: app.ws, usage: statuscenter.UsageSummary{InputTotal: value(100), Output: value(50), CacheRead: value(80), Requests: 3, Cost: statuscenter.CostValue{USD: 2, Known: true}, ContextUsed: value(496000), ContextLimit: value(800000), ModelID: id.ModelID, AccountID: id.AccountID}}
	app.ws = w
	defer func() { app.ws = w.Workspace }()
	now := time.Now()
	app.updateSessionBackgroundJobs("lead", []commandrun.Info{{TaskID: "compile", Handle: "build", Command: "go build ./...", Status: commandrun.AsyncRunning, StartedAt: now.Add(-time.Minute)}}, now)
	paneJourneySize(app, 180, 64)
	detailsShortcut(t, app)
	r := detailsRect(t, app, details.ScreenID)
	got := paneJourneyText(app, r)
	for _, word := range []string{"Context", "62% of 800k", "Compact now", "Finish it", "1 of 7 done", "Loops", "Agents", "Running", "go build ./...", "This chat", "$2.00", "From cache", "80.0%", "With agents", "$5.00", "All usage", "Session ID"} {
		if !strings.Contains(got, word) {
			t.Errorf("missing %q in %s", word, got)
		}
	}
	if strings.Contains(got, "Long explanation") {
		t.Fatal(got)
	}
	w.usage.ContextUsed = value(680000)
	node.State.Running = true
	node.State.TurnIdentity.ExecutionID = "checkout"
	app.tickDetails(app.details.next)
	app.View()
	if got := paneJourneyText(app, r); !strings.Contains(got, "85% of 800k") || strings.Contains(got, "Compact now") {
		t.Fatal(got)
	}
	if !strings.Contains(app.details.mount.screen.Data().Text(), "Folder: Own copy of the project") {
		t.Fatal("missing checkout")
	}
	var tone ui.SemanticColor
	for _, group := range app.details.mount.screen.Data().Groups {
		for _, row := range group.Rows {
			if row.ID == "context" {
				tone = row.MeterRole
			}
		}
	}
	if tone != ui.ColorWarning {
		t.Fatal("wrong meter threshold")
	}
	node.State.Running = false
	pressDetail(t, app, "Plan")
	if !app.overlayHost.IsOpen(ui.OverlayPlanHover) {
		t.Fatal("plan reader did not open")
	}
	detailsKey(t, app, tea.KeyEsc, 0)
	pressDetail(t, app, "go build ./...")
	if !app.workspacePageShown(workspacehub.TabJobs) {
		t.Fatal("Jobs did not open")
	}
	pressDetail(t, app, app.chatLabel(app.ws.AgentMgr().Node("worker")))
	if app.activeAgentTabID() != "worker" || !strings.Contains(app.details.mount.screen.Data().Text(), "Part of: ") {
		t.Fatal(app.details.mount.screen.Data().Text())
	}
	pressDetail(t, app, "Part of")
	if app.activeAgentTabID() != "lead" {
		t.Fatal("wrong parent")
	}
}

func TestDetailsChatStateAndClock(t *testing.T) {
	now := time.Date(2026, time.January, 1, 14, 5, 0, 0, time.Local)
	n := &agentstate.Node{State: agentstate.New("lead", nil, nil)}
	if detailTime(now, now) != "Today 14:05" || detailTime(now.Add(-24*time.Hour), now) != "Yesterday 14:05" || detailTime(now.Add(-48*time.Hour), now) != "Dec 30, 2025 14:05" {
		t.Fatal("wrong time")
	}
	for phase, want := range map[statuscenter.AgentPhase]string{statuscenter.AgentIdle: "New chat", statuscenter.AgentThinking: "Working for 2 min", statuscenter.AgentQuestion: "Waits for your answer", statuscenter.AgentApproval: "Waits for your approval", statuscenter.AgentFailed: "Stopped with an error", statuscenter.AgentCompleted: "Finished at 14:05"} {
		got, problem := detailState(n, statuscenter.AgentStatusSnapshot{Phase: phase, StartedAt: now.Add(-2 * time.Minute), UpdatedAt: now}, now)
		if got != want || problem != (phase == statuscenter.AgentFailed) {
			t.Errorf("%s: %q, error %v", phase, got, problem)
		}
	}
}
