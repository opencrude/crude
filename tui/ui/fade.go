package ui

import (
	"crude/tui/bidi"
	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
)

// fadeParts is how much of the fill the last characters of a cut title take, the
// last one first.
var fadeParts = [...]float32{.8, .6, .35}

// WriteTitle writes text in width columns at x, y and returns the column after
// it. A longer text fades into fill at its end. Without full colors, and for text
// that reads from the right, it ends with an ellipsis.
func WriteTitle(buf *surface.CellBuffer, x, y, width int, text string, ink, fill cell.Color, attr cell.Attrs, tokens *TokenSet) int {
	if rendering.VisibleWidth(text) <= width {
		return buf.WriteString(x, y, text, ink, fill, attr)
	}
	if !tokens.Chips() || width < 8 || ink.Type != cell.ColorTrueColor || fill.Type != cell.ColorTrueColor || bidi.NeedsLayout(text) {
		return buf.WriteString(x, y, rendering.TruncateVisual(text, max(1, width), "…"), ink, fill, attr)
	}
	end := buf.WriteString(x, y, rendering.TruncateVisual(text, width, ""), ink, fill, attr)
	if y < 0 || y >= buf.Height() {
		return end
	}
	row := buf.Row(y)
	part := 0
	for at := end - 1; at >= max(0, x) && part < len(fadeParts); at-- {
		if at >= len(row) {
			continue
		}
		// All columns of one character take one color.
		row[at].FG = ink.Blend(fill, fadeParts[part])
		if row[at].Width != 0 {
			part++
		}
	}
	return end
}
