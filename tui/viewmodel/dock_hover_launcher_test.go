package viewmodel

import (
	"strings"
	"testing"

	"crude/tui/agentnav"
	"crude/workspace/agentstate"

	tea "charm.land/bubbletea/v2"

	"crude/tui/editor"
	"crude/tui/screens/termdock"
)

// Pointer motion over the dock reaches its controls in every shell state.
// The launcher used to drop motion outside its own body and the tree, so dock
// header buttons and panel rows never showed hover there.
func TestDockReceivesPointerMotionOverLauncher(t *testing.T) {
	app := newFullTestApp(t)
	app.width, app.height = 110, 34
	app.chat.areaHeight = 20
	app.editor.buffers = editor.NewBufferManager()
	app.EditorState = NewEditorState()
	wsOf(app).AgentMgr = agentstate.NewManager()
	app.AgentView = agentnav.New(app.ws.AgentMgr())
	app.launcher.screen.SetData(t.TempDir(), nil)
	app.toggleWorkspacePanel(termdock.PanelWorkspace)
	app.paintShellFrame()
	if !app.launcherHostVisible() || !app.terminals.dock.IsOpen() {
		t.Fatal("precondition: launcher and dock visible")
	}
	dock, ok := app.rootHost.ScreenRect(termdock.ScreenID)
	if !ok || dock.Empty() {
		t.Fatal("dock not mounted")
	}
	_, _ = app.Update(tea.MouseMotionMsg{X: dock.X + dock.W/2, Y: dock.Y + dock.H - 2})
	if hovered := string(app.rootHost.Hovered()); !strings.HasPrefix(hovered, string(termdock.ScreenID)) && !strings.HasPrefix(hovered, "status-overview") {
		t.Fatalf("motion over the dock hovered %q", hovered)
	}
}
