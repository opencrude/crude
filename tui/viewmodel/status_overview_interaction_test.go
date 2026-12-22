package viewmodel

import (
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/editor"
	"crude/tui/screens/termdock"
	"crude/tui/screens/workspacehub"
	"crude/tui/ui"
	"crude/types/insight"
	"crude/workspace/terminalruntime"
)

func TestWorkspacePanelRowClickRoutesThroughRootHost(t *testing.T) {
	app := newFullTestApp(t)
	app.width, app.height = 120, 30
	app.AddOrchestrator("root")
	bindDetailFixture(app, "root")
	app.ws.AgentMgr().Node("root").Label = "Target agent"
	app.toggleWorkspacePanel(termdock.PanelWorkspace)
	clickHubTab(t, app, "Agents")
	app.paintShellFrame()
	r, ok := app.mountedRowRect(app.hub.agents.list)
	if !ok || app.hostOf(app.hub.agents.list.ID()) != app.rootHost {
		t.Fatal("Agents list is not mounted in the shell")
	}
	for y := range r.H {
		if row, ok := app.hub.agents.list.ItemAtLocalY(y); ok && row.ID == "agent:root" {
			rowJourneyClick(t, app, r.X+6, r.Y+y, tea.MouseLeft)
			break
		}
	}
	if app.hub.agents.detail == nil || app.hub.agents.detail.item.ID != "agent:root" || app.hostOf(workspacehub.AgentDetailsID) != app.rootHost {
		t.Fatal("agent click did not open the docked details page")
	}
	rowJourneyKey(t, app, tea.KeyEsc)
	if app.hub.agents.detail != nil || app.hub.screen.Active() != workspacehub.TabAgents {
		t.Fatal("Esc did not return to Agents")
	}
}

func TestHeaderFactsOpenTheirOwnControls(t *testing.T) {
	app := goToLineApp(t, 3)
	paneJourneySize(app, 164, 40)
	ed := app.EditorState.Editor
	ed.SetGitAnnotation(ed.Revision(), ed.Value(), nil, []editor.GitBlameLine{{Line: 1, Hash: "deadbeefcafebabe", ShortHash: "deadbee", Author: "Ada"}}, false)
	ed.SetDiagnostics(editorDiagnosticFacts(ed, []insight.LSPDiagnostic{{Line: 0, Col: 0, EndLine: 0, EndCol: 7, Severity: editor.DiagError, Message: "test diagnostic"}}))
	click := func(action string) {
		t.Helper()
		app.paintShellFrame()
		r := app.headerActionRect(action)
		if r.Empty() {
			t.Fatalf("no %s on header %q", action, rowText(app, app.frameTopRow()))
		}
		rowJourneyClick(t, app, r.X, r.Y, tea.MouseLeft)
		if app.workspaceHubShown() {
			t.Fatalf("%s opened Workspace", action)
		}
	}
	click("editor-position")
	if app.TextPrompt == nil || app.TextPrompt.Kind != ui.TextPromptGoToLine {
		t.Fatal("position did not open Go to line")
	}
	// Use the selected prefill and exercise navigation before the next click.
	typeDigits(t, app, "1:2")
	rowJourneyKey(t, app, tea.KeyEnter)
	if app.TextPrompt != nil || ed.CursorLine() != 0 || ed.CursorCol() != 1 {
		t.Fatal("the header jump did not move to 1:2")
	}
	click("editor-blame")
	if item, ok := contextMenuItem(app.LastContextMenu, "Copy blame commit"); !ok || item.Disabled || item.Detail != "deadbeefcafebabe" {
		t.Fatal("blame did not offer to copy the commit")
	}
	rowJourneyKey(t, app, tea.KeyEsc)
	click("editor-problems")
	if !app.panelShown(termdock.PanelProblems) {
		t.Fatal("diagnostics did not open Problems")
	}
	app.dockTerminalInfo(terminalruntime.Info{ID: "shell", Title: "Build"})
	click("terminal-controls")
	if _, ok := contextMenuItem(app.LastContextMenu, "Rename terminal"); !ok {
		t.Fatal("terminal header did not open terminal controls")
	}
}
