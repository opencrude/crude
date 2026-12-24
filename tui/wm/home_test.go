package wm

import "testing"

func placeOf(fw *FloatingWindow) [4]int {
	x, y := fw.Position()
	w, h := fw.Size()
	return [4]int{x, y, w, h}
}

// A dialog in the middle stays in the middle of a smaller screen, and comes
// back to its own place and size when the screen grows again.
func TestDialogKeepsItsPlaceThroughScreenSizes(t *testing.T) {
	mgr := NewWindowManager()
	mgr.ConstrainViewport(160, 40)
	dialog := NewFloatingWindow("dialog", "", testWidget{}, 60, 20, WithModal(true), WithMinSize(40, 10))
	CenterOnScreen(dialog, 160, 40)
	mgr.AddWindow(dialog)
	home := placeOf(dialog)
	for _, step := range []struct {
		screen [2]int
		want   [4]int
	}{
		{[2]int{100, 30}, [4]int{20, 5, 60, 20}},
		{[2]int{30, 8}, [4]int{0, 0, 30, 8}},
		{[2]int{1, 1}, [4]int{0, 0, 1, 1}},
		{[2]int{200, 60}, [4]int{70, 20, 60, 20}},
		{[2]int{160, 40}, home},
	} {
		mgr.ConstrainViewport(step.screen[0], step.screen[1])
		if got := placeOf(dialog); got != step.want {
			t.Fatalf("on %v the dialog is at %v, want %v", step.screen, got, step.want)
		}
	}
}

// A window that the person moved on the small screen belongs there.
func TestMovedWindowGetsANewHome(t *testing.T) {
	mgr := NewWindowManager()
	mgr.ConstrainViewport(160, 40)
	pane := NewFloatingWindow("pane", "", testWidget{}, 50, 20, WithViewportFit(true))
	pane.SetPosition(100, 10)
	mgr.AddWindow(pane)
	mgr.ConstrainViewport(80, 40)
	if got := placeOf(pane); got != [4]int{30, 10, 50, 20} {
		t.Fatalf("the pane is at %v", got)
	}
	mgr.ConstrainViewport(160, 40)
	if got := placeOf(pane); got != [4]int{100, 10, 50, 20} {
		t.Fatalf("the pane did not go back: %v", got)
	}
	mgr.ConstrainViewport(80, 40)
	pane.ApplyMove(-10, 0)
	mgr.ConstrainViewport(160, 40)
	if got := placeOf(pane); got != [4]int{20, 10, 50, 20} {
		t.Fatalf("the pane left the place that the person gave it: %v", got)
	}
}

// A pinned sheet ignores the limits of its window, and the window gets its
// place, its limits and its handles back.
func TestUnpinTakesASheetHome(t *testing.T) {
	mgr := NewWindowManager()
	mgr.ConstrainViewport(160, 40)
	dialog := NewFloatingWindow("dialog", "", testWidget{}, 60, 20, WithModal(true), WithMinSize(50, 10), WithMaxSize(80, 30))
	CenterOnScreen(dialog, 160, 40)
	mgr.AddWindow(dialog)
	home := placeOf(dialog)
	dialog.Pin(0, 20, 44, 26, 160, 40)
	if got := placeOf(dialog); got != [4]int{0, 20, 44, 26} || dialog.Movable() || dialog.Resizable() {
		t.Fatalf("the sheet is at %v, movable %v, resizable %v", got, dialog.Movable(), dialog.Resizable())
	}
	mgr.ConstrainViewport(44, 46)
	if got := placeOf(dialog); got != [4]int{0, 20, 44, 26} {
		t.Fatalf("the window manager moved a pinned sheet to %v", got)
	}
	dialog.Unpin(160, 40)
	if got := placeOf(dialog); got != home || !dialog.Movable() || !dialog.Resizable() {
		t.Fatalf("the window is at %v, want %v", got, home)
	}
}
