package sceneview

import "crude/tui/ui"

var _ ui.TouchSurface = (*Screen)(nil)

// TouchArea implements ui.TouchSurface: one finger turns the scene. In a
// notebook a finger up or down still scrolls the page.
func (s *Screen) TouchArea() (area ui.Rect, columns, rows bool) {
	if s.scene == nil {
		return ui.Rect{}, false, false
	}
	return s.viewport, true, s.tabTitle != ""
}

// TouchMove implements ui.TouchSurface.
func (s *Screen) TouchMove(columns, rows float64) bool {
	if s.scene == nil || columns == 0 && rows == 0 {
		return false
	}
	s.orbitBy(columns, rows)
	s.changed(true)
	return true
}

// TouchPinch implements ui.TouchSurface: two fingers move the scene and the
// eye, as the right button and the wheel of a mouse do.
func (s *Screen) TouchPinch(factor, x, y, columns, rows float64) bool {
	if s.scene == nil {
		return false
	}
	s.zoomAt(factor, x, y)
	s.panBy(columns, rows)
	s.changed(true)
	return true
}
