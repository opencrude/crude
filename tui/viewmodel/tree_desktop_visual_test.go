package viewmodel

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// This fixture mounts the actual file tree and context menu for the repository
// capture workflow. It never opens an external application or the user's data.
// F2 opens the tree menu, F3 opens an inactive tab's menu, F4 opens the HTML
// editor menu, F5 selects its Language row, and F9 exits.
func TestTreeDesktopRevealVisualAcceptance(t *testing.T) {
	if os.Getenv("CRUDE_VISUAL_TREE_REVEAL") != "1" {
		t.Skip("dedicated sequential native capture")
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "reveal.txt"), []byte("Tree desktop reveal acceptance"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".hidden.txt"), []byte("Hidden file"), 0o600); err != nil {
		t.Fatal(err)
	}
	html := "<!doctype html>\n<html>\n  <head><title>Menu check</title></head>\n  <body>\n    <h1>Another tab</h1>\n  </body>\n</html>\n"
	if err := os.WriteFile(filepath.Join(root, "other.html"), []byte(html), 0o600); err != nil {
		t.Fatal(err)
	}
	app := newEditorPaintApp(t, root)
	app.registerOverlayHandlers()
	// The visual fixture starts after dismissing the unrelated trust question.
	app.onboarding.trust.askedOwner = app.ws
	app.onboarding.trust.askedGen = app.workspaces.switchGen.Load()
	for _, name := range []string{"reveal.txt", "other.html"} {
		if _, err := app.openEditorTab(filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	app.setActivity(activityFiles, true)
	model := &treeDesktopVisualModel{captureShell: captureShell{App: app}, t: t, target: filepath.Join(root, "reveal.txt")}
	program := tea.NewProgram(model, tea.WithWidthMethod(ansi.GraphemeWidth))
	app.SetProgram(program)
	restore := installDetachedMessageSinkForTest(app, program.Send)
	defer restore()
	if _, err := program.Run(); err != nil {
		t.Fatal(err)
	}
	if model.failure != nil {
		t.Fatal(model.failure)
	}
}

type treeDesktopVisualModel struct {
	captureShell
	t       *testing.T
	target  string
	failure error
}

func (*treeDesktopVisualModel) Init() tea.Cmd { return tickCmd() }

func (m *treeDesktopVisualModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := msg.(tea.KeyPressMsg); ok {
		switch key.Code {
		case tea.KeyF2:
			x, y := editorTreePoint(m.t, m.App, "reveal.txt")
			_, cmd := m.App.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseRight})
			return m, cmd
		case tea.KeyF3:
			tab := m.App.Win.TabByTitle(m.App.editorTabTitle(m.target))
			if tab == nil {
				m.t.Fatal("visual fixture file tab is missing")
			}
			x, y := paneTabPoint(m.t, m.App, tab.ID)
			_, cmd := m.App.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseRight})
			return m, cmd
		case tea.KeyF4:
			if r, ok := m.App.screenRectOf(m.App.editor.screen.ID()); ok && r.W > 8 && r.H > 1 {
				m.App.EditorState.Editor.SetSelection(0, 0, 0, 9)
				_, cmd := m.App.Update(tea.MouseClickMsg{X: r.X + min(12, r.W-1), Y: r.Y + 1, Button: tea.MouseRight})
				if m.App.LastContextMenu != nil {
					return m, cmd
				}
			}
			m.failure = fmt.Errorf("editor context menu did not open")
		case tea.KeyF5:
			if menu := m.App.LastContextMenu; menu != nil {
				for range menu.FlatItems {
					if paneMenuLabel(menu) == "Language" {
						return m, nil
					}
					_, _ = m.App.Update(tea.KeyPressMsg{Code: tea.KeyDown})
				}
			}
			m.failure = fmt.Errorf("editor context menu has no Language row")
		case tea.KeyF9:
			return m, tea.Quit
		}
	}
	_, cmd := m.App.Update(msg)
	return m, cmd
}
