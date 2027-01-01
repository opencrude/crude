package launcher

import (
	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
)

// columns paint the workspace rows alike: an icon, the name, what says more
// about it, and at most two facts at the end. The names of a list share one
// column, and so do its facts.
type columns struct {
	inset int // space before and after the text; the mark of a row covers it
	icons bool
	name  int
	facts [2]int
}

const widestName = 24

func (c *columns) measure(items []ui.ListItem) {
	c.icons, c.name, c.facts = false, 0, [2]int{}
	for _, item := range items {
		c.icons = c.icons || item.Icon != "" || item.FilePath != ""
		c.name = max(c.name, min(widestName, rendering.VisibleWidth(item.Label)))
		c.facts[0] = max(c.facts[0], rendering.VisibleWidth(item.Trailing[0]))
		c.facts[1] = max(c.facts[1], rendering.VisibleWidth(item.Trailing[1]))
	}
}

const iconColumn = 3

func (c columns) paint(buf *surface.CellBuffer, x, y, width int, item ui.ListItem, state ui.ControlState, tokens *ui.TokenSet) {
	fg, bg := tokens.ListRowColors(state)
	if state == ui.StateDefault || item.Disabled {
		fg, bg = tokens.Color(ui.ColorFg), tokens.Color(ui.ColorBg)
	}
	ui.FillRect(buf, 0, 0, ui.Rect{X: x, Y: y, W: width, H: 1}, cell.BlankCell(bg))
	focused := state == ui.StateFocused
	muted := tokens.Color(ui.ColorMuted)
	if focused {
		muted = fg
	}
	left, room := x+c.inset, max(0, width-2*c.inset)
	if item.Disabled { // it says why the list is empty
		buf.WriteString(left, y, truncate(item.Label, room), muted, bg, 0)
		return
	}
	if c.icons {
		ink := muted
		if item.IconTone != 0 && !focused {
			ink = tokens.Color(item.IconTone)
		}
		if item.FilePath != "" {
			if focused {
				tokens.PaintFileIcon(buf, left, y, room, item.FilePath, fg, bg)
			} else {
				tokens.PaintFileIcon(buf, left, y, room, item.FilePath, cell.NoColor, bg)
			}
		} else {
			end := buf.WriteString(left, y, item.Icon, ink, bg, 0)
			if item.IconMark != "" && end < left+iconColumn {
				buf.WriteString(end, y, item.IconMark, ink.Blend(bg, .2), bg, 0)
			}
		}
		left, room = left+iconColumn, max(0, room-iconColumn)
	}
	// The row ends with two columns: words, and then the time or the state,
	// which has the color of its tone.
	for i := 1; i >= 0; i-- {
		w := c.facts[i]
		if w == 0 || room-w < min(c.name, 20)+4 {
			continue
		}
		text, ink, at := item.Trailing[i], muted, left+room-w
		if i == 1 {
			at = left + room - rendering.VisibleWidth(text)
			if !focused && item.IconTone != 0 && !c.icons {
				ink = tokens.Color(item.IconTone)
			}
		}
		buf.WriteString(at, y, text, ink, bg, 0)
		room -= w + 3
	}
	if item.Command {
		buf.WriteString(left, y, truncate(item.Label, room), muted, bg, 0)
		return
	}
	name := min(c.name, room)
	if item.Detail == "" {
		name = room
	}
	used := buf.WriteString(left, y, truncate(item.Label, name), fg, bg, 0) - left
	name = max(min(name, c.name), used)
	// Words keep their start and a path keeps both ends, but the few letters
	// of a path that a narrow list has left say nothing.
	rest, least := room-name-2, 6
	if !item.Prose {
		least = min(rendering.VisibleWidth(item.Detail), 14)
	}
	if rest >= max(1, least) {
		detail := rendering.TruncateMiddleVisual(item.Detail, rest, "…")
		if item.Prose {
			detail = truncate(item.Detail, rest)
		}
		buf.WriteString(left+name+2, y, detail, muted, bg, 0)
	}
}

// sectionTitle names a list of the page, with a note on its state at its end.
type sectionTitle struct {
	ui.Base
	owner      *Screen
	text, note string
}

func (t *sectionTitle) Layout(_ ui.LayoutContext, r ui.Rect) { t.SetBounds(r) }

func (t *sectionTitle) Paint(buf *surface.CellBuffer, ox, oy int, _ ui.PaintContext) {
	r := t.Bounds()
	if r.Empty() {
		return
	}
	tokens := t.owner.tokens
	muted, bg := tokens.Color(ui.ColorMuted), tokens.Color(ui.ColorBg)
	end := buf.WriteString(ox+r.X, oy+r.Y, truncate(t.text, r.W), muted, bg, 0)
	if room := ox + r.X + r.W - end - 2; rendering.VisibleWidth(t.note) <= room { // half a note says nothing
		buf.WriteString(end+2, oy+r.Y, t.note, muted, bg, 0)
	}
}

func (t *sectionTitle) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleLabel, Label: t.text, Value: t.note}
}

func truncate(text string, width int) string { return rendering.TruncateVisual(text, width, "…") }
