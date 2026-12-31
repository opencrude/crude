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

// LeadTitle moves the text on row y from column x to end toward the row above:
// a title with lines below it that explain it. The cell before x must be
// blank. Every line of a wrapped title moves.
func LeadTitle(buf *surface.CellBuffer, x, y, end int) { paintLead(buf, leadTitle, x, y, end) }

// LeadNote moves the text on row y from column x to end toward the row below:
// a line that explains the title above it. Every line of the note moves.
func LeadNote(buf *surface.CellBuffer, x, y, end int) { paintLead(buf, leadNote, x, y, end) }

func paintLead(buf *surface.CellBuffer, mark rune, x, y, end int) {
	at := buf.Get(x-1, y)
	if x < 1 || end <= x || !at.IsBlank() {
		return
	}
	buf.Set(x-1, y, cell.NewCell(mark+rune(min(end-x, leadReach)), at.FG, at.BG, 0))
}
