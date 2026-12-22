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
		if img.Bounds().Dx() != 36 || img.Bounds().Dy() != 63 || img.NRGBAAt(0, 0).A != 0 {
			t.Fatalf("wrong rail canvas: %v", img.Bounds())
		}
		if got := img.NRGBAAt(13, 31); got.A != 255 || got.R != rendering.CellPixelColor(r.Star).R {
			t.Fatalf("star center = %+v", got)
		}
		// Points midway around the four quadrants, starting at upper right.
		for i, point := range [][2]int{{21, 23}, {21, 39}, {5, 39}, {5, 23}} {
			alpha := img.NRGBAAt(point[0], point[1]).A
			if alpha == 0 || (alpha > 150) != (percent > i*25) {
				t.Fatalf("%d%%: quadrant %d has alpha %d", percent, i, alpha)
			}
		}
		if percent == 100 {
			// Four equally long wings, separated from the ring by clear air.
			for _, dir := range [][2]int{{1, 0}, {-1, 0}, {0, 1}, {0, -1}} {
				at := func(n int) uint8 { return img.NRGBAAt(13+dir[0]*n, 31+dir[1]*n).A }
				if at(6) < 160 || at(9) != 0 || at(11) < 180 {
					t.Fatalf("short or merged wing %v: %d, %d, %d", dir, at(6), at(9), at(11))
				}
			}
			levels := map[uint8]bool{}
			for y := range 63 {
				for x := range 27 {
					a := img.NRGBAAt(x, y).A
					levels[a] = true
					if a != img.NRGBAAt(26-x, y).A || a != img.NRGBAAt(x, 62-y).A {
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
	if err != nil || img.NRGBAAt(13, 31).A != 0 || img.NRGBAAt(13, 27).A == 0 {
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
	r := RingImage{Graphics: ImageGraphics{CellWidth: 10, CellHeight: 20}, IconCenter: .8, DisplayAspect: 2.2, Percent: 100}
	img, err := r.Draw(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// The outer ring's second moments are equal in display pixels, not in
	// the virtual 10×20 grid. Ignore the star in the center.
	var horizontal, vertical float64
	for y := range 60 {
		for x := range 40 {
			dx, dy := float64(x)-17.5, (float64(y)-29.5)*1.1
			if dx*dx+dy*dy > 90 {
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

func TestRingImageStaysOnTheRailAxis(t *testing.T) {
	// The face can paint a 19px icon on a 12px advance, or fit it in one cell.
	for _, center := range []float64{.5, .8, 1} {
		for _, outline := range []bool{false, true} {
			r := RingImage{Graphics: ImageGraphics{CellWidth: 12, CellHeight: 26}, IconCenter: center, Outline: outline, Percent: 38}
			img, err := r.Draw(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			x0, y0, x1, y1 := img.Rect.Dx(), img.Rect.Dy(), 0, 0
			for y := range img.Rect.Dy() {
				for x := range img.Rect.Dx() {
					if img.NRGBAAt(x, y).A > 48 {
						x0, y0, x1, y1 = min(x0, x), min(y0, y), max(x1, x+1), max(y1, y+1)
					}
				}
			}
			dx := float64(x0+x1)/2 - 12*(1+center)
			if dx < -0.5 || dx > 0.5 || y0+y1 != 78 || x1-x0 < 30 || x1-x0 > 33 || y1-y0 < 30 || y1-y0 > 33 {
				t.Fatalf("axis %.2f outline %v: bounds %d,%d to %d,%d", center, outline, x0, y0, x1, y1)
			}
		}
	}
}
