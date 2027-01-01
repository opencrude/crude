package gitdiff

import (
	"strings"

	"crude/tui/ui"
)

var _ ui.TextPicker = (*Document)(nil)

// PickText implements ui.TextPicker for the source text of the review. Its
// headers, gaps and line numbers have menus instead.
func (document *Document) PickText(x, y int) bool {
	side := document.sideAt(x)
	index, sticky := document.rowOn(side, y)
	if index < 0 || sticky || document.rows.At(index).kind != rowLine || !document.sourceRect(side).Contains(x, y) {
		return false
	}
	start, end := document.pickUnit(index, x, side, true)
	source, number := document.sourceLine(start.row, side)
	if strings.TrimSpace(source.Text(number, start.column, end.column)) == "" {
		return false
	}
	document.selection = selection{anchor: start, end: end, side: side, active: true}
	return true
}

// MovePicked implements ui.TextPicker. Rows without source text, such as a
// header, do not take the end.
func (document *Document) MovePicked(x, y int, last, words bool) bool {
	s := &document.selection
	if !document.HasActiveSelection() {
		return false
	}
	y = max(document.body.Y, min(y, document.body.Y+document.body.H-1))
	index, _ := document.rowOn(s.side, y)
	if index < 0 || document.rows.At(index).kind != rowLine {
		return false
	}
	start, end := document.ordered()
	unitStart, unitEnd := document.pickUnit(index, x, s.side, words)
	start, end, crossed := ui.MovePick(start, end, unitStart, unitEnd, last, func(a, b point) bool {
		return a.row < b.row || a.row == b.row && a.column < b.column
	})
	s.anchor, s.end = start, end
	return crossed
}

func (document *Document) pickUnit(index, x, side int, words bool) (start, end point) {
	r := document.sourceRect(side)
	at := document.pointAt(index, max(r.X, min(x, r.X+r.W-1)), side)
	source, number := document.sourceLine(at.row, side)
	from, to := source.UnitAt(number, at.column, words)
	return point{row: at.row, column: from}, point{row: at.row, column: to}
}

// PickedEnds implements ui.TextPicker.
func (document *Document) PickedEnds() (ui.PickedEnds, bool) {
	if !document.HasActiveSelection() {
		return ui.PickedEnds{}, false
	}
	start, end := document.ordered()
	return ui.PickedEnds{First: document.pickedEnd(start, start.column), Last: document.pickedEnd(end, max(0, end.column-1))}, true
}

// pickedEnd is where an end of the selection is on screen; shows is a column
// of the character that belongs to it, which decides the row of a wrapped line.
func (document *Document) pickedEnd(at point, shows int) ui.PickedEnd {
	r := document.sourceRect(document.selection.side)
	for y := r.Y; y < r.Y+r.H; y++ {
		index, sticky := document.rowOn(document.selection.side, y)
		if index < 0 || sticky || index-document.rows.At(index).sub != at.row {
			continue
		}
		from, to := document.columnsOf(document.rows.At(index), r.W)
		if shows >= from && shows < to {
			return ui.PickedEnd{X: r.X + at.column - from, Y: y, Shown: true}
		}
	}
	return ui.PickedEnd{}
}

// PickedText implements ui.TextPicker.
func (document *Document) PickedText() string { return document.SelectedText() }

// ClearPicked implements ui.TextPicker.
func (document *Document) ClearPicked() { document.clearSelection() }
