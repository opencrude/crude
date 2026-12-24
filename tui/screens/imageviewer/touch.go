package imageviewer

import "crude/tui/ui"

var _ ui.TouchSurface = (*Screen)(nil)

// TouchArea implements ui.TouchSurface. A picture that fits stays where it is;
// a sideways finger on it is free for the drawer.
func (s *Screen) TouchArea() (area ui.Rect, columns, rows bool) {
	if s.visible.Empty() {
		return ui.Rect{}, false, false
	}
	return s.viewport, s.virtual.W > s.viewport.W, true
}

// TouchMove implements ui.TouchSurface.
func (s *Screen) TouchMove(columns, rows float64) bool {
	if s.virtual.Empty() || columns == 0 && rows == 0 {
		return false
	}
	before := s.virtual
	s.centerX -= columns / float64(s.virtual.W)
	s.centerY -= rows / float64(s.virtual.H)
	s.refresh()
	return s.virtual != before
}

// TouchPinch implements ui.TouchSurface.
func (s *Screen) TouchPinch(factor, x, y, columns, rows float64) bool {
	zoomed := factor != 1 && s.zoomTo(s.effectiveZoom()*factor, x, y)
	return s.TouchMove(columns, rows) || zoomed
}
