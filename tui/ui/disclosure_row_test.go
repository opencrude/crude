package ui

import (
	"strings"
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
		if state == StateFocused && buf.Get(1, 0).FG != tokens.Color(ColorAccent) {
			t.Fatal("focused heading needs a visible ink change")
		}
	}
}

// A header spends no column on its mark: the title starts at the inset,
// where the content it opens starts, and the chevron ends the row after
// the count. It points down while closed and up while open.
func TestAccordionHeaderStartsFlushAndEndsWithItsChevron(t *testing.T) {
	for _, nerd := range []bool{false, true} {
		th := theme.DefaultDark()
		th.Tree.Config.UseNerdFont = new(nerd)
		tokens := NewTokenSet(th)
		for _, open := range []bool{false, true} {
			row := DisclosureRow{W: 32, H: 1, Inset: 1, Label: "Previous agents", Count: 90, Expanded: open}
			buf := surface.NewCellBuffer(row.W, 1)
			row.Paint(buf, 0, 0, tokens, StateDefault)
			line := rowText(buf, 0)
			want := AccordionChevron(tokens, open)
			if !strings.HasPrefix(line, " Previous agents ─") || !strings.HasSuffix(line, " 90 "+want+" ") {
				t.Fatalf("nerd=%v open=%v header %q", nerd, open, line)
			}
			if open == false && want == AccordionChevron(tokens, true) {
				t.Fatal("open and closed headers look the same")
			}
		}
	}
	// A narrow header keeps its title before the count.
	tokens := NewTokenSet(theme.DefaultDark())
	row := DisclosureRow{W: 9, H: 1, Inset: 1, Label: "Connections", Count: 12}
	buf := surface.NewCellBuffer(row.W, 1)
	row.Paint(buf, 0, 0, tokens, StateDefault)
	if line := rowText(buf, 0); !strings.HasPrefix(line, " Conn") || !strings.Contains(line, "▾") {
		t.Fatalf("narrow header %q", line)
	}
}
