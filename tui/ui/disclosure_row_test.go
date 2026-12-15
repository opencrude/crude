package ui

import (
	"testing"

	"crude/tui/surface"
	"crude/tui/theme"
)

func TestDisclosureKeepsSurfaceOnFocusAndHover(t *testing.T) {
	tokens := NewTokenSet(theme.DefaultDark())
	row := DisclosureRow{W: 40, H: 1, Inset: 1, Label: "Current agents", Count: 3}
	buf := surface.NewCellBuffer(row.W, 1)
	for _, state := range []ControlState{StateDefault, StateFocused, StateHovered} {
		row.Paint(buf, 0, 0, tokens, state)
		for x := range row.W {
			if buf.Get(x, 0).BG != tokens.Color(ColorBg) {
				t.Fatalf("state %v added a background at %d", state, x)
			}
		}
		if state == StateFocused && buf.Get(3, 0).FG != tokens.Color(ColorAccent) {
			t.Fatal("focused heading needs a visible ink change")
		}
	}
}
