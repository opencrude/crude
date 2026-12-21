package viewmodel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/screens/statusoverview"
	"crude/tui/screens/termdock"
	"crude/tui/ui"
	"crude/workspace/document"
)

func TestWorkspaceUnsavedOpensSharedEdits(t *testing.T) {
	root := t.TempDir()
	runtime := remoteJourneyRuntime(t, "http://127.0.0.1:1")
	author := newRemoteJourneyShell(t, runtime, root)
	app := newRemoteJourneyShell(t, runtime, root).app
	paneJourneySize(app, 80, 24)
	live := author.app.ws.(shellport.LiveDocuments)
	path := filepath.Join(root, "notes.txt")
	if err := os.WriteFile(path, []byte("disk"), 0600); err != nil {
		t.Fatal(err)
	}
	named, err := live.OpenDocument(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	blank, err := author.app.ws.(shellport.UntitledDocuments).CreateUntitledDocument(t.Context(), "Scratch", "")
	if err != nil {
		t.Fatal(err)
	}
	var edits []document.Receipt
	for _, doc := range []document.Snapshot{named, blank} {
		receipt, err := live.EditDocument(t.Context(), document.Change{Owner: live.DocumentOwner(), DocumentID: doc.ID, BaseRevision: doc.Revision,
			RequestID: "edit-" + doc.Name, Edits: []document.Edit{{End: len(doc.Text), Text: "shared " + doc.Name}}})
		if err != nil || !receipt.Accepted {
			t.Fatalf("edit: %v %v", receipt, err)
		}
		edits = append(edits, receipt)
	}
	app.toggleWorkspacePanel(termdock.PanelProblems)
	app.paintShellFrame()
	runAppCommand(t, app, app.workspaceActivityCmd(time.Now().Add(time.Second)))
	app.paintShellFrame()
	if _, _, ok := presentedTextAt(app, "Unsaved documents"); ok {
		t.Fatal("the workspace link appeared in Problems")
	}
	app.toggleWorkspacePanel(termdock.PanelWorkspace)
	app.paintShellFrame()
	runAppCommand(t, app, app.workspaceActivityCmd(time.Now().Add(2*time.Second)))
	app.paintShellFrame()
	x, y, ok := presentedTextAt(app, "Unsaved documents (2)")
	if !ok {
		t.Fatalf("missing count:\n%s", paintedText(app))
	}
	rowJourneyClick(t, app, x, y, tea.MouseLeft)
	for _, doc := range []document.Snapshot{named, blank} {
		tab := app.EditorState.Tabs[doc.ID]
		if tab == nil || !tab.Editor.Modified() || tab.Editor.LineText(0) != "shared "+doc.Name {
			t.Fatalf("missing shared buffer %q:\n%s", doc.Name, paintedText(app))
		}
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "disk" {
		t.Fatal("opening wrote the file")
	}
	for i, edit := range edits {
		undo, err := live.UndoDocument(t.Context(), edit.DocumentID, "undo-"+edit.RequestID, edit.Revision, false)
		if err != nil || !undo.Accepted {
			t.Fatalf("undo: %v %v", undo, err)
		}
		runAppCommand(t, app, app.workspaceActivityCmd(time.Now().Add(time.Duration(3+i*2)*time.Second)))
		app.paintShellFrame()
		if _, _, visible := presentedTextAt(app, "Unsaved documents (1)"); visible != (i == 0) {
			t.Fatalf("count did not follow the dirty set:\n%s", paintedText(app))
		}
	}
	if _, _, ok := presentedTextAt(app, "Unsaved documents"); ok {
		t.Fatal("the link stayed visible when there were no unsaved changes")
	}
}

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
