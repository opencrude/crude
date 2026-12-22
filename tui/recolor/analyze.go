package recolor

import (
	"image"
	"math"
)

// Analysis describes a picture as Dark Reader's analyzeImage does, from a
// sample of at most 32 × 32 pixels taken without smoothing.
type Analysis struct {
	// Dark, Light and Transparent are Dark Reader's verdicts: at least
	// 70% of the opaque samples are dark or light, or at least 10% of all
	// samples are transparent. Large is more than 512 × 512 pixels.
	Dark, Light, Transparent, Large bool
	// Solid is an opaque picture of one lightness.
	Solid bool
	// Backdrop is a picture whose edges are white, such as an object
	// photographed or rendered on white paper.
	Backdrop bool
	// DarkShare and LightShare are the opaque samples that are dark (below
	// 40% lightness) or light (above 70%).
	DarkShare, LightShare float64
	// Richness is the share of the opaque samples that fall in a color
	// bucket of their own, at 16 levels a channel. Drawings, plots and
	// scanned pages reuse a few flat colors; photographs rarely repeat one.
	Richness float64
	// Gradual is the share of the color changes between neighboring
	// pixels that are gradual. Shading and photographs change gradually;
	// drawings, text and plots change in steps between flat areas.
	Gradual float64
	opaque  int
}

// Dark Reader's thresholds (src/inject/dynamic-theme/image.ts).
const (
	maxAnalysisPixels   = 32 * 32
	largeImagePixels    = 512 * 512
	transparentAlpha    = 0.05
	darkLightness       = 0.4
	lightLightness      = 0.7
	darkImageShare      = 0.7
	lightImageShare     = 0.7
	transparentShare    = 0.1
	solidLightnessRange = 0.1
)

// photoRichness and photoGradual separate photographs and renderings from
// pictures drawn with flat colors. Plots, diagrams and scanned pages
// measure below both; a rendered object on white paper shades gradually.
const (
	photoRichness = 0.2
	photoGradual  = 0.62
)

// Analyze samples the visible part of a picture. Only the picture's own
// edges count as border evidence, not the edge of a cropped PDF strip.
func Analyze(img image.Image, box image.Rectangle) Analysis {
	r := box.Intersect(img.Bounds())
	sw, sh := r.Dx(), r.Dy()
	if sw <= 0 || sh <= 0 {
		return Analysis{}
	}
	k := math.Min(1, math.Sqrt(float64(maxAnalysisPixels)/float64(sw*sh)))
	w, h := max(1, int(math.Ceil(float64(sw)*k))), max(1, int(math.Ceil(float64(sh)*k)))
	var a Analysis
	a.Large = sw*sh > largeImagePixels
	transparent, dark, light := 0, 0, 0
	minL, maxL := 1.0, 0.0
	allOpaque := true
	var buckets [4096]uint16
	used := 0
	gradual, steps := 0, 0
	border, white := 0, 0
	neighbor := func(r0, g0, b0, a0 uint8, x, y int) {
		r1, g1, b1, a1 := pixel(img, x, y)
		if a0 < 250 || a1 < 250 {
			return
		}
		d := max(absDiff(r0, r1), absDiff(g0, g1), absDiff(b0, b1))
		switch {
		case d <= flatStep:
		case d <= gradualStep:
			gradual++
		default:
			steps++
		}
	}
	// A smooth gradient can change by less than one level per pixel.
	// Measure across a fraction of a sample cell, not just the next pixel.
	dx, dy := max(1, sw/96), max(1, sh/96)
	for y := range h {
		sy := r.Min.Y + min(sh-1, int(float64(y)*float64(sh)/float64(h)))
		for x := range w {
			sx := r.Min.X + min(sw-1, int(float64(x)*float64(sw)/float64(w)))
			cr, cg, cb, ca := pixel(img, sx, sy)
			if ca != 255 {
				allOpaque = false
			}
			if sx+dx < r.Max.X {
				neighbor(cr, cg, cb, ca, sx+dx, sy)
			}
			if sy+dy < r.Max.Y {
				neighbor(cr, cg, cb, ca, sx, sy+dy)
			}
			if x == 0 && r.Min.X == box.Min.X || y == 0 && r.Min.Y == box.Min.Y ||
				x == w-1 && r.Max.X == box.Max.X || y == h-1 && r.Max.Y == box.Max.Y {
				border++
				if ca == 255 && whitePaper(cr, cg, cb) {
					white++
				}
			}
			if float64(ca)/255 < transparentAlpha {
				transparent++
				continue
			}
			a.opaque++
			l := (0.2126*float64(cr) + 0.7152*float64(cg) + 0.0722*float64(cb)) / 255
			if l < darkLightness {
				dark++
			}
			if l > lightLightness {
				light++
			}
			minL, maxL = math.Min(minL, l), math.Max(maxL, l)
			bucket := int(cr>>4)<<8 | int(cg>>4)<<4 | int(cb>>4)
			if buckets[bucket] == 0 {
				used++
			}
			buckets[bucket]++
		}
	}
	total := w * h
	a.Transparent = float64(transparent)/float64(total) >= transparentShare
	if a.opaque == 0 {
		return a
	}
	a.DarkShare = float64(dark) / float64(a.opaque)
	a.LightShare = float64(light) / float64(a.opaque)
	a.Dark = a.DarkShare >= darkImageShare
	a.Light = a.LightShare >= lightImageShare
	a.Solid = allOpaque && maxL-minL < solidLightnessRange
	a.Richness = float64(used) / float64(a.opaque)
	a.Backdrop = border > 0 && float64(white)/float64(border) >= backdropBorder && a.LightShare >= 0.3
	if gradual+steps > 0 {
		a.Gradual = float64(gradual) / float64(gradual+steps)
	}
	return a
}

// Neighboring pixels that differ by at most flatStep in every channel are
// flat; up to gradualStep the change is gradual, beyond it a step.
const (
	flatStep    = 6
	gradualStep = 40
)

func absDiff(a, b uint8) int {
	if a > b {
		return int(a - b)
	}
	return int(b - a)
}

// pixel reads one non-premultiplied pixel, fast for the common formats.
func pixel(img image.Image, x, y int) (r, g, b, a uint8) {
	switch p := img.(type) {
	case *image.NRGBA:
		i := p.PixOffset(x, y)
		return p.Pix[i], p.Pix[i+1], p.Pix[i+2], p.Pix[i+3]
	case *image.RGBA:
		i := p.PixOffset(x, y)
		a = p.Pix[i+3]
		if a == 0 {
			return 0, 0, 0, 0
		}
		un := func(v uint8) uint8 { return uint8(min(255, (uint32(v)*255+uint32(a)/2)/uint32(a))) }
		return un(p.Pix[i]), un(p.Pix[i+1]), un(p.Pix[i+2]), a
	}
	cr, cg, cb, ca := img.At(x, y).RGBA()
	if ca == 0 {
		return 0, 0, 0, 0
	}
	return uint8(cr * 0xffff / ca >> 8), uint8(cg * 0xffff / ca >> 8), uint8(cb * 0xffff / ca >> 8), uint8(ca >> 8)
}

// ForPaper reports whether a picture was made for white paper, so the
// theme's filter applies. It follows Dark Reader's choices for images:
// invert a light opaque picture, or a solid one, and dark ink on a
// transparent ground. Crude also inverts transparent pictures with more
// dark ink than light content, such as black text beside pale boxes, and
// keeps photographs as they are. A vector drawing is never a photograph.
func (a Analysis) ForPaper(vector bool) bool {
	if a.opaque == 0 {
		return false
	}
	if a.Transparent {
		return a.Dark || a.DarkShare >= 0.25 && a.DarkShare >= a.LightShare
	}
	return a.Light && (a.Solid || vector || !a.Photo())
}

// Photo reports whether a picture looks like a photograph or a rendering:
// its colors rarely repeat, or most of its changes are gradual shading.
func (a Analysis) Photo() bool {
	return a.opaque > 0 && !a.Solid && (a.Richness >= photoRichness || a.Gradual >= photoGradual)
}
