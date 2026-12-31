package gitpanel

import (
	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
)

// rowStyle is the one selection language of every Git panel list: the
// focused row is filled, the selected row of an unfocused list keeps a quiet
// fill, a hovered row is tinted, and every other row sits on the panel
// background. No state draws a marker, so text never moves between states.
func rowStyle(tokens *ui.TokenSet, state ui.ControlState) (fill, ink, muted cell.Color) {
	fill, ink, muted = tokens.Color(ui.ColorBg), tokens.Color(ui.ColorFg), tokens.Color(ui.ColorMuted)
	switch state {
	case ui.StateFocused, ui.StateSelected, ui.StateHovered:
		ink, fill = tokens.ListRowColors(state)
		if state == ui.StateFocused {
			muted = ink
		}
	case ui.StateDisabled:
		ink = muted
	}
	return fill, ink, muted
}

// paintRowFrame fills one list row in rowStyle; text starts one column in.
func paintRowFrame(buf *surface.CellBuffer, x, y, width int, tokens *ui.TokenSet, state ui.ControlState) (fill, ink, muted cell.Color) {
	fill, ink, muted = rowStyle(tokens, state)
	buf.FillRect(surface.Rect{X: x, Y: y, W: width, H: 1}, cell.BlankCell(fill))
	return fill, ink, muted
}

// paintLabelRow draws a History or Branches row: the label, and its detail
// right-aligned in the muted ink.
func paintLabelRow(buf *surface.CellBuffer, x, y, width int, item ui.ListItem, state ui.ControlState, _ ui.PaintContext, tokens *ui.TokenSet) {
	fill, ink, muted := paintRowFrame(buf, x, y, width, tokens, state)
	col, end, gap := x+1, x+width-1, repositoryColumnGap
	if width < 36 {
		col, end, gap = x+1, x+width, 1
	}
	var attr cell.Attrs
	if item.Active {
		ink, attr = tokens.ResourceLabel(ink, state == ui.StateFocused)
	}
	if end <= col {
		return
	}
	if detailW := rendering.VisibleWidth(item.Detail); item.Detail != "" && detailW+gap+8 <= end-col {
		buf.WriteString(end-detailW, y, item.Detail, muted, fill, 0)
		end -= detailW + gap
	}
	if item.Icon != "" {
		// The icon of the branch that is checked out has the accent.
		iconInk := muted
		if item.Active {
			iconInk = tokens.Color(ui.ColorAccent)
		}
		buf.WriteString(col, y, item.Icon, iconInk, fill, 0)
		col += rendering.VisibleWidth(item.Icon) + 2
	}
	buf.WriteString(col, y, rendering.TruncateVisual(item.Label, max(0, end-col), "…"), ink, fill, attr)
}
