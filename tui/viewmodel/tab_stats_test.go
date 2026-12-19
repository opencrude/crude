package viewmodel

import (
	"strings"
	"testing"

	"crude/tui/screens/termdock"
	"crude/tui/screens/workspacehub"
	"crude/workspace/agentstate"
)

// The header's tab count opens the Workspace panel's Tabs page in a window
// with the pointed-to agent selected and its details open. No second Open
// Tabs window exists.
func TestHeaderTabCountOpensWorkspaceTabs(t *testing.T) {
	app := newFullTestApp(t)
	app.width, app.height = 160, 40
	app.AddOrchestrator("root")
	runAppCommand(t, app, app.openWorkspaceTabs("agent:root"))
	if app.hub.screen.Active() != workspacehub.TabTabs || !app.panelShown(termdock.PanelWorkspace) {
		t.Fatalf("Workspace Tabs page is not shown: tab=%s", app.hub.screen.Active())
	}
	tab := app.panelTab(termdock.PanelWorkspace)
	if tab == nil || !app.Win.IsFloating(tab.Group) {
		t.Fatal("the Workspace panel did not open in its own window")
	}
	if item, ok := app.hub.tabs.Selected(); !ok || item.ID != "agent:root" || !app.hub.tabs.IsExpanded("agent:root") {
		t.Fatalf("the pointed-to agent is not selected and open: %+v", item)
	}
	// A second click switches the shown hub instead of opening another one.
	runAppCommand(t, app, app.openLocalHistory())
	runAppCommand(t, app, app.openWorkspaceTabs(""))
	if app.hub.screen.Active() != workspacehub.TabTabs || app.panelTab(termdock.PanelWorkspace).ID != tab.ID {
		t.Fatal("the Workspace panel moved instead of switching its tab")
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
	runAppCommand(t, app, app.openWorkspaceTabs("agent:root"))
	screen := app.hub.tabs
	if !screen.IsExpanded("agent:root") {
		t.Fatal("setup: agent details did not expand")
	}
	detail := func() string {
		item, ok := screen.Selected()
		if !ok {
			t.Fatal("agent selection was lost")
		}
		for _, line := range item.Lines {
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
	if !screen.IsExpanded("agent:root") || !strings.Contains(detail(), "summary ready") {
		t.Fatalf("open disclosure stayed stale or collapsed: %q", detail())
	}
	apply("discarded")
	app.syncWorkspacePanels()
	if !screen.IsExpanded("agent:root") || detail() != "" {
		t.Fatalf("discarded summary remained in open disclosure: %q", detail())
	}
}

// The Tabs page lists open work; saved agents are on the Agents page.
func TestPreviousAgentsHaveTheirOwnWorkspaceTab(t *testing.T) {
	app := newFullTestApp(t)
	app.AddOrchestrator("root")
	for _, item := range app.statusTabItems() {
		if strings.HasPrefix(item.ID, "session:") || strings.Contains(item.Label, "Previous") {
			t.Fatal("previous agents appear on the Tabs page")
		}
	}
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
