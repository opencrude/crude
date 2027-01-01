package ui

import (
	"strings"
	"testing"

	"crude/tui/surface"
	"crude/tui/theme"
)

// A level is a line in the cells of its numbers. The pointer brings the numbers
// back into the same cells, and a new level is reached in steps.
func TestLevelTakesThePlaceOfItsNumbers(t *testing.T) {
	tokens := NewTokenSet(theme.DefaultDark())
	var strip ActionSpans
	const label = "99.5k/200.0k 50%"
	paint := func(level float32, hovered bool, frame int) *surface.CellBuffer {
		strip.Begin("strip", tokens)
		strip.Place(LayoutContext{}, Rect{W: len(label), H: 1}, label, "usage", "", SpanStyle{Ink: ColorMuted, Level: Level{Cells: 12, Full: level, Fresh: .1, Ink: ColorMuted}})
		strip.End()
		buf := surface.NewCellBuffer(len(label), 1)
		strip.Children()[0].Paint(buf, 0, 0, PaintContext{Hovered: hovered, Frame: frame})
		return buf
	}
	text := func(buf *surface.CellBuffer) string {
		var b strings.Builder
		for x := range buf.Width() {
			b.WriteRune(buf.Get(x, 0).Char)
		}
		return b.String()
	}
	line := tokens.Glyphs().ProgressBar
	buf := paint(.5, false, 1000)
	if got := text(buf); got != strings.Repeat(line, 12)+" 50%" {
		t.Fatalf("at rest: %q", got)
	}
	used, fresh, track := buf.Get(0, 0).FG, buf.Get(5, 0).FG, buf.Get(11, 0).FG
	if used != tokens.Color(ColorMuted) || fresh != tokens.Color(ColorAccent) || track != tokens.Color(ColorBorder) {
		t.Fatalf("used %v, new %v, free %v", used, fresh, track)
	}
	if got := text(paint(.5, true, 1000)); got != label {
		t.Fatalf("under the pointer: %q", got)
	}
	if strip.Moving(1000) {
		t.Fatal("a level that did not change moves")
	}
	if buf = paint(.1, false, 2000); buf.Get(4, 0).FG == track || !strip.Moving(2001) {
		t.Fatal("the level jumps to its new place")
	}
	if buf = paint(.1, false, 2000+levelMillis); buf.Get(4, 0).FG != track || strip.Moving(2000+levelMillis) {
		t.Fatal("the level does not reach its new place")
	}
}
