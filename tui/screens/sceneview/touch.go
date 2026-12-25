package sceneview

import (
	"fmt"

	tea "charm.land/bubbletea/v2"

	"crude/tui/ui"
)

var _ ui.TouchPlaner = (*Screen)(nil)

// TouchArea implements ui.TouchSurface: one finger turns the scene. In a
// notebook a finger up or down still scrolls the page.
func (s *Screen) TouchArea() (area ui.Rect, columns, rows bool) {
	if s.scene == nil {
		return s.viewport, false, false // two fingers are for the scene that loads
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

// TouchPlane implements ui.TouchPlaner: the last picture of the scene. The
// viewer scales it under two fingers, and then the scene is drawn from there.
func (s *Screen) TouchPlane() (ui.TouchPlane, bool) {
	if s.scene == nil || s.graphics != tea.ImageKitty || !s.shownNative() {
		return ui.TouchPlane{}, false
	}
	scale, least, most := s.camera.Size()
	w, h := float64(s.viewport.W), float64(s.viewport.H)
	return ui.TouchPlane{Owner: fmt.Sprintf("%p", s.scene), Layout: fmt.Sprint(s.shown.picture.Resource.ID()), Free: true,
		Scale: scale, Min: least, Max: most, Fit: 1, W: w, H: h, Ready: s.installed == s.generation,
		Pictures: []ui.PlanePicture{{Image: s.shown.picture.Resource.ID(), W: w, H: h}}}, true
}

// TouchLook implements ui.TouchPlaner. The viewer scales what it has.
func (s *Screen) TouchLook(_, _, _, _, _ float64) {}

// TouchSettled implements ui.TouchPlaner.
func (s *Screen) TouchSettled() bool { return false }
