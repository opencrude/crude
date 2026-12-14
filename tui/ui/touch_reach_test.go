package ui

import (
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/theme"
)

// reachPanel holds two buttons with empty space around and between them.
type reachPanel struct {
	Base
	first, second *Button
}

func (p *reachPanel) Children() []Component { return []Component{p.first, p.second} }
func (p *reachPanel) Measure(_ LayoutContext, cs Constraints) Size {
	return cs.ClampSize(Size{W: cs.MaxW, H: cs.MaxH})
}
func (p *reachPanel) Layout(ctx LayoutContext, r Rect) {
	p.SetBounds(r)
	p.first.Layout(ctx, Rect{X: 2, Y: 1, W: 6, H: 1})
	p.second.Layout(ctx, Rect{X: 14, Y: 1, W: 6, H: 1})
}
func (p *reachPanel) Paint(*surface.CellBuffer, int, int, PaintContext) {}
func (p *reachPanel) Handle(EventContext, Event) EventResult            { return EventResult{} }
func (p *reachPanel) Semantics() Semantics                              { return Semantics{Role: RoleGroup} }

// A finger covers more than one cell. A press in the empty space just beside
// or below a button reaches it; a press far from every button, or any press
// from a mouse, keeps its exact target.
func TestTouchPressReachesTheNearestControl(t *testing.T) {
	panel := &reachPanel{Base: NewBase("panel"), first: NewButton("panel/first", "First", "first"), second: NewButton("panel/second", "Second", "second")}
	host := NewHost(theme.DefaultDark(), panel)
	host.Resize(24, 4)
	host.Paint(surface.NewCellBuffer(24, 4))
	press := func(x, y int) string {
		result := host.Handle(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
		if result.Action == nil {
			return ""
		}
		return result.Action.ID
	}
	for _, tc := range []struct {
		x, y int
		want string
	}{
		{9, 1, ""}, // a mouse is exact
		{4, 1, "first"},
	} {
		if got := press(tc.x, tc.y); got != tc.want {
			t.Fatalf("mouse press at %d,%d reached %q, want %q", tc.x, tc.y, got, tc.want)
		}
	}
	host.SetCoarsePointer(true)
	host.Paint(surface.NewCellBuffer(24, 4))
	for _, tc := range []struct {
		x, y int
		want string
	}{
		{9, 1, "first"},   // just beside the first button
		{0, 1, "first"},   // before it
		{4, 2, "first"},   // the row below
		{12, 1, "second"}, // nearer the second button
		{11, 1, ""},       // too far from both
		{4, 3, ""},        // two rows below
		{16, 1, "second"}, // on the button itself
	} {
		if got := press(tc.x, tc.y); got != tc.want {
			t.Fatalf("touch press at %d,%d reached %q, want %q", tc.x, tc.y, got, tc.want)
		}
	}
	panel.second.SetDisabled(true)
	if got := press(12, 1); got != "" {
		t.Fatalf("touch press reached a disabled button: %q", got)
	}
}
