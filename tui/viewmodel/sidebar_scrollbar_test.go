package viewmodel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/filetree"
	"crude/tui/screens/shelltree"
)

// TestSidebarScrollbarDrag drives a real drag on the sidebar tree
// scrollbar through the root host and verifies the tree content scrolls.
func TestSidebarScrollbarDrag(t *testing.T) {
	app := newFullTestApp(t)
	app.width, app.height = 100, 30
	app.renderShellToSurface()

	sb := app.tree.screen
	if sb == nil {
		t.Fatal("sidebar screen missing")
	}
	// Build a deep tree so the sidebar overflows.
	base := t.TempDir()
	for i := range 40 {
		if err := os.MkdirAll(filepath.Join(base, "d"+string(rune('a'+i%26))+string(rune('a'+i/26))), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	model := filetree.NewFileTreeModel(base)
	app.Tree = NewTreeState(model, 20)
	app.tree.screen.SetModel(model)
	tree := sb.TreeControl()
	if tree == nil {
		t.Fatal("tree control missing")
	}
	app.paintShellFrame()
	scroll := tree.Scroll()
	if scroll.MaxOffset() <= 0 {
		t.Fatalf("tree does not overflow (content=%d viewport=%d)", scroll.Content(), scroll.Viewport())
	}

	bar, ok := app.rootHost.ScreenRect(shelltree.ScrollbarID)
	if !ok {
		t.Fatal("sidebar scrollbar rect unknown on root host")
	}
	cx := bar.X + bar.W/2
	top, _ := scroll.ThumbBounds(bar.H)
	cy0 := bar.Y + top

	app.renderShellToSurface()
	before := app.Tree.Model.ScrollOffset()
	initialWidth := app.Tree.Width
	selected := model.SelectedNode()

	app.Update(tea.MouseClickMsg{X: cx, Y: cy0, Button: tea.MouseLeft})
	owner, _, captured := app.rootHost.CapturedPointer()
	if !captured || owner != shelltree.ScrollbarID {
		t.Fatalf("sidebar scrollbar capture owner=%q captured=%v", owner, captured)
	}
	dragY := min(cy0+10, bar.Y+bar.H-1)
	app.Update(tea.MouseMotionMsg{X: cx + 10, Y: dragY, Button: tea.MouseLeft})
	app.Update(tea.MouseReleaseMsg{X: cx + 10, Y: dragY, Button: tea.MouseLeft})

	t.Logf("scroll.Offset=%d before modelOffset=%d after modelOffset=%d",
		scroll.Offset(), before, app.Tree.Model.ScrollOffset())
	if scroll.Offset() == 0 {
		t.Fatal("drag did not move tree ScrollModel")
	}
	if app.Tree.Model.ScrollOffset() == before {
		t.Fatal("ScrollModel moved but FileTreeModel offset did not follow — scrollbar->content direction broken")
	}
	app.paintShellFrame()
	afterDrag := model.ScrollOffset()
	if afterDrag <= 3 || app.Tree.Width != initialWidth {
		t.Fatalf("drag reset or resized tree: offset=%d width=%d", afterDrag, app.Tree.Width)
	}
	first := model.VisibleNodeAt(afterDrag)
	if first == nil || !strings.Contains(rowText(app, bar.Y), first.Name) {
		t.Fatalf("drag did not reveal the expected row: %s", rowText(app, bar.Y))
	}
	app.Update(tea.MouseWheelMsg{X: bar.X - 6, Y: bar.Y + 1, Button: tea.MouseWheelUp})
	app.paintShellFrame()
	if got := model.ScrollOffset(); got != afterDrag-3 || model.SelectedNode() != selected {
		t.Fatalf("wheel after drag: offset %d -> %d, cursor %d; want three rows without changing selection", afterDrag, got, model.CursorIndex())
	}
	app.Update(tea.MouseClickMsg{X: bar.X, Y: bar.Y, Button: tea.MouseLeft})
	app.Update(tea.MouseReleaseMsg{X: bar.X, Y: bar.Y, Button: tea.MouseLeft})
	app.paintShellFrame()
	if model.ScrollOffset() >= afterDrag-3 || app.Tree.Width != initialWidth {
		t.Fatal("track click did not page up")
	}
}
