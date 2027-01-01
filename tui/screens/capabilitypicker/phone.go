package capabilitypicker

import (
	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
)

// On a phone the picker is a sheet: its title names the view, then come the
// search bar, the skills or servers as open rows with a switch at the end, and
// Install & manage as the button. A tap on a row shows all of its text.

// phoneDescriptionLines is the most rows of a closed row's description.
const phoneDescriptionLines = 2

// layoutPhone places the picker in the margins that the sheet gives it.
func (s *Screen) layoutPhone(ctx ui.LayoutContext, r ui.Rect) {
	s.filter.Layout(ctx, ui.Rect{W: r.W, H: min(ui.PhoneTargetRows, r.H)})
	s.manage.SetShowRule(false)
	actions := min(s.manage.HeightAt(ctx, r.W, r.H), r.H)
	bottom := r.H - actions
	s.manage.Layout(ctx, ui.Rect{Y: bottom, W: r.W, H: actions})
	bottom = max(0, bottom-1)
	status := ui.Rect{}
	s.status.SetWrap(true, phoneDescriptionLines)
	if text, _ := s.statusText(); text != "" {
		h := min(s.status.Measure(ctx, ui.Loose(r.W, phoneDescriptionLines)).H, bottom)
		status = ui.Rect{Y: bottom - h, W: r.W, H: h}
		bottom = max(0, bottom-h-1)
	}
	s.status.Layout(ctx, status)
	top := min(ui.PhoneTargetRows, bottom)
	s.layoutList(ctx, ui.Rect{Y: top, W: r.W, H: bottom - top})
}

// phoneTextWidth is the width of a row's text beside its switch.
func phoneTextWidth(width int) int { return max(1, width-ui.PhoneSwitchCols-2) }

// phoneHeight is a blank row, the name, its facts, the text and a blank row.
func (c *card) phoneHeight(width int) int {
	if c.expanded() {
		return 4 + len(c.detailRows(width))
	}
	return 4 + len(c.phoneDescription(width))
}

func (c *card) phoneDescription(width int) []string {
	if c.item.description == "" {
		return nil
	}
	lines := rendering.WordWrap(c.item.description, width)
	if len(lines) > phoneDescriptionLines {
		lines = append(lines[:phoneDescriptionLines-1], rendering.TruncateVisual(lines[phoneDescriptionLines-1]+" …", width, "…"))
	}
	return lines
}

func (c *card) paintPhone(buf *surface.CellBuffer, x, y int, r ui.Rect) {
	tokens, value := c.owner.tokens, c.item
	fg, muted := tokens.Color(ui.ColorFg), tokens.Color(ui.ColorMuted)
	if !value.registered {
		fg = muted
	}
	text := phoneTextWidth(r.W)
	buf.WriteString(x, y+1, rendering.TruncateVisual(value.name, text, "…"), fg, cell.NoColor, cell.AttrBold)
	buf.WriteString(x, y+2, rendering.TruncateVisual(value.meta, text, "…"), tokens.Color(value.tone), cell.NoColor, 0)
	tokens.OffsetLine(buf, x, y+1, x+text, ui.LeadTitle)
	tokens.OffsetLine(buf, x, y+2, x+text, ui.LeadNote)
	if !c.expanded() {
		for i, line := range c.phoneDescription(r.W) {
			buf.WriteString(x, y+3+i, line, muted, cell.NoColor, 0)
			tokens.OffsetLine(buf, x, y+3+i, x+r.W, ui.LeadNote)
		}
		return
	}
	for i, row := range c.detailRows(r.W) {
		if 3+i >= r.H {
			return
		}
		end := x
		if row.label != "" {
			end = buf.WriteString(x, y+3+i, row.label, muted, cell.NoColor, 0)
		}
		buf.WriteString(end, y+3+i, row.text, tokens.Color(row.tone), cell.NoColor, 0)
		tokens.OffsetLine(buf, x, y+3+i, x+r.W, ui.LeadNote)
	}
}
