package ui

import (
	"strings"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
)

// EmptyState fills a page, or the place of its list, that has nothing to show
// yet: a picture, what is missing and, when it helps, what puts something
// there. Every page paints it alike, in the middle of the free space. A phone
// draws the picture large above the text. One small glyph on a line of its own
// looks lost on a desktop, so it leads the title there, as in every list.
type EmptyState struct {
	Icon        ActionIcon
	Title, Hint string
	// Accent paints the picture in the accent color: a page that waits for
	// the person's first step, not one that has nothing.
	Accent bool
}

// NoMatches is the state of a list whose search finds nothing.
var NoMatches = EmptyState{Icon: ActionIcon{Nerd: "\uf002"}, Title: "No matches", Hint: "Try another word."}

const (
	emptyPictureRows = 3
	emptyHintRows    = 3
	// emptyTextW is the widest line of the text: a centred block reads well
	// only while its lines stay short.
	emptyTextW     = 64
	emptyTextPhone = 36
)

func (e EmptyState) hint(width int, large bool) []string {
	if e.Hint == "" {
		return nil
	}
	widest := emptyTextW
	if large {
		widest = emptyTextPhone
	}
	width = max(1, min(width, widest))
	lines := rendering.WordWrap(e.Hint, width)
	if len(lines) > emptyHintRows {
		rest := strings.Join(lines[emptyHintRows-1:], " ")
		return append(lines[:emptyHintRows-1], rendering.TruncateVisual(rest, width, "…"))
	}
	if len(lines) == 2 {
		// Two sentences take a line each, so that no line has one word left.
		if first, second, ok := strings.Cut(e.Hint, ". "); ok && rendering.VisibleWidth(first)+1 <= width && rendering.VisibleWidth(second) <= width {
			return []string{first + ".", second}
		}
	}
	for len(lines) > 1 && width > 1 {
		narrower := rendering.WordWrap(e.Hint, width-1)
		if len(narrower) > len(lines) {
			break
		}
		lines, width = narrower, width-1
	}
	return lines
}

// Rows is the height of the state in a place of width columns.
func (e EmptyState) Rows(width int, large bool) int {
	rows := 1 + len(e.hint(width, large))
	if large {
		rows += emptyPictureRows + 1
	}
	return rows
}

// Top is the first row of a block of rows rows in a place of height rows. The
// block stands a little above the middle, where the eye expects it.
func (e EmptyState) Top(height, rows int) int { return max(0, (height-rows)*2/5) }

// Paint draws the state in r, relative to (ox, oy), on bg, with a large
// picture for a phone. A place that is too short has the title alone on its
// first row.
func (e EmptyState) Paint(buf *surface.CellBuffer, ox, oy int, r Rect, tokens *TokenSet, bg cell.Color, large bool) {
	if buf == nil || tokens == nil || r.Empty() {
		return
	}
	hint := e.hint(r.W, large)
	center := func(row int, text string, role SemanticColor, attr cell.Attrs, lead func(*surface.CellBuffer, int, int, int)) {
		text = rendering.TruncateVisual(text, r.W, "…")
		x := ox + r.X + (r.W-rendering.VisibleWidth(text))/2
		end := buf.WriteString(x, oy+r.Y+row, text, tokens.Color(role), bg, attr)
		if large && len(hint) > 0 {
			lead(buf, x, oy+r.Y+row, end)
		}
	}
	rows := e.Rows(r.W, large)
	if rows > r.H {
		buf.WriteString(ox+r.X, oy+r.Y, rendering.TruncateVisual(e.Title, r.W, "…"), tokens.Color(ColorMuted), bg, 0)
		return
	}
	y := e.Top(r.H, rows)
	icon, ink := "", tokens.Color(ColorMuted)
	if tokens.NerdFont() {
		icon = e.Icon.ForFont(true)
	}
	if e.Accent {
		ink = tokens.Color(ColorAccent)
	}
	if large && icon != "" {
		buf.WriteString(ox+r.X+r.W/2-1, oy+r.Y+y+emptyPictureRows/2, singleGlyph(icon)+LargeIconHeroMark, ink, bg, 0)
	}
	y += rows - len(hint) - 1
	title := e.Title
	// The title starts in the third column: a wide picture, such as the
	// gears, fills the second one, and a logo has it already.
	lead := icon + strings.Repeat(" ", max(1, RowIconColumns-rendering.VisibleWidth(icon)))
	if !large && icon != "" && rendering.VisibleWidth(lead+title) <= r.W {
		title = lead + title
		center(y, title, ColorFg, cell.AttrBold, LeadTitle)
		buf.WriteString(ox+r.X+(r.W-rendering.VisibleWidth(title))/2, oy+r.Y+y, icon, ink, bg, 0)
	} else {
		center(y, title, ColorFg, cell.AttrBold, LeadTitle)
	}
	for i, line := range hint {
		center(y+1+i, line, ColorMuted, 0, LeadNote)
	}
}
