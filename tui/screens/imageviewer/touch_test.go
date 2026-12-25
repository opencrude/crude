package imageviewer

import (
	"image"
	"math"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/ui"
)

// phonePhoto shows a photo on a phone of 45 columns.
func phonePhoto(t *testing.T, w, h int) *Screen {
	t.Helper()
	s := NewWithID(nil, "pane/photo")
	s.SetImageGraphics(tea.ImageKitty, 23, 42)
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	s.SetImage(img, tea.NewTerminalImage([]byte("png"), img))
	host := ui.NewHost(nil, s)
	host.SetPhoneScreen(true)
	host.SetCoarsePointer(true)
	host.SetViewer(true)
	host.Resize(45, 34)
	host.Layout()
	return s
}

// source is the place in the picture, as parts of it, that the plane shows at
// a cell of the view.
func source(t *testing.T, s *Screen, x, y float64) (float64, float64) {
	t.Helper()
	p, ok := s.TouchPlane()
	if !ok || len(p.Pictures) != 1 {
		t.Fatal("the picture has no plane")
	}
	pic := p.Pictures[0]
	return (p.X + x - pic.X) / pic.W, (p.Y + y - pic.Y) / pic.H
}

// A picture of any shape stays under two fingers, and the plane says exactly
// where the terminal draws it.
func TestAPinchHoldsThePicture(t *testing.T) {
	for _, size := range []image.Point{{3000, 3002}, {4000, 900}, {600, 2400}} {
		s := phonePhoto(t, size.X, size.Y)
		p, _ := s.TouchPlane()
		if p.Scale != p.Fit || p.X != 0 || p.Y != 0 || p.PictureW > float64(s.viewport.W)+.01 || p.PictureH > float64(s.viewport.H)+.01 {
			t.Fatalf("%v does not fit at first: %+v", size, p)
		}
		pic := p.Pictures[0]
		if math.Abs(pic.X-float64(s.virtual.X-s.viewport.X)) > 1 || math.Abs(pic.Y-float64(s.virtual.Y-s.viewport.Y)) > 1 {
			t.Fatalf("%v is drawn at %v, the plane has it at %.2f, %.2f", size, s.virtual, pic.X, pic.Y)
		}
		x, y := float64(s.viewport.W)/2+.3, float64(s.viewport.H)/2-.4
		for _, step := range []struct{ factor, columns, rows float64 }{{6, -1.5, 2.2}, {1.7, 3.2, -2.5}, {.8, 1.1, 1.9}} {
			fx, fy := source(t, s, x, y)
			s.TouchPinch(step.factor, x+float64(s.viewport.X), y+float64(s.viewport.Y), step.columns, step.rows)
			s.TouchSettled()
			gx, gy := source(t, s, x+step.columns, y+step.rows)
			p, _ := s.TouchPlane()
			// A side that fits the view stays in its middle.
			dx, dy := (gx-fx)*p.PictureW, (gy-fy)*p.PictureH
			if math.Abs(dx) > .8 && s.virtual.W > s.viewport.W || math.Abs(dy) > .8 && s.virtual.H > s.viewport.H {
				t.Fatalf("%v %+v: the picture slipped %.2f by %.2f cells", size, step, dx, dy)
			}
		}
		// Almost the whole picture is the whole picture.
		s.TouchPinch(1.02/s.effectiveZoom(), x, y, 0, 0)
		s.TouchSettled()
		if s.effectiveZoom() != 1 {
			t.Fatalf("a zoom to 102%% of the whole picture stays at %v", s.effectiveZoom())
		}
	}
}
