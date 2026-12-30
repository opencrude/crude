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
	glyph := DisclosureGlyph(tokens, d.Expanded)
	if d.Loading {
		glyph = "…"
	}
	if state == StateHovered {
		fg, bg = tokens.Color(ColorAccent), tokens.Color(ColorHover)
	}
	buf.WriteString(ox+d.X, oy+d.Y, IconText(glyph, ""), fg, bg, 0)
}

// DisclosureGlyph is the tree mark of something open or closed.
func DisclosureGlyph(tokens *TokenSet, open bool) string {
	g := DefaultGlyphsFromTokens(tokens)
	if open {
		return string(FirstRune(g.TreeExpanded, '▾'))
	}
	return string(FirstRune(g.TreeCollapsed, '▸'))
}

// AccordionChevron is the mark that ends an accordion header or an
// expandable row: it points down while closed and up while open.
func AccordionChevron(tokens *TokenSet, open bool) string {
	g := DefaultGlyphsFromTokens(tokens)
	if open {
		return string(FirstRune(g.AccordionOpen, '▴'))
	}
	return string(FirstRune(g.AccordionClosed, '▾'))
}

// DropdownChevron ends a control that opens a list of choices, such as a
// sort or filter button. It is the closed accordion mark: a codicon chevron
// with a Nerd Font, ▾ otherwise.
func DropdownChevron(tokens *TokenSet) string { return AccordionChevron(tokens, false) }

// LinkChevron ends a phone row that opens another page: the dropdown mark
// turned to the right.
func LinkChevron(tokens *TokenSet) string {
	return string(FirstRune(DefaultGlyphsFromTokens(tokens).FoldCollapsed, '▸'))
}

// DisclosureRow is a one-row accordion header in a virtual group. It owns
// the title, rule, count and the chevron at its end, while the collection
// owns expansion. The title starts at the inset, the same column as the
// content it opens, so a header spends no column on its mark.
type DisclosureRow struct {
	Rect
	Label    string
	Expanded bool
	Count    int
	Detail   string // optional status in place of a count
	Inset    int    // horizontal padding inside the full-row hit target
	// Phone draws a phone section title without a rule: muted over its
	// rows, as the headings of a native list, and in full ink while closed,
	// as the row it then is.
	Phone bool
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
	// Headings are separators, not selected items. Keep the rule and
	// background stable while the chevron and title show interaction.
	mark := muted
	if state == StateFocused || state == StateHovered {
		mark = tokens.Color(ColorAccent)
		if state == StateFocused {
			fg = mark
		}
	}
	FillRect(buf, ox, oy, d.Rect, cell.BlankCell(bg))
	end := x + d.W - d.Inset
	cx := x + d.Inset
	if end <= cx {
		return
	}
	right := end
	// The chevron keeps the last column whenever a title still fits.
	if chevron := AccordionChevron(tokens, d.Expanded); end-cx >= rendering.VisibleWidth(chevron)+2 {
		w := rendering.VisibleWidth(chevron)
		buf.WriteString(end-w, y, chevron, mark, bg, 0)
		right = end - w - 1
	}
	detail := d.Detail
	if detail == "" && d.Count > 0 {
		detail = strconv.Itoa(d.Count)
	}
	if detail != "" {
		w := rendering.VisibleWidth(detail)
		if right-cx > w+4 {
			buf.WriteString(right-w, y, detail, muted, bg, 0)
			right -= w + 1
		}
	}
	title := rendering.TruncateVisual(d.Label, max(1, right-cx), "…")
	if d.Phone {
		if state != StateFocused && d.Expanded {
			fg = muted
		}
		buf.WriteString(cx, y, title, fg, bg, cell.AttrBold)
		return
	}
	cx = buf.WriteString(cx, y, title, fg, bg, cell.AttrBold)
	if rule := right - cx - 1; rule >= 2 {
		buf.WriteString(cx+1, y, strings.Repeat(string(FirstRune(tokens.Glyphs().BorderH, '─')), rule), quiet, bg, 0)
	}
}
