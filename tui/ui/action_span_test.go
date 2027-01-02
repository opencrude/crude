package ui

import (
	tea "charm.land/bubbletea/v2"
	"crude/tui/surface"
	"crude/tui/theme"
	"strings"
	"testing"
)

func TestCommandChipKeepsItsLabelAndTarget(t *testing.T) {
	for _, icons := range []bool{false, true} {
		th := theme.DefaultDark()
		th.Tree.Config.UseNerdFont = &icons
		tokens := NewTokenSet(th)
		var spans ActionSpans
		spans.Begin("chat", tokens)
		spans.Place(LayoutContext{}, Rect{W: 6, H: 1}, "Stop", "chat.stop", "agent-1", ChipSpan(ColorError, "Stop agent"))
		spans.End()
		chip := spans.Children()[0]
		buf := surface.NewCellBuffer(6, 1)
		chip.Paint(buf, 0, 0, PaintContext{})
		idle := buf.Get(1, 0)
		if !strings.Contains(formRowText(buf, 0), "Stop") || idle.FG.Equal(tokens.Color(ColorError)) || idle.BG.Equal(tokens.Color(ColorBg)) {
			t.Fatalf("idle chip: %+v %q", idle, formRowText(buf, 0))
		}
		chip.Paint(buf, 0, 0, PaintContext{Hovered: true})
		hover := buf.Get(1, 0)
		if idle.FG.Equal(hover.FG) && idle.BG.Equal(hover.BG) {
			t.Fatal("hover has no feedback")
		}
		for _, ev := range []Event{{Kind: EventKey, Key: tea.KeyPressMsg{Code: tea.KeyEnter}}, {Kind: EventMouseClick, MouseClick: tea.MouseClickMsg{Button: tea.MouseLeft}}} {
			result := chip.Handle(EventContext{}, ev)
			if result.Action == nil || result.Action.ID != "chat.stop" || result.Action.Payload != "agent-1" {
				t.Fatalf("action=%+v", result.Action)
			}
		}
	}
}
