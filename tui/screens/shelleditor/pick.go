package shelleditor

import "crude/tui/ui"

var _ ui.TextPicker = (*Screen)(nil)

// PickText implements ui.TextPicker for the open file.
func (s *Screen) PickText(x, y int) bool { return s.ed != nil && s.ed.PickText(x-s.padLR, y) }

// MovePicked implements ui.TextPicker.
func (s *Screen) MovePicked(x, y int, last, words bool) bool {
	return s.ed != nil && s.ed.MovePicked(x-s.padLR, y, last, words)
}

// PickedEnds implements ui.TextPicker.
func (s *Screen) PickedEnds() (ui.PickedEnds, bool) {
	if s.ed == nil {
		return ui.PickedEnds{}, false
	}
	return s.ed.PickedEnds()
}

// PickedText implements ui.TextPicker.
func (s *Screen) PickedText() string {
	if s.ed == nil {
		return ""
	}
	return s.ed.SelectedText()
}

// ClearPicked implements ui.TextPicker.
func (s *Screen) ClearPicked() {
	if s.ed != nil {
		s.ed.ClearSelection()
	}
}
