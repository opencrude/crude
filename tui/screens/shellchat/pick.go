package shellchat

import (
	"crude/tui/rendering"
	"crude/tui/ui"
)

var _ ui.TextPicker = (*Screen)(nil)

// textPlace is a line of the selection's text and a column in it.
type textPlace struct{ line, col int }

func placeBefore(a, b textPlace) bool { return a.line < b.line || a.line == b.line && a.col < b.col }

// PickText implements ui.TextPicker. The selection holds the view: new text
// from the agent does not move it away from the finger.
func (s *Screen) PickText(x, y int) bool {
	line, ok := s.mouseToGlobalLine(y)
	if !ok {
		return false
	}
	pane, _, _ := s.paneLineAt(y)
	start, end := s.pickUnit(line, x, true)
	if start == end {
		return false
	}
	s.selection.Clear()
	s.selection.pane = pane
	s.holdSelectionView(y)
	s.selectPicked(s.placeOn(y, start), s.placeOn(y, end))
	return true
}

// MovePicked implements ui.TextPicker. A selection that began in a thinking
// pane stays in it.
func (s *Screen) MovePicked(x, y int, last, words bool) bool {
	if !s.selection.HasActive() {
		return false
	}
	top, bottom := 0, s.list.Scroll().Viewport()-1
	if s.selection.pane != "" {
		first, end, ok := s.paneWindow(s.selection.pane)
		if !ok {
			return false
		}
		top, bottom = first, end
	}
	y = max(top, min(y, bottom))
	line, ok := s.mouseToGlobalLine(y)
	if !ok {
		return false
	}
	unitStart, unitEnd := s.pickUnit(line, x, words)
	sl, sc, el, ec := s.selection.Range()
	start, end, crossed := ui.MovePick(textPlace{sl, sc}, textPlace{el, ec}, s.placeOn(y, unitStart), s.placeOn(y, unitEnd), last, placeBefore)
	s.selectPicked(start, end)
	return crossed
}

// placeOn is a column of the text that a row of the view shows, counted in
// the rows of the pane when the selection is in one.
func (s *Screen) placeOn(y, col int) textPlace {
	if s.selection.pane != "" {
		if _, line, ok := s.paneLineAt(y); ok {
			return textPlace{line, col}
		}
	}
	line, _ := s.mouseToGlobalLine(y)
	return textPlace{line, col}
}

// pickUnit is the character of a line at a column of the view, or its word.
// Beside the text it is an empty place at the closest end.
func (s *Screen) pickUnit(line, x int, words bool) (start, end int) {
	col := s.logicalColumn(line, rendering.Max(0, x-s.layout.padLR), -1)
	runClass, first, after := -1, -1, 0
	for at, unit := range s.lineUnits(line) {
		if first < 0 {
			first = at
		}
		class := at // each character is its own unit
		if words {
			class = ui.WordClass(unit.text)
		}
		if class != runClass || at != after {
			if start < end && col < end {
				break
			}
			start, runClass = at, class
		}
		end = at + unit.width
		after = end
	}
	switch {
	case first < 0:
		return 0, 0
	case col < start:
		return start, start
	case col >= end:
		return end, end
	case words && runClass == 0:
		return col, col
	}
	return start, end
}

func (s *Screen) selectPicked(start, end textPlace) {
	ts := &s.selection
	ts.selecting, ts.dragged, ts.pressedWidth = false, true, 0
	ts.selAnchorLine, ts.selAnchorCol, ts.selEndLine, ts.selEndCol = start.line, start.col, end.line, end.col
	ts.sourceID = s.rowsSourceID
	s.captureSelectionSource()
}

// PickedEnds implements ui.TextPicker.
func (s *Screen) PickedEnds() (ui.PickedEnds, bool) {
	if !s.selection.HasActive() {
		return ui.PickedEnds{}, false
	}
	var ends ui.PickedEnds
	sl, sc, el, ec := s.selection.Range()
	for y := range s.list.Scroll().Viewport() {
		line, ok := s.mouseToGlobalLine(y)
		if !ok {
			continue
		}
		place := s.placeOn(y, 0)
		if s.selection.pane != "" {
			if pane, _, ok := s.paneLineAt(y); !ok || pane != s.selection.pane {
				continue
			}
		}
		// The last row of a line wins: a large heading has two.
		if place.line == sl {
			ends.First = ui.PickedEnd{X: s.layout.padLR + s.visualColumn(line, sc), Y: y, Shown: true}
		}
		if place.line == el {
			col := 0
			for at, unit := range s.lineUnits(line) {
				if at >= ec {
					break
				}
				col = s.visualColumn(line, at) + unit.width
			}
			ends.Last = ui.PickedEnd{X: s.layout.padLR + col, Y: y, Shown: true}
		}
	}
	return ends, true
}

// PickedText implements ui.TextPicker.
func (s *Screen) PickedText() string { return s.SelectedText() }

// ClearPicked implements ui.TextPicker.
func (s *Screen) ClearPicked() { s.ClearSelection() }
