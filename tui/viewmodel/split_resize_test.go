package viewmodel

import (
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/filetree"
	"crude/tui/screens/activitylist"
	"crude/tui/screens/shelltree"
	"crude/tui/ui"
)

func TestSidebarSplitDividerDragResizesTree(t *testing.T) {
	app := newFullTestApp(t)
	model := filetree.NewFileTreeModel(t.TempDir())
	app.Tree = NewTreeState(model, 30)
	app.Tree.Visible = true
	app.sidebarScreen.SetModel(model)
	app.paintShellFrame()

	start := app.Tree.Width
	if start != 30 {
		t.Fatalf("start width=%d", start)
	}
	divX := app.activityChromeWidth() + start
	if id := app.rootHost.HitTest(divX, 8); id != shelltree.DividerID {
		t.Fatalf("HitTest(%d,8)=%q want %q", divX, id, shelltree.DividerID)
	}

	_, _ = app.dispatchMouseClick(tea.MouseClickMsg{X: divX, Y: 8, Button: tea.MouseLeft})
	if !app.rootHost.HasPointerCapture() {
		t.Fatal("divider click should capture the pointer")
	}
	_, _ = app.dispatchMouseMotion(tea.MouseMotionMsg{X: divX + 8, Y: 8, Button: tea.MouseLeft})
	if app.Tree.Width != start+8 {
		t.Fatalf("after +8 drag width=%d want %d", app.Tree.Width, start+8)
	}
	_, _ = app.dispatchMouseRelease(tea.MouseReleaseMsg{X: divX + 8, Y: 8, Button: tea.MouseLeft})
	if app.rootHost.HasPointerCapture() {
		t.Fatal("release should clear capture")
	}
	if app.Tree.Width != start+8 {
		t.Fatalf("width after release=%d want %d", app.Tree.Width, start+8)
	}
}

func TestSidebarSplitDividerDragClampsToHalfWidth(t *testing.T) {
	app := newFullTestApp(t)
	model := filetree.NewFileTreeModel(t.TempDir())
	app.Tree = NewTreeState(model, 30)
	app.Tree.Visible = true
	app.sidebarScreen.SetModel(model)
	app.paintShellFrame()

	divX := app.activityChromeWidth() + app.Tree.Width
	_, _ = app.dispatchMouseClick(tea.MouseClickMsg{X: divX, Y: 8, Button: tea.MouseLeft})
	_, _ = app.dispatchMouseMotion(tea.MouseMotionMsg{X: 200, Y: 8, Button: tea.MouseLeft})
	want := app.width / 2
	if app.Tree.Width != want {
		t.Fatalf("clamped width=%d want %d", app.Tree.Width, want)
	}
}

func TestSidebarSplitDividerKeepsUnpresentedDragGeometry(t *testing.T) {
	for _, tt := range []struct {
		name string
		id   ui.ComponentID
	}{
		{name: "Files", id: shelltree.DividerID},
		{name: "Agents", id: activitylist.DividerID},
	} {
		t.Run(tt.name, func(t *testing.T) {
			app := newFullTestApp(t)
			model := filetree.NewFileTreeModel(t.TempDir())
			app.Tree = NewTreeState(model, 30)
			app.Tree.Visible = true
			app.sidebarScreen.SetModel(model)
			if tt.id == activitylist.DividerID {
				app.setActivity(activityAgents, true)
			}
			app.paintShellFrame()

			original, ok := app.rootHost.ScreenRect(tt.id)
			if !ok {
				t.Fatal("sidebar divider is not mounted")
			}
			x, y := original.X, original.Y+2
			_, _ = app.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
			if !app.rootHost.HasPointerCapture() {
				t.Fatal("sidebar divider did not capture the pointer")
			}
			move := func(delta int) {
				_, _ = app.Update(tea.MouseMotionMsg{X: x + delta, Y: y, Button: tea.MouseLeft})
			}
			move(9)
			if got := app.Tree.Width; got != 39 {
				t.Fatalf("first motion set width %d, want 39", got)
			}
			// A second event can lay out the hit tree using the previous
			// shell slots before the frame gate presents the new geometry.
			if laidOut, _ := app.rootHost.ScreenRect(tt.id); laidOut != original {
				t.Fatalf("expected the old layout without a new frame: %v, want %v", laidOut, original)
			}
			move(0)
			if got := app.Tree.Width; got != 30 {
				t.Fatalf("reversing to the original column left width %d, want 30", got)
			}
			_, _ = app.Update(tea.MouseReleaseMsg{X: x + 6, Y: y, Button: tea.MouseLeft})
			app.paintShellFrame()
			got, _ := app.rootHost.ScreenRect(tt.id)
			if app.rootHost.HasPointerCapture() || app.Tree.Width != 36 || got.X != x+6 {
				t.Fatalf("final width=%d divider=%v capture=%t", app.Tree.Width, got, app.rootHost.HasPointerCapture())
			}
		})
	}
}
