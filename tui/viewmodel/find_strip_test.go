package viewmodel

import (
	"os"
	"path/filepath"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/ui"
)

// Find is the same strip in every kind of document: at the top of its pane and
// as wide. The document moves down below it and comes back when it closes.
func TestConnectedFindStripMovesEveryDocumentDown(t *testing.T) {
	root := t.TempDir()
	for name, text := range map[string]string{
		"main.go":     "package main\n\n// needle\nfunc main() {}\n",
		"guide.md":    "# Guide\n\nA needle in the text.\n",
		"notes.txt":   "one needle\n",
		"steps.ipynb": `{"cells":[{"cell_type":"markdown","metadata":{},"source":["A needle here"]}],"metadata":{},"nbformat":4,"nbformat_minor":5}`,
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, ""), root)
	app := shell.app
	event := func(msg tea.Msg) {
		t.Helper()
		_, command := app.Update(msg)
		runAppCommand(t, app, command)
		_ = app.View()
	}
	event(tea.WindowSizeMsg{Width: 130, Height: 40})
	pane := func() *mainPaneGroup { return app.panes.layout.groups[app.Win.ActiveGroup()] }
	for _, name := range []string{"main.go", "guide.md", "notes.txt", "steps.ipynb"} {
		t.Run(name, func(t *testing.T) {
			runAppCommand(t, app, app.openPaneFilesChecked(t.Context(), []string{filepath.Join(root, name)}, app.Win.ActiveGroup(), true))
			_ = app.View()
			before := pane().body
			strip := func(rows int) {
				t.Helper()
				fw := app.windowManager.Window(string(ui.OverlayFindReplace))
				if fw == nil {
					t.Fatal("no strip")
				}
				x, y := fw.Position()
				w, h := fw.Size()
				if x != before.X || y != before.Y || w != before.W || h != rows {
					t.Fatalf("the strip is at %d,%d with %dx%d, want %d rows over %+v", x, y, w, h, rows, before)
				}
				if body := pane().body; body.Y != before.Y+rows || body.Y+body.H != before.Y+before.H {
					t.Fatalf("the document is at %+v below %d rows", body, rows)
				}
			}
			event(tea.KeyPressMsg{Code: 'f', Mod: tea.ModCtrl})
			strip(2)
			for _, r := range "needle" {
				event(tea.KeyPressMsg{Code: r, Text: string(r)})
			}
			if fr := app.find.replace; fr == nil || fr.MatchCount != 1 {
				t.Fatalf("the search of %s: %+v", name, fr)
			}
			if _, replaces := app.find.target.(ui.FindReplacer); replaces {
				event(tea.KeyPressMsg{Code: 'h', Mod: tea.ModCtrl})
				strip(4)
			}
			event(tea.WindowSizeMsg{Width: 110, Height: 40})
			if fw := app.windowManager.Window(string(ui.OverlayFindReplace)); fw == nil {
				t.Fatal("a resize closed the strip")
			} else if w, _ := fw.Size(); w != pane().body.W {
				t.Fatalf("the strip has %d columns over a document of %d", w, pane().body.W)
			}
			event(tea.WindowSizeMsg{Width: 130, Height: 40})
			for i := 0; app.find.replace != nil && i < 2; i++ { // the first Esc can only drop the selection
				event(tea.KeyPressMsg{Code: tea.KeyEsc})
			}
			if after := pane().body; after != before || app.find.replace != nil {
				t.Fatalf("the document stays at %+v after Close, want %+v", after, before)
			}
		})
	}
}
