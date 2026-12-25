package editor

import (
	"strings"

	"crude/tui/ui"
)

// PickText selects the word at a cell for a finger (ui.TextPicker). The
// gutter and the space after a line have no text.
func (e *Editor) PickText(x, y int) bool {
	if !e.IsOpen() || x < e.gutterWidth() || e.scrollRow()+y >= e.visualRowCount() {
		return false
	}
	start, end, ok := e.pickUnit(x, y, true)
	if !ok || strings.TrimSpace(e.buf.Text(start, end)) == "" {
		return false
	}
	e.selectPicked(start, end)
	return true
}

// MovePicked implements ui.TextPicker.
func (e *Editor) MovePicked(x, y int, last, words bool) bool {
	unitStart, unitEnd, ok := e.pickUnit(x, y, words)
	if !ok {
		return false
	}
	start, end := e.pickedRange()
	start, end, crossed := ui.MovePick(start, end, unitStart, unitEnd, last, positionBefore)
	e.selectPicked(start, end)
	return crossed
}

func (e *Editor) pickedRange() (start, end Position) {
	sLine, sCol, eLine, eCol := e.SelectionRange()
	return Position{Line: sLine, Col: sCol}, Position{Line: eLine, Col: eCol}
}

// pickUnit is the character at the closest cell of the text, or its word. It
// is empty past the end of a line.
func (e *Editor) pickUnit(x, y int, words bool) (start, end Position, ok bool) {
	left, right := e.gutterWidth(), e.viewW-e.scrollbarColWidth()-1
	pos, ok := e.mouseToPosition(min(max(left, right), max(left, x)), max(0, min(y, e.bodyHeight()-1)))
	switch {
	case !ok || pos.Col >= e.lineVisualWidth(pos.Line):
		return pos, pos, ok
	case words:
		start, end = e.pointerUnitRange(pointerWord, pos)
		return start, end, true
	}
	return pos, e.buf.nextPosition(pos), true
}

func (e *Editor) selectPicked(start, end Position) {
	e.SetSelection(start.Line, start.Col, end.Line, end.Col)
	e.clearGoal()
	e.cursor, e.wrapBefore = end, false
	e.cursorBlink.MarkActivity()
}

// PickedEnds implements ui.TextPicker.
func (e *Editor) PickedEnds() (ui.PickedEnds, bool) {
	if !e.IsOpen() || !e.primaryHasSelection() {
		return ui.PickedEnds{}, false
	}
	start, end := e.pickedRange()
	before := e.buf.previousPosition(end) // the row of the last character, also at a wrap
	at := func(pos Position, width int) ui.PickedEnd {
		x, y, shown := e.PositionScreenPosition(pos, 0, 0)
		return ui.PickedEnd{X: x + width, Y: y, Shown: shown}
	}
	width := 0
	if before.Line == end.Line {
		width = end.Col - before.Col
	}
	return ui.PickedEnds{First: at(start, 0), Last: at(before, width)}, true
}
