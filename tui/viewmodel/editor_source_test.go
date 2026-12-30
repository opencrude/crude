package viewmodel

import (
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/text/textdiff"
	"crude/tui/editor"
	"crude/tui/screens/markdownview"
	"crude/tui/ui"
	"crude/types/control"
)

func TestRenderedBlame(t *testing.T) {
	for _, route := range []string{"menu", "palette"} {
		t.Run(route, func(t *testing.T) {
			app, ws := newRealShellApp(t)
			paneJourneySize(app, 160, 40)
			text := markdownFixture(60)
			first, _ := openMarkdownFile(t, app, ws.RootPath, "notes.md", text)
			app.splitEditor(ui.Horizontal, false)
			_ = app.View()
			md, ed := app.activeMarkdown(), app.EditorState.Editor
			if md == nil || md == first || md.Mode() != markdownview.Preview {
				t.Fatal("missing linked preview")
			}
			ed.SetGitAnnotation(ed.Revision(), text, nil, []editor.GitBlameLine{{Line: 1, Hash: "a1234567", Author: "Kai"}}, false)
			ed.PlaceCaret(strings.Index(text, "## Section 50")+3, false)
			pressKeys(t, app, tea.KeyPressMsg{Code: 'x', Text: "x"})
			dirty, line, col := ed.Value(), ed.CursorLine(), ed.CursorCol()
			_ = app.View()
			if !ed.Modified() || md.Mode() != markdownview.Preview || line < 30 {
				t.Fatal("live edit did not stay in preview")
			}
			if route == "menu" {
				menu := app.buildEditorContextMenu(tea.Mouse{})
				activateMenuItem(t, menuItem(t, menu, "Git").Submenu, "Annotate with blame")
			} else {
				app.toggleCommandPalette()
				_ = app.View()
				typeDigits(t, app, "git blame")
				pressKeys(t, app, tea.KeyPressMsg{Code: tea.KeyEnter})
			}
			_ = app.View()
			if !ed.BlameShown() || md.Mode() != markdownview.Source || md.SourceRect().Empty() || first.Mode() != markdownview.Preview {
				t.Fatalf("blame=%v active=%v sibling=%v", ed.BlameShown(), md.Mode(), first.Mode())
			}
			if app.EditorState.Editor != ed || ed.Value() != dirty || !ed.Modified() || ed.CursorLine() != line || ed.CursorCol() != col || line < int(ed.TopLine()) || line >= int(ed.TopLine())+md.SourceRect().H {
				t.Fatal("lost live edit or reading place")
			}
			pressKeys(t, app, tea.KeyPressMsg{Code: 'z', Mod: tea.ModCtrl})
			if ed.Value() != text || ed.Modified() {
				t.Fatal("undo did not restore the clean file")
			}
		})
	}
}

func TestRenderedCommands(t *testing.T) {
	for _, name := range []string{"file.md", "file.typ", "file.svg", "text.ipynb"} {
		t.Run(name, func(t *testing.T) {
			var app *App
			if name == "text.ipynb" {
				app = openNotebookWithText(t, 52, 15)
			} else {
				a, ws := newRealShellApp(t)
				app = a
				paneJourneySize(app, 52, 15)
				openMarkdownFile(t, app, ws.RootPath, name, "<svg xmlns=\"http://www.w3.org/2000/svg\">\n<rect width=\"2\" height=\"3\"/>\n</svg>\n")
			}
			md, nb := app.activeMarkdown(), app.activeNotebook()
			ed := app.EditorState.Editor
			pressKeys(t, app, tea.KeyPressMsg{Code: 'f', Mod: tea.ModCtrl})
			if md != nil && md.Mode() != markdownview.Preview || nb != app.activeNotebook() {
				t.Fatal("Find switched to source")
			}
			app.closeFindReplace()
			pressKeys(t, app, ctrlG())
			if app.TextPrompt == nil || md != nil && md.Mode() != markdownview.Source || app.activeNotebook() != nil {
				t.Fatal("Go to line did not open over source")
			}
			typeDigits(t, app, "2")
			pressKeys(t, app, tea.KeyPressMsg{Code: tea.KeyEnter})
			if ed.CursorLine() != 1 || app.EditorState.Editor != ed || ed.Modified() {
				t.Fatal("did not jump to the same file")
			}
		})
	}
}

func TestRenderedFileWithoutSource(t *testing.T) {
	app, ws := newRealShellApp(t)
	openImageFromTree(t, app, writeImageFixture(t, ws.RootPath, "image.png"))
	image := app.activeImageView()
	pressKeys(t, app, ctrlG())
	if image == nil || image != app.activeImageView() || app.TextPrompt != nil {
		t.Fatal("Go to line left the picture")
	}
	for _, n := range app.ws.Status().Notifications(true) {
		if strings.Contains(n.Summary, "no source view") {
			return
		}
	}
	t.Fatal("no explanation for the unavailable command")
}

func TestRenderedGitLineCommands(t *testing.T) {
	for _, route := range []string{"Inspect change", "Roll back this change", "Show line history"} {
		t.Run(route, func(t *testing.T) {
			app, ws := newRealShellApp(t)
			paneJourneySize(app, 115, 30)
			const text = "Intro\n\nchanged here\n\nEnd\n"
			md, _ := openMarkdownFile(t, app, ws.RootPath, "changes.md", text)
			ed := app.EditorState.Editor
			hunk := textdiff.Hunk{OldStart: 2, NewStart: 2, OldLines: []string{"before\n"}, NewLines: []string{"changed here\n"}}
			ed.SetGitAnnotation(ed.Revision(), strings.Replace(text, "changed here", "before", 1), []textdiff.Hunk{hunk}, nil, false)
			x, y := shellTextCell(t, app, "changed here")
			if route == "Show line history" {
				ed.SetSelection(2, 0, 2, 7)
			}
			git := menuItem(t, app.buildEditorContextMenu(tea.Mouse{X: x, Y: y}), "Git").Submenu
			switch route {
			case "Inspect change":
				activateMenuItem(t, menuItem(t, git, "Line changes").Submenu, route)
				if app.editor.changes == nil || app.editor.changes.source != ed || app.overlayHost.Window(editorChangesOverlay) == nil {
					t.Fatal("wrong change window")
				}
			case "Roll back this change":
				activateMenuItem(t, git, route)
				if ed.Value() != "Intro\n\nbefore\n\nEnd\n" {
					t.Fatal("wrong change reverted")
				}
				pressKeys(t, app, tea.KeyPressMsg{Code: 'z', Mod: tea.ModCtrl})
				if ed.Value() != text {
					t.Fatal("rollback lost undo")
				}
			case "Show line history":
				before := app.git.lineHistory.sequence
				activateMenuItem(t, git, route)
				if !ed.HasSelection() || app.git.lineHistory.sequence != before+1 {
					t.Fatal("line history did not read the selection exactly once")
				}
			}
			if md.Mode() != markdownview.Source {
				t.Fatal("Git action left source hidden")
			}
		})
	}
}

func TestRenderedFold(t *testing.T) {
	app, ws := newRealShellApp(t)
	paneJourneySize(app, 112, 30)
	md, _ := openMarkdownFile(t, app, ws.RootPath, "fold.md", "list\n    nested\n    more\nend\n")
	ed := app.EditorState.Editor
	pressKeys(t, app, tea.KeyPressMsg{Code: '-', Mod: tea.ModAlt})
	_ = app.View()
	if md.Mode() != markdownview.Source || ed.ExportFolds() == nil || ed.Modified() {
		t.Fatal("fold did not collapse a source block")
	}
}

func TestRenderedBlameAfterScrolling(t *testing.T) {
	app, ws := newRealShellApp(t)
	paneJourneySize(app, 110, 30)
	text := markdownFixture(90)
	md, _ := openMarkdownFile(t, app, ws.RootPath, "scroll.md", text)
	ed := app.EditorState.Editor
	ed.SetGitAnnotation(ed.Revision(), text, nil, nil, false)
	md.Live().ScrollToOffset(strings.Index(text, "## Section 70"))
	_ = app.View()
	line := ed.OffsetLine(md.Live().TopOffset())
	app.executePaletteCommand("edit.blame")
	_ = app.View()
	if !ed.BlameShown() || md.Mode() != markdownview.Source || line < 100 || line < int(ed.TopLine()) || line >= int(ed.TopLine())+md.SourceRect().H {
		t.Fatalf("reader line %d outside source from %.0f", line, ed.TopLine())
	}
}

func TestRenderedNotebookCellShortcut(t *testing.T) {
	app := openNotebookWithText(t, 112, 30)
	nb := app.activeNotebook()
	pressNotebookKey(t, app, tea.KeyPressMsg{Code: tea.KeyEnter})
	pressNotebookKey(t, app, tea.KeyPressMsg{Code: '_', Mod: tea.ModCtrl})
	if app.activeNotebook() != nb || strings.Count(activeNotebookText(t, app), `"cell_type"`) != 3 {
		t.Fatal("the source command stole split cell")
	}
}

func TestRenderedControlFold(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "actions.md")
	writeFile(t, path, "list\n    child\n    another\nend\n")
	runtime := remoteJourneyRuntime(t, "http://unused.invalid")
	app := newRemoteJourneyShell(t, runtime, root).app
	ed := liveTestOpen(t, app, path)
	paneJourneySize(app, 112, 30)
	app.setFocusEditor()
	_ = app.View()
	md := app.activeMarkdown()
	if md == nil || md.Mode() != markdownview.Preview {
		t.Fatal("missing remote preview")
	}
	action := func(token string) control.Result {
		return productRequest(t, app, "editor.action", ed.DocumentState().DocumentID, "", map[string]any{"action_id": "view.fold", "view_token": token}, nil)
	}
	token := ed.ActionToken()
	ed.SetCursorPosition(0, 1)
	if action(token).State != control.Failed || md.Mode() != markdownview.Preview {
		t.Fatal("stale control switched the view")
	}
	if action(ed.ActionToken()).State != control.Applied || md.Mode() != markdownview.Source || ed.ExportFolds() == nil {
		t.Fatal("valid control did not fold the source")
	}
}
