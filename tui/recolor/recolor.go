// Package recolor adapts pictures and colors made for white paper to a
// dark theme, so a document never flashes a white page in a dark pane.
//
// It ports the color algorithms of Dark Reader
// (https://github.com/darkreader/darkreader, MIT License): the HSL
// conversions of src/utils/color.ts, the dynamic background, text and
// border functions of src/inject/dynamic-theme/modify-colors.ts and the image analysis
// of src/inject/dynamic-theme/image.ts. Crude anchors both to the theme:
// Dark Reader's poles are the theme's background and text colors, and the
// filter maps white paper to the panel background and black ink to the
// primary text color, so an adapted page sits seamlessly in its pane.
//
// Photographs keep their colors, as Word and Chrome's automatic dark mode
// keep them: only drawings, scans and plots made for paper change.
package recolor

import (
	"encoding/binary"
	"image"
	"image/color"
	"math"
	"strconv"
)

// Theme is the dark surface that pictures adapt to.
type Theme struct {
	// Paper is the surface behind the picture: the pane's background.
	Paper color.NRGBA
	// Ink is the primary text color.
	Ink color.NRGBA
}

// NewTheme returns the theme of a background and a text color. Either may
// be nil; the result then does not adapt.
func NewTheme(paper, ink color.Color) Theme {
	if paper == nil || ink == nil {
		return Theme{}
	}
	p := color.NRGBAModel.Convert(paper).(color.NRGBA)
	i := color.NRGBAModel.Convert(ink).(color.NRGBA)
	p.A, i.A = 255, 255
	return Theme{Paper: p, Ink: i}
}

// Dark reports whether pictures made for paper need adaptation: the
// background is dark and the text is lighter than it.
func (t Theme) Dark() bool {
	return t.Paper.A != 0 && lightness(t.Paper) < 0.5 && lightness(t.Ink) > lightness(t.Paper)
}

// Key identifies the theme in a cache key. It is empty for a theme that
// does not adapt.
func (t Theme) Key() string {
	if !t.Dark() {
		return ""
	}
	return hex(t.Paper) + hex(t.Ink)
}

func hex(c color.NRGBA) string {
	v := uint32(c.R)<<16 | uint32(c.G)<<8 | uint32(c.B)
	s := strconv.FormatUint(uint64(v), 16)
	for len(s) < 6 {
		s = "0" + s
	}
	return s
}

// lightness is Dark Reader's sRGB lightness (getSRGBLightness).
func lightness(c color.NRGBA) float64 {
	return (0.2126*float64(c.R) + 0.7152*float64(c.G) + 0.0722*float64(c.B)) / 255
}

// Filter maps the colors of a picture made for paper onto a dark theme.
// Neutral tones use the theme's paper and ink. Chromatic ink uses one
// lightness change across all channels so the hue cannot flip or clip.
type Filter struct {
	// lift maps the inverted value 0..255 of each channel onto the
	// theme: 0 to paper, 255 to ink.
	lift [3][256]uint8
	ok   bool
}

// Filter returns the theme's filter. A theme that does not adapt returns
// a filter that changes nothing.
func (t Theme) Filter() *Filter {
	f := &Filter{ok: t.Dark()}
	if !f.ok {
		return f
	}
	paper := [3]float64{float64(t.Paper.R), float64(t.Paper.G), float64(t.Paper.B)}
	ink := [3]float64{float64(t.Ink.R), float64(t.Ink.G), float64(t.Ink.B)}
	for c := range 3 {
		for v := range 256 {
			f.lift[c][v] = uint8(math.Round(paper[c] + (ink[c]-paper[c])*float64(v)/255))
		}
	}
	return f
}

// Active reports whether the filter changes colors.
func (f *Filter) Active() bool { return f != nil && f.ok }

// RGB filters one opaque color.
func (f *Filter) RGB(r, g, b uint8) (uint8, uint8, uint8) {
	if !f.Active() {
		return r, g, b
	}
	lo, hi := int(min(r, g, b)), int(max(r, g, b))
	if hi == lo {
		return f.lift[0][255-r], f.lift[1][255-r], f.lift[2][255-r]
	}
	// Reflect HSL lightness without a round trip through floating point.
	// [lo, hi] becomes [255-hi, 255-lo], preserving all channel differences.
	shift := 255 - hi - lo
	red, green, blue := int(r)+shift, int(g)+shift, int(b)+shift
	// Saturated blues and reds can still be nearly invisible. Lift toward
	// white along the same hue, in proportion to the ink coverage. Thus a
	// pale antialiased edge does not acquire a bright fringe.
	luma := (54*red + 183*green + 19*blue) >> 8
	if floor := (255 - lo) * 5 / 8; luma < floor {
		k := (floor - luma) * 256 / (255 - luma)
		red += (255 - red) * k >> 8
		green += (255 - green) * k >> 8
		blue += (255 - blue) * k >> 8
	}
	if chroma := hi - lo; chroma < 32 {
		// Blend almost-neutral ink smoothly into the theme's gray ramp.
		t := 255 - (hi+lo)/2
		red += (int(f.lift[0][t]) - red) * (32 - chroma) / 32
		green += (int(f.lift[1][t]) - green) * (32 - chroma) / 32
		blue += (int(f.lift[2][t]) - blue) * (32 - chroma) / 32
	}
	return uint8(red), uint8(green), uint8(blue)
}

// Color filters a color and keeps its alpha.
func (f *Filter) Color(c color.Color) color.NRGBA {
	n := color.NRGBAModel.Convert(c).(color.NRGBA)
	n.R, n.G, n.B = f.RGB(n.R, n.G, n.B)
	return n
}

// NRGBA filters the pixels of img inside r in place and keeps their alpha.
func (f *Filter) NRGBA(img *image.NRGBA, r image.Rectangle) {
	if !f.Active() || img == nil {
		return
	}
	r = r.Intersect(img.Rect)
	for y := r.Min.Y; y < r.Max.Y; y++ {
		row := img.Pix[img.PixOffset(r.Min.X, y):][:r.Dx()*4]
		for i := 0; i < len(row); i += 4 {
			if row[i+3] != 0 {
				row[i], row[i+1], row[i+2] = f.RGB(row[i], row[i+1], row[i+2])
			}
		}
	}
}

// RGBA filters the premultiplied pixels of img inside r in place. Pages are
// mostly runs of one color, so a pixel like the one before it costs no work.
func (f *Filter) RGBA(img *image.RGBA, r image.Rectangle) {
	if !f.Active() || img == nil {
		return
	}
	r = r.Intersect(img.Rect)
	var was, is uint32 // the last pixel, and what it became
	for y := r.Min.Y; y < r.Max.Y; y++ {
		row := img.Pix[img.PixOffset(r.Min.X, y):][:r.Dx()*4]
		for i := 0; i < len(row); i += 4 {
			pixel := binary.NativeEndian.Uint32(row[i:])
			if pixel == was {
				binary.NativeEndian.PutUint32(row[i:], is)
				continue
			}
			a := row[i+3]
			switch a {
			case 0:
			case 255:
				row[i], row[i+1], row[i+2] = f.RGB(row[i], row[i+1], row[i+2])
			default:
				un := func(v uint8) uint8 { return uint8(min(255, (uint32(v)*255+uint32(a)/2)/uint32(a))) }
				pr, pg, pb := f.RGB(un(row[i]), un(row[i+1]), un(row[i+2]))
				pre := func(v uint8) uint8 { return uint8((uint32(v)*uint32(a) + 127) / 255) }
				row[i], row[i+1], row[i+2] = pre(pr), pre(pg), pre(pb)
			}
			was, is = pixel, binary.NativeEndian.Uint32(row[i:])
		}
	}
}

// RGBAExcept filters the premultiplied pixels of img inside r, except the
// rectangles in keep, which stay as they are.
func (f *Filter) RGBAExcept(img *image.RGBA, r image.Rectangle, keep []image.Rectangle) {
	if len(keep) == 0 {
		f.RGBA(img, r)
		return
	}
	r = r.Intersect(img.Rect)
	for y := r.Min.Y; y < r.Max.Y; y++ {
		x := r.Min.X
		for x < r.Max.X {
			// The next kept span on this row.
			next, end := r.Max.X, r.Max.X
			for _, k := range keep {
				if y < k.Min.Y || y >= k.Max.Y || k.Max.X <= x || k.Min.X >= r.Max.X {
					continue
				}
				if start := max(k.Min.X, x); start < next {
					next, end = start, k.Max.X
				} else if start == next {
					end = max(end, k.Max.X)
				}
			}
			if next > x {
				f.RGBA(img, image.Rect(x, y, next, y+1))
			}
			x = max(next, min(end, r.Max.X))
			if next == r.Max.X {
				break
			}
		}
	}
}
