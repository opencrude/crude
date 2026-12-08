package editor

import (
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/types/insight"
)

func pointerTargetAfterMotion(e *Editor, x, y int) (PointerTarget, bool) {
	e.HandleEvent(tea.MouseMotionMsg{X: x, Y: y, Button: tea.MouseNone})
	return e.PointerTarget()
}

// Expectations are literal visual columns of the painted source, not values
// derived with the projection helpers under test.
func TestPointerTargetIsTheSourceUnderThePointer(t *testing.T) {
	source := "\tvalue := 界name(x)  \nend"
	e := newInlayTestEditor(t, source)
	renderTestInlays(e, 60, 8, false)
	gutter, tab := e.gutterWidth(), e.TabWidth()
	cases := []struct {
		name       string
		x, y       int
		ok         bool
		pos        Position
		start, end int
	}{
		{"identifier", gutter + tab + 1, 0, true, Position{0, tab + 1}, tab, tab + 5},
		{"punctuation is one grapheme", gutter + tab + 6, 0, true, Position{0, tab + 6}, tab + 6, tab + 7},
		{"second cell of a wide identifier", gutter + tab + 10, 0, true, Position{0, tab + 9}, tab + 9, tab + 15},
		{"tab indentation", gutter + 1, 0, false, Position{}, 0, 0},
		{"trailing space", gutter + tab + 19, 0, false, Position{}, 0, 0},
		{"past the end of the line", gutter + tab + 30, 0, false, Position{}, 0, 0},
		{"gutter", gutter - 1, 0, false, Position{}, 0, 0},
		{"below the last line", gutter, 4, false, Position{}, 0, 0},
	}
	for _, c := range cases {
		target, ok := pointerTargetAfterMotion(e, c.x, c.y)
		if ok != c.ok || ok && (target.Pos != c.pos || target.Start != c.start || target.End != c.end) {
			t.Fatalf("%s: target %+v %t, want %+v [%d,%d) %t", c.name, target, ok, c.pos, c.start, c.end, c.ok)
		}
	}

	// A drag is a selection gesture, not a resting pointer.
	pointerTargetAfterMotion(e, gutter+tab+1, 0)
	e.HandleEvent(tea.MouseClickMsg{X: gutter + tab + 1, Y: 0, Button: tea.MouseLeft})
	e.HandleEvent(tea.MouseMotionMsg{X: gutter + tab + 3, Y: 0, Button: tea.MouseLeft})
	if _, ok := e.PointerTarget(); ok {
		t.Fatal("dragging kept a pointer target")
	}
	e.HandleEvent(tea.MouseReleaseMsg{X: gutter + tab + 3, Y: 0, Button: tea.MouseLeft})
	e.ClearSelection()
	pointerTargetAfterMotion(e, gutter+tab+1, 0)
	e.ClearPointerTarget()
	if _, ok := e.PointerTarget(); ok {
		t.Fatal("ClearPointerTarget kept the target")
	}
}

func TestPointerTargetSkipsInlayHintsAndFollowsWrappedRows(t *testing.T) {
	e := newInlayTestEditor(t, "ab := 1\n")
	installTestInlays(t, e, insight.LSPInlayHint{Index: 0, SourceByte: 2, Position: insight.LSPInlayPosition{Character: 2}, Label: ":T"})
	renderTestInlays(e, 60, 8, false)
	gutter := e.gutterWidth()
	if target, ok := pointerTargetAfterMotion(e, gutter+1, 0); !ok || target.Start != 0 || target.End != 2 {
		t.Fatalf("source before the hint: %+v %t", target, ok)
	}
	if _, ok := pointerTargetAfterMotion(e, gutter+3, 0); ok {
		t.Fatal("an inlay hint is a source target")
	}

	w := loadEditorText(t, "wrap.txt", "abcdefghijklmno\nend")
	w.SetPresentation(wrapSettings(4))
	width := w.GutterWidth() + 11
	paintWrapped(t, w, width, 10)
	x := w.GutterWidth()
	if target, ok := pointerTargetAfterMotion(w, x+1, 1); !ok || target.Pos != (Position{0, 10}) || target.Start != 0 || target.End != 15 {
		t.Fatalf("continuation row: %+v %t", target, ok)
	}
	if _, ok := pointerTargetAfterMotion(w, x+9, 0); ok {
		t.Fatal("the wrap continuation cell is a source target")
	}
}
