package panelchrome

import (
	tea "charm.land/bubbletea/v2"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"fmt"
	"testing"
)

func TestViewerStripUsesOneDisclosureAndOverflow(t *testing.T) {
	tokens := ui.NewTokenSet(theme.DefaultDark())
	var strip ViewerStrip
	var buttons []ViewerTool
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
	res := strip.more.Handle(ui.EventContext{}, click)
	if res.Action == nil || res.Action.ID != MoreTools || res.Action.Payload != &strip || len(strip.hidden) != 11 || strip.hidden[10].ID() != buttons[14].ID() {
		t.Fatal("last action unreachable")
	}
	for _, button := range strip.Children()[1:] {
		if button.Bounds().H < 2 {
			t.Fatal("crowded rail", button.Bounds())
		}
	}
	if strip.NextFocus(buttons[3].ID(), "pane", false) != strip.more.ID() || strip.NextFocus(strip.more.ID(), "pane", false) != "pane" || strip.NextFocus("pane", "pane", true) != strip.more.ID() {
		t.Fatal("focus left the visible rail")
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
