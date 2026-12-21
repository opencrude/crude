package viewmodel

import (
	"strings"
	"testing"

	"crude/tui/screens/termdock"
	"crude/tui/screens/workspacehub"
	"crude/tui/ui"
	"crude/workspace"
	"crude/workspace/agentstate"
	"crude/workspace/projectstore"
)

// Mount a session owner for a synthetic agent in the UI journeys.
func bindDetailFixture(app *App, id string) {
	ws := wsOf(app)
	if ws.SessionsByAgent == nil {
		ws.SessionsByAgent = make(map[string]*workspace.Session)
	}
	if ws.SessionsByAgent[id] == nil {
		ws.SessionsByAgent[id] = &workspace.Session{SessionID: "session-" + id, AgentID: id}
	}
}

func TestAgentDetailsReuseWorkspacePlacement(t *testing.T) {
	app := newFullTestApp(t)
	paneJourneySize(app, 160, 40)
	for _, id := range []string{"first", "second"} {
		app.AddOrchestrator(id)
		bindDetailFixture(app, id)
	}
	runAppCommand(t, app, app.showAgentDetails("first"))
	tab := app.panelTab(termdock.PanelWorkspace)
	if tab == nil || !app.Win.IsFloating(tab.Group) || app.hub.screen.Active() != workspacehub.TabAgents || app.hub.agents.detail == nil || app.hub.agents.detail.item.ID != "agent:first" {
		t.Fatal("wrong agent or Workspace placement")
	}
	runAppCommand(t, app, app.openLocalHistory())
	runAppCommand(t, app, app.showAgentDetails("second"))
	if app.hub.screen.Active() != workspacehub.TabAgents || app.panelTab(termdock.PanelWorkspace).ID != tab.ID || app.hub.agents.detail.item.ID != "agent:second" {
		t.Fatal("reopening details did not reuse Workspace for the second agent")
	}
}

// A closed page and its replacement can request the same conversation with
// the same sequence number. Deliver the two responses in reverse order.
func TestAgentDetailsRejectReportFromClosedPage(t *testing.T) {
	app := newFullTestApp(t)
	paneJourneySize(app, 130, 36)
	app.AddOrchestrator("root")
	bindDetailFixture(app, "root")
	reports := map[string]projectstore.AgentReport{"session-root": {SessionID: "session-root", Requests: 1}}
	app.ws = &hubFixtureWorkspace{Workspace: app.ws, agents: reports}
	app.toggleWorkspacePanel(termdock.PanelWorkspace)
	clickHubTab(t, app, "Agents")
	item := ui.ListItem{ID: "agent:root", Label: "Root"}
	first := app.openWorkspaceAgentDetails(item)()
	app.closeWorkspaceAgentDetails()
	reports["session-root"] = projectstore.AgentReport{SessionID: "session-root", Requests: 2}
	runAppCommand(t, app, app.showAgentDetails("root"))
	app.Update(first)
	if got := app.hub.agents.details.Data().Report.Requests; got != 2 {
		t.Fatalf("late report replaced current usage: %d requests", got)
	}
}

func TestOpenAgentDetailsFollowBackgroundSummaryLifecycle(t *testing.T) {
	app := newFullTestApp(t)
	app.width, app.height = 160, 40
	app.AddOrchestrator("root")
	apply := func(phase string) {
		wsOf(app).ApplyAgentEvent(agentstate.Event{AgentID: "root", Type: "context_precompaction", Data: map[string]any{"phase": phase, "request_id": "summary"}})
	}
	apply("started")
	bindDetailFixture(app, "root")
	runAppCommand(t, app, app.showAgentDetails("root"))
	page := app.hub.agents
	detail := func() string {
		if page.detail == nil || page.detail.item.ID != "agent:root" {
			t.Fatal("agent selection lost")
		}
		for _, line := range page.details.Data().Facts {
			if line.Label == "Context summary" {
				return line.Value
			}
		}
		return ""
	}
	if !strings.Contains(detail(), "Preparing") {
		t.Fatal("setup: summary preparation not visible")
	}
	apply("ready")
	app.syncWorkspacePanels()
	if !strings.Contains(detail(), "summary ready") {
		t.Fatalf("open details stayed stale or collapsed: %q", detail())
	}
	apply("discarded")
	app.syncWorkspacePanels()
	if detail() != "" {
		t.Fatalf("discarded summary remained in open details: %q", detail())
	}
}

func TestWorkspaceAgentsListIncludesPrevious(t *testing.T) {
	app := newFullTestApp(t)
	app.AddOrchestrator("root")
	items := app.workspaceAgentItems()
	if len(items) < 4 || items[0].ID != workspaceAgentsHeadingOpen || items[1].ID != "agent:root" ||
		items[len(items)-2].ID != workspaceAgentsHeadingSave || items[len(items)-1].Label != previousAgentsEmpty {
		t.Fatalf("Agents page items: %+v", items)
	}
	for _, item := range items {
		if item.Foldable && item.Header {
			t.Fatalf("a heading of the Agents page folds like an accordion: %+v", item)
		}
	}
}
