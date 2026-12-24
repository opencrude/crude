package termview

import "crude/tui/ui"

// PickText selects the word at a cell for a finger (ui.TextPicker).
func (v *View) PickText(x, y int) bool {
	start, end := v.pickUnit(x, y, true)
	if start == end {
		return false
	}
	v.selectPicked(start, end)
	return true
}

// MovePicked implements ui.TextPicker.
func (v *View) MovePicked(x, y int, last, words bool) bool {
	if !v.selected {
		return false
	}
	start, end := v.Range()
	end.X++ // Range includes its last cell
	unitStart, unitEnd := v.pickUnit(x, y, words)
	start, end, crossed := ui.MovePick(start, end, unitStart, unitEnd, last, less)
	v.selectPicked(start, end)
	return crossed
}

// pickUnit is the character at a cell, or its word, up to the cell after it.
// Cells without text are an empty place.
func (v *View) pickUnit(x, y int, words bool) (start, end Point) {
	p := v.point(x, y)
	row, ok := v.Row(p.Y)
	if !ok || p.X >= len(row) {
		return p, p
	}
	blank := func(i int) bool { return row[i].Text == "" || row[i].Text == " " }
	if blank(p.X) {
		for p.X > 0 && blank(p.X-1) && row[p.X-1].Width != 0 { // after the text of the row
			p.X--
		}
		return p, p
	}
	a, b := p.X, p.X+1
	joins := func(i int) bool { return row[i].Width == 0 || words && !blank(i) && word(row[i]) == word(row[p.X]) }
	for words && a > 0 && joins(a-1) {
		a--
	}
	for b < len(row) && joins(b) {
		b++
	}
	return Point{a, p.Y}, Point{b, p.Y}
}

func (v *View) selectPicked(start, end Point) {
	if end.X == 0 {
		end = Point{v.Grid.Cols, end.Y - 1}
	}
	v.anchor, v.end = start, Point{end.X - 1, end.Y}
	v.selected, v.selecting = true, false
}

// PickedEnds implements ui.TextPicker.
func (v *View) PickedEnds() (ui.PickedEnds, bool) {
	if !v.selected {
		return ui.PickedEnds{}, false
	}
	start, end := v.Range()
	at := func(p Point, x int) ui.PickedEnd {
		y := p.Y - v.Offset
		return ui.PickedEnd{X: x, Y: y, Shown: y >= 0 && y < v.Grid.GridRows}
	}
	return ui.PickedEnds{First: at(start, start.X), Last: at(end, end.X+1)}, true
}
