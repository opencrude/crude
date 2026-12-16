package panelchrome

import (
	tea "charm.land/bubbletea/v2"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"fmt"
	"testing"
)

func TestViewerStripUsesOneDisclosureAndPages(t *testing.T) {
	tokens := ui.NewTokenSet(theme.DefaultDark())
	var strip ViewerStrip
	var buttons []ui.Component
	for i := range 15 {
		b := NewViewerButton(ui.ComponentID(fmt.Sprint("b", i)), "pane", "act", "Zoom in", "+", "\uf00e", "+")
		b.SetTokens(tokens)
		buttons = append(buttons, b)
	}
	layout := func() ui.Rect {
		return strip.Layout(ui.LayoutContext{}, "pane", tokens, ui.Rect{X: 2, Y: 1, W: 34, H: 10}, buttons)
	}
	body := layout()
	if body != (ui.Rect{X: 7, Y: 1, W: 29, H: 10}) {
		t.Fatal(body)
	}
	buf := surface.NewCellBuffer(38, 13)
	for _, b := range strip.Children() {
		b.Paint(buf, 0, 0, ui.PaintContext{})
	}
	if buf.Get(6, 1).Char != '◂' || buf.Get(6, 2).Char != '│' || buf.Get(2, 1).Char == '[' {
		t.Fatal("expected one disclosure and bare icons")
	}
	click := ui.MouseClickEvent(tea.MouseClickMsg{Button: tea.MouseLeft})
	strip.more.Handle(ui.EventContext{}, click)
	layout()
	if buttons[14].Bounds().Empty() || !buttons[0].Bounds().Empty() {
		t.Fatal("last action unreachable")
	}
	strip.divider.Handle(ui.EventContext{}, click)
	if layout().W != 33 || len(strip.Children()) != 1 {
		t.Fatal("strip did not collapse")
	}
	strip.divider.Handle(ui.EventContext{}, click)
	if layout() != body {
		t.Fatal("strip did not reopen")
	}
}
