package ui

import (
	"crude/tui/cell"
	"crude/tui/surface"
)

// A phone shows a request in the session deck as a card: a title, what there
// is to read, then the answers as touch buttons. These are the parts that
// the approval, question and decision cards share.

// CardTitle wraps a card's whole title at width.
func CardTitle(title string, width int) []string { return WrapText(title, max(1, width)) }

// PaintCardTitle paints the lines of CardTitle from (x, y) on bg and returns
// the row after them.
func PaintCardTitle(buf *surface.CellBuffer, x, y int, lines []string, tokens *TokenSet, bg cell.Color) int {
	for _, line := range lines {
		buf.WriteString(x, y, line, tokens.Color(ColorFg), bg, cell.AttrBold)
		y++
	}
	return y
}

// NewCardText is the text of a card in the ink of role. It wraps, scrolls
// when the card is short, and its owner sets its fill.
func NewCardText(id ComponentID, text string, role SemanticColor, tokens *TokenSet) *TextArea {
	area := NewTextArea(id, tokens, true)
	area.SetReadOnly(true)
	area.SetValue(text)
	area.SetCursorFlat(0)
	if role != ColorFg {
		ink := make(map[int]SemanticColor)
		for i := range []rune(area.Value()) {
			ink[i] = role
		}
		area.SetRuneColors(ink)
	}
	return area
}

// TouchBoxText is the place of the text in a rounded touch box at r
// (PaintRoundedRect with FilterSurface): on a phone margin at both sides,
// with a blank row above and below it.
func TouchBoxText(r Rect) Rect {
	return Rect{X: r.X + PhoneMargin, Y: r.Y + 1, W: max(0, r.W-2*PhoneMargin), H: max(0, r.H-2)}
}
