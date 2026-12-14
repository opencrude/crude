package ui

import (
	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
)

// ProgressRing draws an eight-step circular meter in a padded icon's two
// spare cells. Unknown usage leaves the icon and its activity glyph alone.
type ProgressRing struct {
	Known   bool
	Percent int
}

func (r ProgressRing) paint(buf *surface.CellBuffer, x, y, width int, t *TokenSet, bg cell.Color) {
	// The two Braille cells trace a circle clockwise, starting at the top
	// right. Use a muted arc for an empty half, not an absent measurement.
	steps := (min(100, max(0, r.Percent))*8 + 50) / 100
	if r.Percent > 0 {
		steps = max(1, steps)
	}
	if r.Percent < 100 {
		steps = min(7, steps)
	}
	arc := func(col, n int, dots [4]rune) {
		ink := ColorAccent2
		if r.Percent <= 20 {
			ink = ColorWarning
		}
		if n == 0 {
			ink = ColorBorder
			n = 4
		}
		glyph := rune(0x2800)
		for _, dot := range dots[:n] {
			glyph |= dot
		}
		if text := string(glyph); rendering.VisibleWidth(text) == 1 {
			buf.WriteString(col, y, text, t.Color(ink), bg, 0)
		}
	}
	arc(x+width-1, min(4, steps), [4]rune{1, 16, 32, 64})
	arc(x, max(0, steps-4), [4]rune{128, 4, 2, 8})
}
