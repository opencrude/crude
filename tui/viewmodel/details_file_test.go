package viewmodel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/screens/details"
	"crude/tui/screens/gitpanel"
	"crude/types/insight"
)

func readFileDetails(t *testing.T, app *App) string {
	t.Helper()
	app.View()
	for i := 1; i <= 2; i++ {
		runAppCommand(t, app, app.tickDetails(time.Now().Add(time.Duration(i)*time.Second)))
		app.View()
	}
	return app.details.mount.screen.Data().Text()
}

type detailsOutlinePort struct {
	shellport.Workspace
	lsp shellport.LSPService
}

func (w *detailsOutlinePort) LSPMgr() shellport.LSPService { return w.lsp }

type detailsSymbols struct{ shellport.LSPService }

func (w detailsSymbols) DocumentSymbols(path string) []insight.LSPSymbol {
	if filepath.Base(path) != "alpha.txt" {
		return nil
	}
	return []insight.LSPSymbol{{Name: "Parent", Kind: 5, Line: 0, EndLine: 3, Children: []insight.LSPSymbol{{Name: "Target", Kind: 6, Line: 2, Col: 2, EndLine: 2, EndCol: 8}}}}
}

func TestDetailsFileMovesWithEditorAndOutline(t *testing.T) {
	app := detailsTestApp(t, 180)
	path := filepath.Join(app.ws.RootPath(), "alpha.txt")
	if err := os.WriteFile(path, []byte("Parent\r\n\r\n  Target\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	openEditorTabs(t, app, "alpha.txt")
	w := &detailsOutlinePort{Workspace: app.ws, lsp: detailsSymbols{app.ws.LSPMgr()}}
	app.ws = w
	defer func() { app.ws = w.Workspace }()
	detailsShortcut(t, app)
	text := readFileDetails(t, app)
	for _, want := range []string{"alpha.txt", "Folder: " + app.ws.RootPath(), "Size:", "Changed:", "Encoding: UTF-8", "Line ends: CRLF", "Indentation:", "Target"} {
		if !strings.Contains(text, want) {
			t.Fatalf("no %q in %s", want, text)
		}
	}
	pressDetail(t, app, "Target")
	if app.EditorState.Editor.CursorLine() != 2 || app.EditorState.Editor.CursorCol() != 2 || app.focusTarget() != FocusEditor {
		t.Fatal("wrong symbol destination")
	}
	pressDetail(t, app, "Indentation")
	if app.LastContextMenu == nil || !strings.Contains(menuLabels(app.LastContextMenu), "Indent with tabs") {
		t.Fatal("missing indentation menu")
	}
	detailsKey(t, app, tea.KeyEsc, 0)
	late := detailsFileMsg{owner: app.ws, generation: app.workspaces.switchGen.Load(), read: app.details.read, file: app.details.file}
	openEditorTabs(t, app, "other.txt")
	app.View()
	app.Update(late)
	readFileDetails(t, app)
	if data := app.details.mount.screen.Data(); data.Title != "other.txt" || strings.Contains(data.Text(), "Target") {
		t.Fatalf("stale file %s", data.Text())
	}
	pressDetail(t, app, "Folder")
	if app.focusTarget() != FocusTree || !app.details.open {
		t.Fatal("missing folder destination")
	}
}

func TestDetailsFileConnectedGit(t *testing.T) {
	root, _ := invoiceBranches(t)
	one := newRemoteJourneyShell(t, remoteJourneyRuntime(t, ""), root)
	app := one.app
	app.onboarding.trust.askedOwner = app.ws
	app.onboarding.trust.askedGen = app.workspaces.switchGen.Load()
	paneJourneySize(app, 180, 48)
	openFileActionEditor(t, app, filepath.Join(root, "invoice.txt"))
	detailsShortcut(t, app)
	if text := readFileDetails(t, app); !strings.Contains(text, "Last change:") || !strings.Contains(text, "invoice.txt") {
		t.Fatal(text)
	}
	pressDetail(t, app, "Encoding")
	if app.LastContextMenu == nil || !strings.Contains(menuLabels(app.LastContextMenu), "UTF-8") {
		t.Fatal("encoding did not open")
	}
	detailsKey(t, app, tea.KeyEsc, 0)
	pressDetail(t, app, "Blame")
	if !app.EditorState.Editor.BlameShown() {
		t.Fatal("Blame did not show")
	}
	pressDetail(t, app, "History of this file")
	if !app.gitPanelOpen() || app.git.panel.Mode() != gitpanel.ModeHistory || app.git.log.query.Path != "invoice.txt" {
		t.Fatal("wrong Git file history")
	}
}

func TestDetailsFileViewers(t *testing.T) {
	app := detailsTestApp(t, 180)
	root := app.ws.RootPath()
	detailsShortcut(t, app)
	openImageFromTree(t, app, writeImageFixture(t, root, "photo.png"))
	if text := readFileDetails(t, app); !strings.Contains(text, "photo.png") || !strings.Contains(text, "80 × 40") || strings.Contains(text, "Encoding") {
		t.Fatal(text)
	}
	sink := openPDFFromTree(t, app, writePDFFixture(t, root, "book.pdf", 3))
	pumpPDF(t, app, sink, func() bool { return len(app.activePDFView().Info().Pages) == 3 })
	if text := readFileDetails(t, app); !strings.Contains(text, "Pages: 3") || strings.Contains(text, "80 × 40") {
		t.Fatal(text)
	}
	openNotebookFromTree(t, app, writeNotebookFixture(t, root, "lab.ipynb"))
	if text := readFileDetails(t, app); !strings.Contains(text, "lab.ipynb") || !strings.Contains(text, "Notebook") || strings.Contains(text, "Encoding") {
		t.Fatal(text)
	}
	if r := detailsRect(t, app, details.ScreenID); !strings.Contains(paneJourneyText(app, r), "lab.ipynb") {
		t.Fatal("notebook title is missing")
	}
}
