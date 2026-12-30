package viewmodel

import (
	"os"
	"path/filepath"
	"testing"

	"crude/workspace/agentstate"
	"crude/workspace/projectstore"

	"crude/tui/agentnav"

	tea "charm.land/bubbletea/v2"

	"crude/tui/editor"
	"crude/tui/filetree"
	"crude/tui/screens/launcher"
)

// TestFocusPrecedence_TreeWinsOverVisibleLauncher verifies sidebar keyboard
// routing (including `/` filter) when FocusTree is pushed while the welcome
// launcher is still visible (no open tabs).
func TestFocusPrecedence_TreeWinsOverVisibleLauncher(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	app := newFullTestApp(t)
	app.width, app.height = 100, 30
	app.chat.areaHeight = 20
	app.editor.buffers = editor.NewBufferManager()
	app.EditorState = NewEditorState()
	wsOf(app).AgentMgr = agentstate.NewManager()
	app.AgentView = agentnav.New(app.ws.AgentMgr())

	app.launcher.screen.SetData(dir, nil)
	app.paintShellFrame()

	model := filetree.NewFileTreeModel(dir)
	app.Tree = NewTreeState(model, 28)
	app.Tree.Visible = true
	app.tree.screen.SetModel(model)
	app.paintShellFrame()

	if !app.launcherHostVisible() {
		t.Fatal("precondition: launcher should be visible with no tabs")
	}

	// Without tree focus, launcher owns keys.
	app.FocusStack.Clear()
	if app.focusTarget() != FocusLauncher {
		t.Fatalf("focusTarget=%v want FocusLauncher", app.focusTarget())
	}
	app.dispatchKeyPress(tea.KeyPressMsg{Code: tea.KeyDown})
	if got := app.launcher.screen.SelectedItem(); got == nil || got.Kind != launcher.ItemOpenFolder {
		t.Fatalf("launcher should move selection on Down, got %#v", got)
	}

	// With tree focus, `/` opens tree filter even though launcher is visible.
	app.FocusStack.Clear()
	app.FocusStack.Push(FocusTree)
	if app.focusTarget() != FocusTree {
		t.Fatalf("focusTarget=%v want FocusTree with launcher visible", app.focusTarget())
	}
	app.dispatchKeyPress(tea.KeyPressMsg{Code: '/', Text: "/"})
	if !model.FilterActive() {
		t.Fatal("tree `/` filter must activate when tree is focused")
	}
}

func TestClickLauncherSearchClearsStaleTreeFocus(t *testing.T) {
	dir := t.TempDir()
	app := newFullTestApp(t)
	app.width, app.height = 100, 30
	wsOf(app).AgentMgr = agentstate.NewManager()
	app.AgentView = agentnav.New(app.ws.AgentMgr())
	model := filetree.NewFileTreeModel(dir)
	app.Tree = NewTreeState(model, 28)
	app.Tree.Visible = true
	app.tree.screen.SetModel(model)
	app.launcher.screen.SetData(dir, []projectstore.Info{{
		ID: "other", ProjectDir: filepath.Join(t.TempDir(), "other"),
	}})
	app.paintShellFrame()

	app.FocusStack.Clear()
	app.FocusStack.Push(FocusTree)
	rect, ok := app.rootHost.ScreenRect(launcher.NewSessionID)
	if !ok || rect.Empty() {
		t.Fatal("the launcher prompt is not mounted")
	}
	_, _ = app.dispatchMouseClick(tea.MouseClickMsg{
		X: rect.X + 1, Y: rect.Y, Button: tea.MouseLeft,
	})
	if app.FocusStack.Top() == FocusTree {
		t.Fatal("launcher click retained stale tree focus")
	}

	app.dispatchKeyPress(tea.KeyPressMsg{Code: 'w', Text: "w"})
	if got := app.launcher.screen.Prompt(); got != "w" {
		t.Fatalf("launcher prompt=%q want w", got)
	}
	if got := model.Filter(); got != "" {
		t.Fatalf("tree filter received launcher typing: %q", got)
	}
}
