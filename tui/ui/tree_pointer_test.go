package ui

import (
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/theme"
)

func TestTreePointerUsesOnlyCompletePaintedRows(t *testing.T) {
	th := theme.DefaultDark()
	tree := NewTree("tree", NewTokenSet(th))
	tree.SetPitch(2)
	tree.SetItems([]TreeItem{{ID: "first", Label: "alpha"}, {ID: "second", Label: "beta"}, {ID: "last", Label: "gamma"}})
	h := NewHost(th, tree)
	h.Resize(24, 5)
	b := surface.NewCellBuffer(24, 5)
	h.Paint(b)
	if b.Get(0, 4).Char != ' ' {
		t.Fatal("partial item painted")
	}
	h.Handle(tea.MouseMotionMsg{X: 3, Y: 4})
	if tree.HoverIndex() != -1 {
		t.Error("partial row took hover")
	}
	if r := h.Handle(tea.MouseClickMsg{X: 3, Y: 4, Button: tea.MouseLeft}); r.Action != nil || tree.ActiveID() != "first" {
		t.Errorf("partial row changed selection: %q %+v", tree.ActiveID(), r.Action)
	}
	h.Handle(tea.MouseReleaseMsg{X: 3, Y: 4, Button: tea.MouseLeft})
	tree.Scroll().ScrollTo(1)
	h.Handle(tea.MouseMotionMsg{X: 3, Y: 1})
	if tree.HoverIndex() != 0 {
		t.Errorf("unpainted scroll changed hover to %d", tree.HoverIndex())
	}
	h.Paint(b)
	h.Handle(tea.MouseMotionMsg{X: 3, Y: 1})
	if tree.HoverIndex() != 1 {
		t.Errorf("painted scroll did not move hover to second: %d", tree.HoverIndex())
	}
}
