package viewmodel

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/statusoverview"
	"crude/tui/screens/termdock"
	"crude/tui/ui"
)

// A document that was never saved is listed by its display name in its own
// group of the Workspace Tabs page, never by its internal identity, and its
// Save… opens the Save File window for exactly that document.
func TestWorkspaceTabsListUnsavedDocuments(t *testing.T) {
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, "http://127.0.0.1:1"), t.TempDir())
	app := shell.app
	paneJourneySize(app, 120, 30)
	runAppCommand(t, app, app.createPaneUntitled(app.Win.ActiveGroup()))
	ed := app.EditorState.Editor
	if ed == nil || ed.FilePath() != "" {
		t.Fatal("precondition: no unnamed document")
	}
	var unsaved []statusoverview.Item
	group := ""
	for _, item := range app.statusTabItems() {
		if item.Header {
			group = item.ID
			continue
		}
		if strings.Contains(item.Label, "untitled:") || strings.Contains(item.Subtitle, "untitled:") {
			t.Fatalf("the Tabs page shows an internal document identity: %+v", item)
		}
		if group == "group-unsaved" {
			unsaved = append(unsaved, item)
		}
	}
	if len(unsaved) != 1 || unsaved[0].Label != ed.BaseTitle() || unsaved[0].Summary != "Not saved" {
		t.Fatalf("unsaved group = %+v, want the document %q", unsaved, ed.BaseTitle())
	}
	app.toggleWorkspacePanel(termdock.PanelWorkspace)
	clickHubTab(t, app, "Tabs")
	if _, _, ok := presentedTextAt(app, "Unsaved files (1)"); !ok || !expandHubTabsRow(app, unsaved[0].ID) {
		t.Fatal("the Tabs page did not show an expandable Unsaved files row")
	}
	app.paintShellFrame()
	x, y, ok := presentedTextAt(app, "Save…")
	if !ok {
		t.Fatal("the expanded file does not offer Save…")
	}
	rowJourneyClick(t, app, x, y, tea.MouseLeft)
	if !app.overlayHost.IsOpen(ui.OverlayFilePicker) || app.editor.untitledSave == nil || app.editor.untitledSave.editor != ed {
		t.Fatal("Save… did not open Save File for the unsaved document")
	}
}
