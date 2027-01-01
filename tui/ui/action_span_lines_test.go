package ui

import (
	"testing"

	"crude/tui/surface"
	"crude/tui/theme"
)

// Without colors a closed footer button has no fill, so round ends would stand
// alone as white half circles. An open pill must also be square.
func TestPillsWithoutColorsHaveNoLooseEnds(t *testing.T) {
	th := *theme.DefaultDark()
	th.Shapes = theme.RasterCurves
	th.Tree.Config.ShowIcons, th.Tree.Config.UseNerdFont = true, new(true)
	for _, test := range []struct{ lines, active, round bool }{
		{false, false, true}, {true, false, false}, {true, true, false},
	} {
		th.Lines = test.lines
		var spans ActionSpans
		spans.Begin("footer", NewTokenSet(&th))
		spans.Place(LayoutContext{}, Rect{W: 10, H: 1}, "Git", "git.open", "", SpanStyle{Pill: true, Active: test.active, PadLeft: 2})
		spans.End()
		buf := surface.NewCellBuffer(10, 1)
		spans.Children()[0].Paint(buf, 0, 0, PaintContext{})
		if got := buf.Get(0, 0).Char == dropLeft; got != test.round {
			t.Errorf("lines %t, open %t: round end %t", test.lines, test.active, got)
		}
	}
}
