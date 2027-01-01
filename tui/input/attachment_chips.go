package input

import (
	"fmt"
	"strings"

	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
)

type ReferenceChip struct {
	ID, Label    string
	Body, Remove ui.Rect
	Next         int
}

// ReferenceChips is the single geometry source for paint, clicks and menus.
// Close has a distinct three-cell target and never shares an opening hit area.
func (m Model) ReferenceChips(width int) []ReferenceChip {
	refs := m.activePromptRefs()
	if len(refs) == 0 {
		return nil
	}
	x, inner := m.inputGeometry(width)
	end := x + inner
	row := m.chipRow()
	start := min(m.attachmentOffset, len(refs)-1)
	chips := make([]ReferenceChip, 0, min(len(refs), 8))
	for i := start; i < len(refs); i++ {
		ref := refs[i]
		label := ref.Caption()
		reserve := 0
		if i+1 < len(refs) || start > 0 {
			reserve = 7
		}
		available := end - x - reserve
		bodyW := min(34, rendering.VisibleWidth(label)+2)
		if len(chips) == 0 {
			bodyW = min(bodyW, available-3)
		}
		if bodyW < 3 || bodyW+3 > available {
			break
		}
		chips = append(chips, ReferenceChip{ID: ref.ID, Label: label,
			Body: ui.Rect{X: x, Y: row, W: bodyW, H: 1}, Remove: ui.Rect{X: x + bodyW, Y: row, W: 3, H: 1}})
		x += bodyW + 4
	}
	if next := start + len(chips); next < len(refs) || start > 0 {
		label := fmt.Sprintf("+%d", len(refs)-next)
		if next >= len(refs) {
			next, label = 0, "First"
		}
		chips = append(chips, ReferenceChip{Label: label, Body: ui.Rect{X: max(x, end-6), Y: row, W: max(0, end-max(x, end-6)), H: 1}, Next: next})
	}
	return chips
}

func (m Model) paintRefChips(buf *surface.CellBuffer, ox, oy, width int) {
	if m.phone || m.tokens.Chips() {
		m.paintPills(buf, ox, oy, width)
		return
	}
	bg := m.tokens.Color(ui.ColorSelection)
	for _, chip := range m.ReferenceChips(width) {
		if chip.Body.W < 2 {
			continue
		}
		text := rendering.TruncateVisual(chip.Label, max(0, chip.Body.W-2), "…")
		text = " " + text + strings.Repeat(" ", max(0, chip.Body.W-2-rendering.VisibleWidth(text))) + " "
		buf.WriteString(ox+chip.Body.X, oy+chip.Body.Y, text, m.tokens.Color(ui.ColorAccent2), bg, 0)
		if chip.ID != "" {
			buf.WriteString(ox+chip.Remove.X, oy+chip.Remove.Y, " "+m.tokens.Glyphs().Close+" ", m.tokens.Color(ui.ColorMuted), bg, 0)
		}
	}
}

// paintPills draws each attachment as a rounded pill: its name, and the remove
// mark at its end. The hit areas are those of ReferenceChips. The field of a
// phone is a fill itself, so its pills take the selection fill.
func (m Model) paintPills(buf *surface.CellBuffer, ox, oy, width int) {
	behind, fill := m.tokens.Color(m.surface), m.tokens.Color(ui.ColorHover)
	if m.phone {
		fill = m.tokens.Color(ui.ColorSelection)
	}
	for _, chip := range m.ReferenceChips(width) {
		if chip.Body.W < 3 {
			continue
		}
		pill := ui.Rect{X: ox + chip.Body.X, Y: oy + chip.Body.Y, W: chip.Body.W, H: 1}
		if chip.ID != "" {
			pill.W += chip.Remove.W
		}
		if m.phone {
			ui.PaintRoundedRect(buf, 0, 0, pill, fill, behind, m.tokens)
		} else {
			ui.PaintDrop(buf, pill, fill, behind, m.tokens)
		}
		text := rendering.TruncateVisual(chip.Label, max(0, chip.Body.W-2), "…")
		buf.WriteString(pill.X+1, pill.Y, text, m.tokens.Color(ui.ColorFg), fill, 0)
		if chip.ID != "" {
			buf.WriteString(ox+chip.Remove.X+1, pill.Y, m.tokens.Glyphs().Close, m.tokens.Color(ui.ColorMuted), fill, 0)
		}
	}
}
