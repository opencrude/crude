package ui

import (
	"crude/tui/cell"
	"crude/tui/surface"
)

// Space on a phone has one scale, and each step is twice the one before it:
//
//   - no space between the lines of one text;
//   - half a row between a title and the lines that explain it (LeadTitle and
//     LeadNote);
//   - one row or more between two items, and around a group's edge;
//   - two rows between two groups (PhoneGroupGap).
//
// So the space inside a thing is always smaller than the space around it, and
// the eye sees what belongs together before it reads. In pixels the steps are
// about 8, 16 and 32, the grid of native apps.
//
// Rows alone do not have half a step. The browser page moves a title a quarter
// of a row up and its notes a quarter of a row down, so an item keeps its
// height and its middle, where its icon stands.
const (
	leadTitle = 0x10F100
	leadNote  = 0x10F200
	leadIcon  = 0x10F300 // half a row
	leadReach = 0xFF     // the most columns that one mark moves
)

// LineOffset is a baseline displacement in quarters of a text row. It does
// not change the bounds of the control, its selection or its hit targets.
type LineOffset int8

const (
	// LeadTitle lifts a heading by one quarter of a row.
	LeadTitle LineOffset = -1
	// LeadNote lowers its explanation by one quarter of a row.
	LeadNote LineOffset = 1
	// LeadCenter centers one line beside a two-line label.
	LeadCenter LineOffset = 2
)

// OffsetLine applies fractional spacing within the reserved area of a
// control. A whole-cell renderer keeps the normal baseline. Image support
// by itself does not allow moving the text of the terminal.
func (ts *TokenSet) OffsetLine(buf *surface.CellBuffer, x, y, end int, offset LineOffset) {
	if !ts.ShapeCells() {
		return
	}
	switch offset {
	case LeadTitle:
		paintLead(buf, leadTitle, x, y, end)
	case LeadNote:
		paintLead(buf, leadNote, x, y, end)
	case LeadCenter:
		paintLead(buf, leadIcon, x, y, end)
	}
}

func paintLead(buf *surface.CellBuffer, mark rune, x, y, end int) {
	if x < 1 || end <= x || end-x > leadReach {
		return
	}
	at := buf.Get(x-1, y)
	if !at.IsBlank() {
		return
	}
	buf.Set(x-1, y, cell.NewCell(mark+rune(end-x), at.FG, at.BG, 0))
}
