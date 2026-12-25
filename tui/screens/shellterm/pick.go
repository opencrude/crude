package shellterm

import "crude/tui/ui"

var _ ui.TextPicker = (*Screen)(nil)

// PickText implements ui.TextPicker. It also works while a program in the
// terminal takes the mouse: a finger has no Shift to say that it selects.
func (s *Screen) PickText(x, y int) bool {
	return !s.closed && y >= 0 && y < s.rows && x < s.cols && s.view.PickText(s.view.LogicalColumn(x, y), y)
}

// MovePicked implements ui.TextPicker.
func (s *Screen) MovePicked(x, y int, last, words bool) bool {
	y = max(0, min(y, s.rows-1))
	crossed := s.view.MovePicked(s.view.LogicalColumn(max(0, min(x, s.cols-1)), y), y, last, words)
	s.requestSelectionRows()
	return crossed
}

// PickedEnds implements ui.TextPicker.
func (s *Screen) PickedEnds() (ui.PickedEnds, bool) { return s.view.PickedEnds() }

// PickedText implements ui.TextPicker. It is empty until all rows of the
// selection have arrived; CopySelection waits for them.
func (s *Screen) PickedText() string {
	text, _ := s.view.SelectionText()
	return text
}

// ClearPicked implements ui.TextPicker.
func (s *Screen) ClearPicked() { s.view.ClearSelection() }
