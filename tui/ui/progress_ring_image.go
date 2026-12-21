package ui

import (
	"context"
	"errors"
	"image"
	"image/color"
	"math"

	"crude/tui/cell"
	"crude/tui/rendering"
)

// The native ring uses the middle of the rail button. The transparent
// margins let the circle cross both row boundaries without being clipped.
const (
	RingColumns = 4
	RingRows    = 3
)

// RingImage is the complete, immutable input to one progress ring drawing.
// The background stays transparent so the terminal can composite the same
// picture over the rail, hover or selection color.
type RingImage struct {
	Graphics  ImageGraphics
	Ink, Star cell.Color
	Percent   int
	Outline   bool
	// DisplayAspect is the cell's height/width on displays which scale
	// virtual pixels to the font. Zero keeps square pixels.
	DisplayAspect float64
	// IconCenter is the center of the rail glyph in cells from its origin,
	// after the left padding. Zero uses a single-cell glyph.
	IconCenter float64
}

// Draw rasterizes the star and the arc together at the terminal's measured
// resolution. Run it on a picture worker, not during paint.
func (r RingImage) Draw(ctx context.Context) (*image.NRGBA, error) {
	cw, ch := r.Graphics.CellWidth, r.Graphics.CellHeight
	if cw <= 0 || ch <= 0 || cw > 128 || ch > 128 || min(3*cw, ch) < 10 {
		return nil, errors.New("unsupported ring cell size")
	}
	w, h := RingColumns*cw, RingRows*ch
	canvas := image.NewNRGBA(image.Rect(0, 0, w, h))
	ink, star := rendering.CellPixelColor(r.Ink), rendering.CellPixelColor(r.Star)
	scaleY := 1.0
	if r.DisplayAspect > 0 {
		scaleY = r.DisplayAspect * float64(cw) / float64(ch)
	}
	// One cell of padding precedes the glyph. The ring and both phases
	// of the star always share this center, independent of the reading.
	center := r.IconCenter
	if !(center >= .45 && center <= 1) {
		center = .5
	}
	cx, cy := (1+center)*float64(cw), float64(h)/2
	size := min(2.65*float64(cw), 1.25*float64(ch)*scaleY)
	// Keep the full circumference on one pair of radii. A narrower dim
	// track makes the silhouette look pinched at the ends of the arc.
	half := size * .035
	radius := size*.49 - half
	arm := size * .305
	// Inset the end points by a cap radius. A nearly full arc must still
	// leave a gap; a very short reading is a single round dot.
	percent := min(100, max(0, r.Percent))
	sweep := 2 * math.Pi * float64(percent) / 100
	inset := min(sweep/2, math.Asin(half/radius))
	startX, startY := math.Sincos(inset)
	endX, endY := math.Sincos(sweep - inset)
	sq := func(x float64) float64 { return x * x }
	coverage := func(x, y float64) (arc, spark int) {
		d := math.Sqrt(x*x + y*y)
		if d <= arm {
			// Four tapered points, with a cutout on the activity phase.
			u, v := math.Abs(x), math.Abs(y)
			// A finite tip slope keeps the points visible at text sizes.
			shape := u + v + 2.2*u*v/arm
			if shape <= arm && (!r.Outline || shape > arm*.56) {
				return 0, 255
			}
		}
		if math.Abs(d-radius) > half {
			return 0, 0
		}
		if percent > 0 {
			angle := math.Atan2(x, -y)
			if angle < 0 {
				angle += 2 * math.Pi
			}
			if percent == 100 || angle >= inset && angle <= sweep-inset ||
				sq(x-radius*startX)+sq(y+radius*startY) <= sq(half) ||
				sq(x-radius*endX)+sq(y+radius*endY) <= sq(half) {
				return 255, 0
			}
		}
		return 112, 0
	}
	// Average subpixel coverage, not the colors of the surrounding cells.
	// This keeps the arc smooth even when the diameter is an odd pixel count.
	const samples = 8
	// Skip the transparent margins instead of sampling every pixel of
	// the three-row placement.
	outer := radius + half
	x0, x1 := max(0, int(cx-outer)), min(w, int(math.Ceil(cx+outer)))
	y0, y1 := max(0, int(cy-outer/scaleY)), min(h, int(math.Ceil(cy+outer/scaleY)))
	for y := y0; y < y1; y++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for x := x0; x < x1; x++ {
			var a, s int
			for j := range samples {
				dy := float64(y) + (float64(j)+.5)/samples - cy
				for i := range samples {
					dx := float64(x) + (float64(i)+.5)/samples - cx
					arc, spark := coverage(dx, dy*scaleY)
					a, s = a+arc, s+spark
				}
			}
			if weight := a + s; weight != 0 {
				mix := func(u, v uint8) uint8 { return uint8((a*int(u) + s*int(v)) / weight) }
				canvas.SetNRGBA(x, y, color.NRGBA{R: mix(ink.R, star.R), G: mix(ink.G, star.G), B: mix(ink.B, star.B),
					A: uint8((weight + samples*samples/2) / (samples * samples))})
			}
		}
	}
	return canvas, nil
}
