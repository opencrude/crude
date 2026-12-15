package ui

import (
	"context"
	"errors"
	"testing"

	"crude/tui/rendering"
	"crude/tui/theme"
)

func TestRingImageHasSmoothCircularTrackAndClockwiseArc(t *testing.T) {
	tokens := NewTokenSet(theme.DefaultDark())
	r := RingImage{Graphics: ImageGraphics{CellWidth: 9, CellHeight: 21},
		Ink: tokens.Color(ColorAccent2), Star: tokens.Color(ColorFg)}
	for _, percent := range []int{0, 25, 50, 75, 100} {
		r.Percent = percent
		img, err := r.Draw(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if img.Bounds().Dx() != 27 || img.Bounds().Dy() != 21 || img.NRGBAAt(0, 0).A != 0 {
			t.Fatalf("wrong three-cell canvas: %v", img.Bounds())
		}
		if got := img.NRGBAAt(13, 10); got.A != 255 || got.R != rendering.CellPixelColor(r.Star).R {
			t.Fatalf("star center = %+v", got)
		}
		// Points midway around the four quadrants, starting at upper right.
		for i, point := range [][2]int{{20, 3}, {20, 17}, {6, 17}, {6, 3}} {
			alpha := img.NRGBAAt(point[0], point[1]).A
			if alpha == 0 || (alpha > 150) != (percent > i*25) {
				t.Fatalf("%d%%: quadrant %d has alpha %d", percent, i, alpha)
			}
		}
		if percent == 100 {
			// Four equally long wings, separated from the ring by clear air.
			for _, dir := range [][2]int{{1, 0}, {-1, 0}, {0, 1}, {0, -1}} {
				at := func(n int) uint8 { return img.NRGBAAt(13+dir[0]*n, 10+dir[1]*n).A }
				if at(6) < 160 || at(8) != 0 || at(9) < 180 {
					t.Fatalf("short or merged wing %v: %d, %d, %d", dir, at(6), at(8), at(9))
				}
			}
			levels := map[uint8]bool{}
			for y := range 21 {
				for x := range 27 {
					a := img.NRGBAAt(x, y).A
					levels[a] = true
					if a != img.NRGBAAt(26-x, y).A || a != img.NRGBAAt(x, 20-y).A {
						t.Fatalf("off-center ring at %d,%d", x, y)
					}
				}
			}
			if len(levels) < 12 {
				t.Fatalf("only %d edge coverage levels", len(levels))
			}
		}
	}
	r.Outline = true
	img, err := r.Draw(t.Context())
	if err != nil || img.NRGBAAt(13, 10).A != 0 || img.NRGBAAt(13, 6).A == 0 {
		t.Fatal("activity did not leave a hollow star inside the ring")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := r.Draw(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal("cancelled drawing finished")
	}
	r.Graphics.CellWidth = 1 << 29
	if _, err := r.Draw(t.Context()); err == nil {
		t.Fatal("unbounded canvas accepted")
	}
}

func TestRingImageStaysRoundOnVirtualPixels(t *testing.T) {
	r := RingImage{Graphics: ImageGraphics{CellWidth: 10, CellHeight: 20}, DisplayAspect: 2.1, Percent: 100}
	img, err := r.Draw(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// The outer ring's second moments are equal in display pixels, not in
	// the virtual 10×20 grid. Ignore the star in the center.
	var horizontal, vertical float64
	for y := range 20 {
		for x := range 30 {
			dx, dy := float64(x)-14.5, (float64(y)-9.5)*1.05
			if dx*dx+dy*dy > 64 {
				a := float64(img.NRGBAAt(x, y).A)
				horizontal += a * dx * dx
				vertical += a * dy * dy
			}
		}
	}
	if horizontal == 0 || vertical/horizontal < .98 || vertical/horizontal > 1.02 {
		t.Fatalf("unequal display radii: moments %f and %f", horizontal, vertical)
	}
}
