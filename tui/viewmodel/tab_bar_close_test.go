package viewmodel

import (
	"os"
	"path/filepath"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/editor"
	"crude/tui/filetree"
	"crude/tui/theme"
	"crude/tui/window"
)

// TestTabBarCloseClickAtProductionGeometry drives the real viewmodel mouse
// path (classifyShellRegion → root host → tabs action → handleAgentTabClose)
// with a sidebar + PadLR inset matching live layout, not the isolated
// shelltabs Host contract.
func TestTabBarCloseClickAtProductionGeometry(t *testing.T) {
	dir := t.TempDir()
	pathA := filepath.Join(dir, "alpha.go")
	pathB := filepath.Join(dir, "beta.go")
	for _, p := range []string{pathA, pathB} {
		if err := os.WriteFile(p, []byte("package main\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	app := newFullTestApp(t)
	app.width, app.height = 140, 40
	app.Theme = theme.DefaultDark()
	app.editor.buffers = editor.NewBufferManager()
	app.Win = window.New(app.Theme)
	app.FocusStack.Clear()
	app.launcher.screen = nil

	model := filetree.NewFileTreeModel(dir)
	app.Tree = NewTreeState(model, 30)
	app.Tree.Visible = true
	app.tree.screen.SetModel(model)

	app.AddOrchestrator(
		"agent")

	if _, err := app.openEditorTab(pathA); err != nil {
		t.Fatal(err)
	}
	if _, err := app.openEditorTab(pathB); err != nil {
		t.Fatal(err)
	}
	if app.Win.TabCount() < 2 {
		t.Fatalf("need ≥2 tabs, got %d", app.Win.TabCount())
	}
	before := app.Win.TabCount()

	app.syncTabBarHost()
	app.paintShellFrame()
	tabs := app.panes.tabs.TabsControl()
	closeLocal := tabs.CloseLocalX(0)
	if closeLocal < 0 {
		t.Fatal("could not resolve close local X for tab 0")
	}
	// The close glyph sits closeLocal columns right of the strip's rail column
	// (one separator column in from the sidebar).
	screenX := app.tabBarRailCol() + closeLocal

	idx, closeHit := app.tabBarHitTest(screenX)
	if idx != 0 || !closeHit {
		t.Fatalf("tabBarHitTest(%d)=(%d,%v) want (0,true); rail=%d local=%d",
			screenX, idx, closeHit, app.tabBarRailCol(), closeLocal)
	}

	_, _ = app.dispatchMouseClick(tea.MouseClickMsg{
		X: screenX, Y: app.shellTopRow(), Button: tea.MouseLeft,
	})
	if app.Win.TabCount() != before-1 {
		t.Fatalf("after close click tab count=%d want %d", app.Win.TabCount(), before-1)
	}
}
