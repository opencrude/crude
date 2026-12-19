package recolor

import (
	"image/color"
	"math"
)

// These are Dark Reader's dynamic theme functions. Where a color's role is
// known, as in a diagram's style rules, each role keeps its contrast: a
// background is always dark, text always light and a border in between.
// The poles are the theme's background and text colors.

// Background adapts a fill or background color (modifyBgHSL).
func (t Theme) Background(c color.Color) color.NRGBA {
	return t.modify(c, func(v hsla) hsla { return modifyBgHSL(v, toHSL(t.Paper)) })
}

// Text adapts a text or foreground color (modifyFgHSL).
func (t Theme) Text(c color.Color) color.NRGBA {
	return t.modify(c, func(v hsla) hsla { return modifyFgHSL(v, toHSL(t.Ink)) })
}

// Border adapts a border or line color (modifyBorderHSL).
func (t Theme) Border(c color.Color) color.NRGBA {
	return t.modify(c, func(v hsla) hsla { return modifyBorderHSL(v, toHSL(t.Ink), toHSL(t.Paper)) })
}

func (t Theme) modify(c color.Color, fn func(hsla) hsla) color.NRGBA {
	n := color.NRGBAModel.Convert(c).(color.NRGBA)
	if !t.Dark() {
		return n
	}
	v := fn(toHSL(n))
	out := fromHSL(v)
	out.A = n.A
	return out
}

type hsla struct{ h, s, l float64 }

// scale is Dark Reader's linear map of x from one range to another.
func scale(x, inLow, inHigh, outLow, outHigh float64) float64 {
	return (x-inLow)*(outHigh-outLow)/(inHigh-inLow) + outLow
}

// toHSL is Dark Reader's rgbToHSL.
func toHSL(c color.NRGBA) hsla {
	r, g, b := float64(c.R)/255, float64(c.G)/255, float64(c.B)/255
	hi, lo := math.Max(r, math.Max(g, b)), math.Min(r, math.Min(g, b))
	chroma := hi - lo
	l := (hi + lo) / 2
	if chroma == 0 {
		return hsla{0, 0, l}
	}
	var h float64
	switch hi {
	case r:
		h = math.Mod((g-b)/chroma, 6)
	case g:
		h = (b-r)/chroma + 2
	default:
		h = (r-g)/chroma + 4
	}
	h *= 60
	if h < 0 {
		h += 360
	}
	return hsla{h, chroma / (1 - math.Abs(2*l-1)), l}
}

// fromHSL is Dark Reader's hslToRGB.
func fromHSL(v hsla) color.NRGBA {
	round := func(x float64) uint8 { return uint8(min(255, max(0, math.Round(x*255)))) }
	if v.s == 0 {
		g := round(v.l)
		return color.NRGBA{g, g, g, 255}
	}
	c := (1 - math.Abs(2*v.l-1)) * v.s
	x := c * (1 - math.Abs(math.Mod(v.h/60, 2)-1))
	m := v.l - c/2
	var r, g, b float64
	switch {
	case v.h < 60:
		r, g, b = c, x, 0
	case v.h < 120:
		r, g, b = x, c, 0
	case v.h < 180:
		r, g, b = 0, c, x
	case v.h < 240:
		r, g, b = 0, x, c
	case v.h < 300:
		r, g, b = x, 0, c
	default:
		r, g, b = c, 0, x
	}
	return color.NRGBA{round(r + m), round(g + m), round(b + m), 255}
}

const (
	maxBgLightness = 0.4
	minFgLightness = 0.55
)

func modifyBgHSL(v hsla, pole hsla) hsla {
	h, s, l := v.h, v.s, v.l
	dark := l < 0.5
	blue := h > 200 && h < 280
	neutral := s < 0.12 || l > 0.8 && blue
	if dark {
		lx := scale(l, 0, 0.5, 0, maxBgLightness)
		if neutral {
			return hsla{pole.h, pole.s, lx}
		}
		return hsla{h, s, lx}
	}
	lx := scale(l, 0.5, 1, maxBgLightness, pole.l)
	if neutral {
		return hsla{pole.h, pole.s, lx}
	}
	hx := h
	if h > 60 && h < 180 {
		if h > 120 {
			hx = scale(h, 120, 180, 135, 180)
		} else {
			hx = scale(h, 60, 120, 60, 105)
		}
	}
	// Lower the lightness of the lower yellow spectrum.
	if hx > 40 && hx < 80 {
		lx *= 0.75
	}
	return hsla{hx, s, lx}
}

func modifyBlueFgHue(h float64) float64 { return scale(h, 205, 245, 205, 220) }

func modifyFgHSL(v hsla, pole hsla) hsla {
	h, s, l := v.h, v.s, v.l
	light := l > 0.5
	neutral := l < 0.2 || s < 0.24
	blue := !neutral && h > 205 && h < 245
	if light {
		lx := scale(l, 0.5, 1, minFgLightness, pole.l)
		if neutral {
			return hsla{pole.h, pole.s, lx}
		}
		hx := h
		if blue {
			hx = modifyBlueFgHue(h)
		}
		return hsla{hx, s, lx}
	}
	if neutral {
		return hsla{pole.h, pole.s, scale(l, 0, 0.5, pole.l, minFgLightness)}
	}
	if blue {
		return hsla{modifyBlueFgHue(h), s, scale(l, 0, 0.5, pole.l, math.Min(1, minFgLightness+0.05))}
	}
	return hsla{h, s, scale(l, 0, 0.5, pole.l, minFgLightness)}
}

func modifyBorderHSL(v hsla, poleFg, poleBg hsla) hsla {
	h, s, l := v.h, v.s, v.l
	dark := l < 0.5
	if l < 0.2 || s < 0.24 {
		if dark {
			h, s = poleFg.h, poleFg.s
		} else {
			h, s = poleBg.h, poleBg.s
		}
	}
	return hsla{h, s, scale(l, 0, 1, 0.5, 0.2)}
}
