// Package recolor adapts pictures and colors made for white paper to a
// dark theme, so a document never flashes a white page in a dark pane.
//
// It ports the color algorithms of Dark Reader
// (https://github.com/darkreader/darkreader, MIT License): the HSL
// conversions of src/utils/color.ts, the dynamic background, text and
// border functions of src/inject/dynamic-theme/modify-colors.ts, the dark
// filter matrix of src/generators/utils/matrix.ts and the image analysis
// of src/inject/dynamic-theme/image.ts. Crude anchors both to the theme:
// Dark Reader's poles are the theme's background and text colors, and the
// filter maps white paper to the panel background and black ink to the
// primary text color, so an adapted page sits seamlessly in its pane.
//
// Photographs keep their colors, as Word and Chrome's automatic dark mode
// keep them: only drawings, scans and plots made for paper change.
package recolor

import (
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
// It is Dark Reader's dark filter, invertNHue: invert the lightness and
// keep the hue, clamped as applyColorMatrix clamps. Its black and white
// then map to the theme's paper and ink.
type Filter struct {
	theme Theme
	// lift maps the inverted value 0..255 of each channel onto the
	// theme: 0 to paper, 255 to ink.
	lift [3][256]uint8
	ok   bool
}

// invertNHue is Dark Reader's matrix in thousandths. Each row adds 1.
var invertNHue = [3][3]int32{
	{333, -667, -667},
	{-667, 333, -667},
	{-667, -667, 333},
}

// Filter returns the theme's filter. A theme that does not adapt returns
// a filter that changes nothing.
func (t Theme) Filter() *Filter {
	f := &Filter{theme: t, ok: t.Dark()}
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
	in := [3]int32{int32(r), int32(g), int32(b)}
	var out [3]uint8
	for c := range 3 {
		m := invertNHue[c]
		v := (m[0]*in[0]+m[1]*in[1]+m[2]*in[2])/1000 + 255
		out[c] = f.lift[c][min(255, max(0, v))]
	}
	return out[0], out[1], out[2]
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

// RGBA filters the premultiplied pixels of img inside r in place.
func (f *Filter) RGBA(img *image.RGBA, r image.Rectangle) {
	if !f.Active() || img == nil {
		return
	}
	r = r.Intersect(img.Rect)
	for y := r.Min.Y; y < r.Max.Y; y++ {
		row := img.Pix[img.PixOffset(r.Min.X, y):][:r.Dx()*4]
		for i := 0; i < len(row); i += 4 {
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

// RGBAMask filters the premultiplied pixels of img inside r whose entry in
// mask, a row-major r.Dx() × r.Dy() grid, is set.
func (f *Filter) RGBAMask(img *image.RGBA, r image.Rectangle, mask []bool) {
	if !f.Active() || img == nil || len(mask) < r.Dx()*r.Dy() {
		return
	}
	for y := r.Min.Y; y < r.Max.Y; y++ {
		row := mask[(y-r.Min.Y)*r.Dx():][:r.Dx()]
		for x, on := range row {
			if on && image.Pt(r.Min.X+x, y).In(img.Rect) {
				f.RGBA(img, image.Rect(r.Min.X+x, y, r.Min.X+x+1, y+1))
			}
		}
	}
}
