package diffview

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"crude/tui/ui"
)

var _ ui.TextPicker = (*pane)(nil)

// UnitAt is the character of a line at a column, or its word: the column where
// it starts and the one after it. Past the end of the line it is empty.
func (source SourceLines) UnitAt(number, column int, word bool) (from, to int) {
	column = max(0, column)
	class := func(text string) int {
		r, _ := utf8.DecodeRuneInString(text)
		switch {
		case unicode.IsSpace(r):
			return 0
		case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_':
			return 1
		}
		return 2
	}
	start, run := 0, -1
	if !word {
		start = column
	}
	for unit := range source.rangeUnits(number, start, source.LineWidth(number)) {
		if c := class(unit.raw); !word || c != run {
			if column < to {
				return from, to
			}
			from, run = unit.column, c
		}
		to = unit.column + unit.width
	}
	if column < to {
		return from, to
	}
	return to, to
}

// Text is the source text of a line between two columns.
func (source SourceLines) Text(number, from, to int) string {
	var out strings.Builder
	for unit := range source.rangeUnits(number, from, to) {
		if unit.column >= from && unit.column < to {
			out.WriteString(unit.raw)
		}
	}
	return out.String()
}

// PickText implements ui.TextPicker.
func (p *pane) PickText(x, y int) bool {
	if row := p.owner.scroll.Offset() + y - 1; x < p.gutter() || y < 1 || y >= p.Bounds().H-1 || row >= len(p.owner.rows()) {
		return false
	}
	start, end := p.pickUnit(x, y, true)
	source, number := p.sourceLines(p.owner.rows()[start.row])
	if strings.TrimSpace(source.Text(number, start.column, end.column)) == "" {
		return false
	}
	p.selectPicked(start, end)
	return true
}

// MovePicked implements ui.TextPicker.
func (p *pane) MovePicked(x, y int, last, words bool) bool {
	if !p.HasActiveSelection() || p.all {
		return false
	}
	start, end := p.ordered()
	unitStart, unitEnd := p.pickUnit(x, max(1, min(y, p.Bounds().H-2)), words)
	start, end, crossed := ui.MovePick(start, end, unitStart, unitEnd, last, pointBefore)
	p.selectPicked(start, end)
	return crossed
}

func pointBefore(a, b point) bool { return a.row < b.row || a.row == b.row && a.column < b.column }

func (p *pane) pickUnit(x, y int, words bool) (start, end point) {
	at := p.pointer(ui.EventContext{LocalX: max(p.gutter(), min(x, p.gutter()+p.textWidth()-1)), LocalY: y})
	source, number := p.sourceLines(p.owner.rows()[at.row])
	from, to := source.UnitAt(number, at.column, words)
	return point{at.row, from}, point{at.row, to}
}

func (p *pane) selectPicked(start, end point) {
	p.start, p.end, p.selected, p.all, p.dragging = start, end, true, false, false
}

// PickedEnds implements ui.TextPicker.
func (p *pane) PickedEnds() (ui.PickedEnds, bool) {
	if !p.HasActiveSelection() || p.all {
		return ui.PickedEnds{}, false
	}
	start, end := p.ordered()
	at := func(target point, column int) ui.PickedEnd {
		x, y := column-p.horizontal.Offset(), target.row-p.owner.scroll.Offset()+1
		return ui.PickedEnd{X: p.gutter() + x, Y: y, Shown: x >= 0 && x <= p.textWidth() && y >= 1 && y < p.Bounds().H-1}
	}
	return ui.PickedEnds{First: at(start, start.column), Last: at(end, end.column)}, true
}

// PickedText implements ui.TextPicker.
func (p *pane) PickedText() string { return p.SelectedText() }

// ClearPicked implements ui.TextPicker.
func (p *pane) ClearPicked() { p.ClearCopySelection() }
