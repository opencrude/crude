package ui

import (
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/theme"
)

func TestSplitModel_ResolveFractionAndAbsolute(t *testing.T) {
	m := NewSplitModel(Horizontal)
	first, div, second := m.Resolve(10)
	if first != 5 || div != 1 || second != 4 {
		t.Fatalf("fraction 0.5: first=%d div=%d second=%d", first, div, second)
	}
	m.SetFirstSize(7)
	first, div, second = m.Resolve(10)
	if first != 7 || div != 1 || second != 2 {
		t.Fatalf("abs 7: first=%d div=%d second=%d", first, div, second)
	}
	m.SetFirstSize(100)
	first, _, _ = m.Resolve(10)
	if first != 9 {
		t.Fatalf("clamped first=%d", first)
	}
}

func TestSplitModel_MinSizes(t *testing.T) {
	m := NewSplitModel(Horizontal)
	m.SetMinSizes(3, 4)
	m.SetFirstSize(1)
	first, _, second := m.Resolve(10)
	if first != 3 || second != 6 {
		t.Fatalf("min first: first=%d second=%d", first, second)
	}
	m.SetFirstSize(9)
	first, _, second = m.Resolve(10)
	if first != 5 || second != 4 {
		t.Fatalf("min second: first=%d second=%d", first, second)
	}
}

func TestSplitModel_DragDelta(t *testing.T) {
	first := newTestBox("first", 1, 1, 'a')
	pane := NewSplitPane("split", Horizontal, first, nil)
	pane.SetMinSizes(2, 0)
	pane.Model().SetMaxFirst(12)
	host := NewHost(theme.DefaultDark(), pane)
	host.Resize(16, 5)
	host.Handle(tea.MouseClickMsg{X: 8, Y: 2, Button: tea.MouseLeft})
	host.Handle(tea.MouseMotionMsg{X: 15, Y: 2, Button: tea.MouseLeft})
	host.Layout()
	if first.Bounds().W != 12 {
		t.Fatalf("drag must stop at maximum: %v", first.Bounds())
	}
	still := host.Handle(tea.MouseMotionMsg{X: 14, Y: 2, Button: tea.MouseLeft})
	if still.Invalidate != 0 || still.Action != nil {
		t.Fatalf("drag at the limit repeated a resize: %+v", still)
	}
	host.Handle(tea.MouseReleaseMsg{X: 0, Y: 2, Button: tea.MouseLeft})
	host.Layout()
	if first.Bounds().W != 2 || pane.Model().Dragging() {
		t.Fatalf("release must stop at minimum and end the drag: %v", first.Bounds())
	}
}

func TestSplitDivider_ClickBesideCollapseGlyphDrags(t *testing.T) {
	first := newTestBox("first", 1, 1, 'a')
	pane := NewSplitPane("split", Horizontal, first, nil)
	pane.SetDividerSize(3)
	pane.Model().SetCollapsible(true)
	host := NewHost(theme.DefaultDark(), pane)
	host.Resize(24, 5)
	// Only the center cell carries the collapse glyph, at X=13.
	host.Handle(tea.MouseClickMsg{X: 12, Y: 0, Button: tea.MouseLeft})
	host.Handle(tea.MouseReleaseMsg{X: 15, Y: 0, Button: tea.MouseLeft})
	host.Layout()
	if first.Bounds().W != 15 || pane.Model().Collapsed() != SplitNone {
		t.Fatalf("blank part of the handle collapsed a pane instead of resizing: %v", first.Bounds())
	}
	host.Handle(tea.MouseClickMsg{X: 16, Y: 0, Button: tea.MouseLeft})
	host.Handle(tea.MouseReleaseMsg{X: 16, Y: 0, Button: tea.MouseLeft})
	host.Layout()
	if first.Bounds().W != 0 || pane.Model().Collapsed() != SplitFirst {
		t.Fatal("the collapse glyph no longer works")
	}
}

func TestSplitPane_DragResizesFirstPane(t *testing.T) {
	th := theme.DefaultDark()
	a := newTestBox("a", 1, 1, 'a')
	b := newTestBox("b", 1, 1, 'b')
	s := NewSplitPane("s", Horizontal, a, b)
	s.SetMinSizes(2, 2)
	host := NewHost(th, s)
	host.Resize(20, 5)
	host.Layout()
	if a.Bounds().W != 10 {
		t.Fatalf("precondition first W=%d", a.Bounds().W)
	}
	div := s.Divider()
	if div == nil {
		t.Fatal("missing divider")
	}
	dr := div.Bounds()
	clickX := dr.X
	res := host.Handle(tea.MouseClickMsg{X: clickX, Y: 1, Button: tea.MouseLeft})
	if !res.Handled || !host.HasPointerCapture() {
		t.Fatalf("click divider: handled=%v capture=%v", res.Handled, host.HasPointerCapture())
	}
	res = host.Handle(tea.MouseMotionMsg{X: clickX + 4, Y: 1, Button: tea.MouseLeft})
	if !res.Handled {
		t.Fatal("motion should be handled while captured")
	}
	host.Layout()
	if a.Bounds().W != 14 {
		t.Fatalf("after +4 drag first W=%d want 14", a.Bounds().W)
	}
	if b.Bounds().X != 15 {
		t.Fatalf("second X=%d want 15", b.Bounds().X)
	}
	host.Handle(tea.MouseReleaseMsg{X: clickX + 4, Y: 1, Button: tea.MouseLeft})
	if host.HasPointerCapture() {
		t.Fatal("release should clear capture")
	}
}

func TestSplitPane_VerticalDrag(t *testing.T) {
	th := theme.DefaultDark()
	a := newTestBox("a", 1, 1, 'a')
	b := newTestBox("b", 1, 1, 'b')
	s := NewSplitPane("s", Vertical, a, b)
	s.SetMinSizes(2, 2)
	host := NewHost(th, s)
	host.Resize(8, 20)
	host.Layout()
	div := s.Divider()
	clickY := div.Bounds().Y
	host.Handle(tea.MouseClickMsg{X: 1, Y: clickY, Button: tea.MouseLeft})
	host.Handle(tea.MouseMotionMsg{X: 1, Y: clickY - 3, Button: tea.MouseLeft})
	host.Layout()
	if a.Bounds().H != 7 {
		t.Fatalf("after -3 drag first H=%d want 7", a.Bounds().H)
	}
}

func TestSplitPane_ReleaseCommitsClampedDistance(t *testing.T) {
	first := newTestBox("first", 1, 1, 'a')
	second := newTestBox("second", 1, 1, 'b')
	pane := NewSplitPane("split", Horizontal, first, second)
	pane.SetMinSizes(3, 5)
	host := NewHost(theme.DefaultDark(), pane)
	host.Resize(20, 6)
	host.Layout()
	host.Handle(tea.MouseClickMsg{X: 10, Y: 3, Button: tea.MouseLeft})
	result := host.Handle(tea.MouseReleaseMsg{X: 30, Y: 8, Button: tea.MouseLeft})
	host.Layout()
	if first.Bounds().W != 14 || second.Bounds().W != 5 || host.HasPointerCapture() {
		t.Fatalf("release outside did not resize both panes: %v %v", first.Bounds(), second.Bounds())
	}
	if result.Action == nil || result.Action.Payload != (SplitResize{ID: pane.Divider().ID(), First: 14}) {
		t.Fatalf("resize did not report the effective position: %+v", result.Action)
	}
	host.Resize(32, 6)
	host.Layout()
	if first.Bounds().W != 14 {
		t.Fatalf("growing the host exposed an out-of-bounds saved drag: %v", first.Bounds())
	}
}

func TestSplitDivider_PaintsCenteredGlyph(t *testing.T) {
	th := theme.DefaultDark()
	th.Glyphs.BorderV = "!"
	a := newTestBox("a", 1, 1, 'a')
	b := newTestBox("b", 1, 1, 'b')
	s := NewSplitPane("s", Horizontal, a, b)
	s.SetTokens(NewTokenSet(th))
	host := NewHost(th, s)
	host.Resize(10, 3)
	buf := surface.NewCellBuffer(10, 3)
	host.Paint(buf)
	for y := 0; y < 3; y++ {
		if c := buf.Get(5, y).Char; c != '!' {
			t.Fatalf("divider col 5 row %d char=%q want '!'", y, string(c))
		}
	}
}

func TestSplitDivider_FixedModePaintsButDoesNotOfferResize(t *testing.T) {
	th := theme.DefaultDark()
	th.Glyphs.BorderV = "!"
	first := newTestBox("first", 1, 1, 'a')
	pane := NewSplitPane("split", Horizontal, first, nil)
	pane.SetTokens(NewTokenSet(th))
	pane.Model().SetCollapsible(true)
	divider := pane.Divider()
	divider.SetResizable(false)
	host := NewHost(th, pane)
	host.Resize(20, 6)
	buf := surface.NewCellBuffer(20, 6)
	host.Handle(tea.MouseMotionMsg{X: 10, Y: 0})
	host.Paint(buf)
	if buf.Get(10, 0).Char != '!' || host.HitTest(10, 0) != pane.ID() {
		t.Fatal("fixed mode must paint the themed glyph, without collapse or hit testing")
	}
	host.Handle(tea.MouseClickMsg{X: 10, Y: 3, Button: tea.MouseLeft})
	if host.HasPointerCapture() {
		t.Fatal("fixed mode captured a drag")
	}
	host.Handle(tea.MouseReleaseMsg{X: 15, Y: 3, Button: tea.MouseLeft})
	host.Focus(divider.ID())
	host.Handle(tea.KeyPressMsg{Code: tea.KeyRight})
	op := ControlOperation{Verb: "resize", Offset: 14}
	if _, err := host.DescribeControl(divider.ID(), op); err == nil || len(divider.ControlActions()) != 0 {
		t.Fatal("fixed mode offered a resize operation")
	}
	if _, err := divider.HandleControl(EventContext{}, op); err == nil {
		t.Fatal("fixed mode accepted a resize operation")
	}
	host.Layout()
	if first.Bounds().W != 10 {
		t.Fatalf("fixed mode changed the pane width: %v", first.Bounds())
	}
}

func TestSplitPane_KeyboardNudge(t *testing.T) {
	th := theme.DefaultDark()
	a := newTestBox("a", 1, 1, 'a')
	b := newTestBox("b", 1, 1, 'b')
	s := NewSplitPane("s", Horizontal, a, b)
	s.SetMinSizes(2, 2)
	host := NewHost(th, s)
	host.Resize(20, 4)
	host.Layout()
	host.Focus(s.Divider().ID())
	res := host.Handle(tea.KeyPressMsg{Code: tea.KeyRight})
	if !res.Handled {
		t.Fatal("Right should nudge the focused divider")
	}
	host.Layout()
	if a.Bounds().W != 11 {
		t.Fatalf("nudge Right first W=%d want 11", a.Bounds().W)
	}
}
