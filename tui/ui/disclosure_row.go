package ui

import (
	"strconv"
	"strings"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
)

// DisclosureMarkWidth reserves one cell for the disclosure and one for space.
const DisclosureMarkWidth = 2

// DisclosureMark is a compact tree disclosure in a projected row.
type DisclosureMark struct {
	Rect
	Expanded bool
	Loading  bool
}

// Paint draws the mark with the row ink or the shared hover treatment.
func (d DisclosureMark) Paint(buf *surface.CellBuffer, ox, oy int, tokens *TokenSet, fg, bg cell.Color, state ControlState) {
	if d.W < DisclosureMarkWidth || d.H < 1 {
		return
	}
	g := DefaultGlyphsFromTokens(tokens)
	glyph := FirstRune(g.TreeCollapsed, '▸')
	if d.Expanded {
		glyph = FirstRune(g.TreeExpanded, '▾')
	}
	if d.Loading {
		glyph = '…'
	}
	if state == StateHovered {
		fg, bg = tokens.Color(ColorAccent), tokens.Color(ColorHover)
	}
	buf.WriteString(ox+d.X, oy+d.Y, string(glyph)+" ", fg, bg, 0)
}

// DisclosureRow is a one-row control in a virtual group. It owns the
// chevron, title, rule and count, while the collection owns expansion.
type DisclosureRow struct {
	Rect
	Label    string
	Expanded bool
	Count    int
}

// Paint draws the disclosure inside the same bounds used by the collection
// for pointing and keyboard selection.
func (d DisclosureRow) Paint(buf *surface.CellBuffer, ox, oy int, tokens *TokenSet, state ControlState) {
	if d.Empty() {
		return
	}
	x, y := ox+d.X, oy+d.Y
	fg, bg := tokens.Color(ColorFg), tokens.Color(ColorBg)
	muted, quiet := tokens.Color(ColorMuted), tokens.Color(ColorBorder)
	switch state {
	case StateFocused:
		fg, bg = tokens.TreeCursorFg(), tokens.TreeCursorBg()
		muted, quiet = fg, fg
	case StateHovered:
		bg = tokens.Color(ColorHover)
	}
	FillRect(buf, ox, oy, d.Rect, cell.BlankCell(bg))
	end := x + d.W - 1
	cx := x + 1
	if end-cx < DisclosureMarkWidth {
		return
	}
	DisclosureMark{Rect: Rect{W: DisclosureMarkWidth, H: 1}, Expanded: d.Expanded}.Paint(buf, cx, y, tokens, muted, bg, StateDefault)
	cx += DisclosureMarkWidth
	right := end
	if d.Count > 0 {
		count := strconv.Itoa(d.Count)
		w := rendering.VisibleWidth(count)
		if end-cx > w+4 {
			right = end - w - 1
			buf.WriteString(end-w, y, count, muted, bg, 0)
		}
	}
	title := rendering.TruncateVisual(d.Label, max(1, right-cx), "…")
	cx = buf.WriteString(cx, y, title, fg, bg, cell.AttrBold)
	if rule := right - cx - 1; rule >= 2 {
		buf.WriteString(cx+1, y, strings.Repeat(string(FirstRune(tokens.Glyphs().BorderH, '─')), rule), quiet, bg, 0)
	}
}
