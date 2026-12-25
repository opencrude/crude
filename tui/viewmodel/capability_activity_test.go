package viewmodel

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/shellheader"
	"crude/tui/screens/workspacehub"
	"crude/tui/ui"
	captypes "crude/types/capability"
)

func activitySnapshot(agent string) captypes.Snapshot {
	return captypes.Snapshot{Generation: 7, Settings: captypes.Settings{
		Skills:      map[string]captypes.SkillConfig{"review": {ID: "review", Name: "Review guide"}, "other": {ID: "other", Name: "Unused skill"}},
		Connections: map[string]captypes.ConnectionConfig{"live": {ID: "live", Name: "Desktop tools"}, "old": {ID: "old", Name: "Cached tools"}},
	}, Bindings: []captypes.AgentBinding{{AgentID: agent, ID: "review", Kind: captypes.KindSkill}, {AgentID: "missing", ID: "other", Kind: captypes.KindSkill}}, Connections: []captypes.ConnectionState{{ID: "live", State: "connected"}, {ID: "old", State: "connected", Cached: true}}}
}

func TestActiveToolsFollowOwnerAndOpenSessionSwitches(t *testing.T) {
	app, _ := setupSessionDeckApp(t)
	paneJourneySize(app, 130, 38)
	app.applyObservedCapabilitySnapshot(activitySnapshot("agent"), nil, false)
	app.composer.input.SetInput("untouched")
	app.paintShellFrame()
	r := app.headerActionRect(sessionSkills)
	header := rowText(app, app.frameTopRow())
	if r.Empty() || !strings.Contains(header, "Skills 1") || !app.headerActionRect(sessionServers).Empty() || strings.Contains(header, "MCP 1") {
		t.Fatal(header)
	}
	rowJourneyClick(t, app, r.X+r.W-1, r.Y, tea.MouseLeft)
	if p := app.capabilities.picker; p == nil || p.screen.Category() != captypes.KindSkill || p.session != app.ActiveSession {
		t.Fatal("Skills did not open the session picker")
	}
	app.overlayHost.Close(ui.OverlayCapabilityPicker)
	clickAgentSelector(t, app, shellheader.AccessAction)
	chooseMenuItem(t, app, "Session MCP servers")
	if p := app.capabilities.picker; p == nil || p.screen.Category() != captypes.KindMCP || p.session != app.ActiveSession {
		t.Fatal("lost the session MCP switches")
	}
	app.overlayHost.Close(ui.OverlayCapabilityPicker)
	clickWorkspaceCount(t, app, "workspace.tools", "@1")
	app.paintShellFrame()
	text := shellText(app)
	if !app.workspacePageShown(workspacehub.TabTools) || !strings.Contains(text, "Desktop tools") || !strings.Contains(text, "Review guide") || strings.Contains(text, "Cached tools") || strings.Contains(text, "Unused skill") {
		t.Fatal(text)
	}
	app.applyObservedCapabilitySnapshot(captypes.Snapshot{Generation: 8}, nil, false)
	app.paintShellFrame()
	if _, ok := app.footerSegmentRect("workspace.tools"); ok || !strings.Contains(shellText(app), "No active tools") || app.composer.input.Value() != "untouched" {
		t.Fatal(shellText(app))
	}
}

func TestWorkspaceMCPCountFromFile(t *testing.T) {
	app, _ := setupSessionDeckApp(t)
	wsOf(app).RootPath = t.TempDir()
	openEditorTabs(t, app, "current.txt")
	file := app.Win.ActiveTab().ID
	paneJourneySize(app, 40, 22)
	useFinger(t, app, true)
	snapshot := activitySnapshot("agent")
	snapshot.Connections = append(snapshot.Connections,
		captypes.ConnectionState{ID: "another", State: "connected"},
		captypes.ConnectionState{ID: "pending", State: "connected", AuthPending: true})
	app.applyObservedCapabilitySnapshot(snapshot, nil, false)
	if !app.capabilityObservationVisible() {
		t.Fatal("switching to a file stopped observing the footer count")
	}
	settings := app.ws.AppDefaults()
	settings.UI.UseNerdFont, settings.UI.ShowIcons = new(true), new(true)
	wsOf(app).SetAppDefaults(settings)
	app.ApplyThemePreset("dark")
	for _, place := range app.phoneWorkspaceDestinations() {
		if !ui.IsLargeIcon(place.icon) {
			t.Errorf("the drawer row %q has no icon: %q", place.label, place.icon)
		}
	}
	// A phone carries the count on the drawer's MCP servers row.
	clickWorkspaceCount(t, app, "workspace.tools", "2")
	if app.Win.ActiveTab().ID != file || !app.workspacePageShown(workspacehub.TabTools) {
		t.Fatal("the MCP count did not open Tools alongside the file")
	}
}
