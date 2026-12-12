package scene3d

import (
	"image/color"
	"math"
	"strconv"
	"strings"
)

// cssColors is the subset of CSS color names that plots commonly use.
var cssColors = map[string]uint32{
	"black": 0x000000, "white": 0xffffff, "red": 0xff0000, "green": 0x008000, "blue": 0x0000ff,
	"yellow": 0xffff00, "cyan": 0x00ffff, "aqua": 0x00ffff, "magenta": 0xff00ff, "fuchsia": 0xff00ff,
	"orange": 0xffa500, "purple": 0x800080, "gray": 0x808080, "grey": 0x808080, "lightgray": 0xd3d3d3,
	"lightgrey": 0xd3d3d3, "darkgray": 0xa9a9a9, "darkgrey": 0xa9a9a9, "dimgray": 0x696969, "pink": 0xffc0cb,
	"brown": 0xa52a2a, "navy": 0x000080, "teal": 0x008080, "olive": 0x808000, "maroon": 0x800000,
	"lime": 0x00ff00, "silver": 0xc0c0c0, "gold": 0xffd700, "indigo": 0x4b0082, "violet": 0xee82ee,
	"coral": 0xff7f50, "salmon": 0xfa8072, "tomato": 0xff6347, "crimson": 0xdc143c, "turquoise": 0x40e0d0,
	"steelblue": 0x4682b4, "skyblue": 0x87ceeb, "royalblue": 0x4169e1, "darkblue": 0x00008b, "darkred": 0x8b0000,
	"darkgreen": 0x006400, "lightblue": 0xadd8e6, "lightgreen": 0x90ee90, "firebrick": 0xb22222,
	"orchid": 0xda70d6, "plum": 0xdda0dd, "khaki": 0xf0e68c, "beige": 0xf5f5dc, "ivory": 0xfffff0,
	"tan": 0xd2b48c, "chocolate": 0xd2691e, "sienna": 0xa0522d, "slategray": 0x708090, "slategrey": 0x708090,
	"dodgerblue": 0x1e90ff, "forestgreen": 0x228b22, "seagreen": 0x2e8b57, "darkorange": 0xff8c00,
	"deepskyblue": 0x00bfff, "mediumpurple": 0x9370db, "lightcoral": 0xf08080, "goldenrod": 0xdaa520,
	"darkviolet": 0x9400d3, "hotpink": 0xff69b4, "limegreen": 0x32cd32, "midnightblue": 0x191970,
	"cornflowerblue": 0x6495ed, "lightyellow": 0xffffe0, "whitesmoke": 0xf5f5f5,
}

// ParseColor reads a color as Plotly accepts it: a CSS name, #rgb, #rrggbb,
// #rrggbbaa, rgb(r, g, b), rgba(r, g, b, a) with numbers or percentages.
// The returned color is opaque; scenes do not draw transparency.
func ParseColor(s string) (color.RGBA, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	if v, ok := cssColors[s]; ok {
		return color.RGBA{R: uint8(v >> 16), G: uint8(v >> 8), B: uint8(v), A: 255}, true
	}
	if strings.HasPrefix(s, "#") {
		hex := s[1:]
		switch len(hex) {
		case 3, 4:
			v, err := strconv.ParseUint(hex[:3], 16, 16)
			if err != nil {
				return color.RGBA{}, false
			}
			r, g, b := uint8(v>>8&0xf), uint8(v>>4&0xf), uint8(v&0xf)
			return color.RGBA{R: r * 17, G: g * 17, B: b * 17, A: 255}, true
		case 6, 8:
			v, err := strconv.ParseUint(hex[:6], 16, 32)
			if err != nil {
				return color.RGBA{}, false
			}
			return color.RGBA{R: uint8(v >> 16), G: uint8(v >> 8), B: uint8(v), A: 255}, true
		}
		return color.RGBA{}, false
	}
	open, end := strings.IndexByte(s, '('), strings.LastIndexByte(s, ')')
	if open < 0 || end < open {
		return color.RGBA{}, false
	}
	switch strings.TrimSpace(s[:open]) {
	case "rgb", "rgba":
	default:
		return color.RGBA{}, false
	}
	parts := strings.FieldsFunc(s[open+1:end], func(r rune) bool { return r == ',' || r == ' ' || r == '/' })
	if len(parts) < 3 {
		return color.RGBA{}, false
	}
	var ch [3]uint8
	for i := range ch {
		p := parts[i]
		percent := strings.HasSuffix(p, "%")
		p = strings.TrimSuffix(p, "%")
		v, err := strconv.ParseFloat(p, 64)
		if err != nil || math.IsNaN(v) {
			return color.RGBA{}, false
		}
		if percent {
			v = v * 255 / 100
		}
		ch[i] = uint8(math.Round(clamp(v, 0, 255)))
	}
	return color.RGBA{R: ch[0], G: ch[1], B: ch[2], A: 255}, true
}
