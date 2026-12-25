package imageviewer

import (
	"fmt"
	"math"

	tea "charm.land/bubbletea/v2"

	"crude/tui/ui"
)

var _ ui.TouchPlaner = (*Screen)(nil)

// fitSnap is how near to the whole picture a zoom ends that shows it.
const fitSnap = .04

// TouchArea implements ui.TouchSurface. A picture that fits stays where it is;
// a sideways finger on it is free for the drawer. While the picture loads, two
// fingers are already for it: they must not change the text size of Crude.
func (s *Screen) TouchArea() (area ui.Rect, columns, rows bool) {
	if s.visible.Empty() {
		return s.viewport, false, false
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

// TouchPinch implements ui.TouchSurface. Size and place change together, so
// only the end can meet an edge of the picture.
func (s *Screen) TouchPinch(factor, x, y, columns, rows float64) bool {
	if factor == 1 {
		return s.TouchMove(columns, rows)
	}
	return s.zoomMoving(s.effectiveZoom()*factor, x, y, x+columns, y+rows) || s.TouchMove(columns, rows)
}

// TouchPlane implements ui.TouchPlaner. The viewer has the whole picture, so
// it shows every size and part of it sharply without the shell. Lengths are
// cells of the source at the current size.
func (s *Screen) TouchPlane() (ui.TouchPlane, bool) {
	if s.graphics != tea.ImageKitty || s.visible.Empty() || !s.resource.Supports(s.graphics) || s.cellWidth <= 0 || s.cellHeight <= 0 {
		return ui.TouchPlane{}, false
	}
	src, v, r := s.img.Bounds(), s.viewport, s.virtual
	cw, ch := float64(s.cellWidth), float64(s.cellHeight)
	fit := s.scale / s.effectiveZoom()
	w, h := max(r.W, v.W), max(r.H, v.H)
	p := ui.TouchPlane{Owner: fmt.Sprint(s.resource.ID()), Layout: fmt.Sprintf("%d %.6f %d %d", s.resource.ID(), s.scale, v.W, v.H),
		Scale: s.scale, Min: fit * s.minZoom, Max: fit * s.maxZoom, Fit: fit, Actual: 1,
		X: float64(max(0, v.X-r.X)), Y: float64(max(0, v.Y-r.Y)), W: float64(w), H: float64(h),
		Ready: s.placement.Image != nil}
	// The terminal fits the picture into its cells and keeps its aspect.
	k := math.Min(float64(r.W)*cw/float64(src.Dx()), float64(r.H)*ch/float64(src.Dy()))
	p.PictureW, p.PictureH = float64(src.Dx())*k/cw, float64(src.Dy())*k/ch
	p.Pictures = []ui.PlanePicture{{Image: s.resource.ID(), X: p.X + float64(r.X-v.X) + (float64(r.W)-p.PictureW)/2,
		Y: p.Y + float64(r.Y-v.Y) + (float64(r.H)-p.PictureH)/2, W: p.PictureW, H: p.PictureH}}
	return p, true
}

// TouchLook implements ui.TouchPlaner. There is nothing to prepare.
func (s *Screen) TouchLook(_, _, _, _, _ float64) {}

// TouchSettled implements ui.TouchPlaner. The next fingers start from the
// whole cells that the viewer shows at rest.
func (s *Screen) TouchSettled() bool {
	if s.virtual.Empty() {
		return false
	}
	if zoom := s.effectiveZoom(); zoom != 1 && math.Abs(zoom-1) < fitSnap {
		s.zoom, s.centerX, s.centerY = 1, .5, .5
		s.refresh()
		return true
	}
	if s.virtual.W > s.viewport.W {
		s.centerX = (float64(s.viewport.X-s.virtual.X) + float64(s.viewport.W)/2) / float64(s.virtual.W)
	}
	if s.virtual.H > s.viewport.H {
		s.centerY = (float64(s.viewport.Y-s.virtual.Y) + float64(s.viewport.H)/2) / float64(s.virtual.H)
	}
	return false
}
