package imagepreview

import (
	"fmt"
	"image/color"
	"strconv"
	"strings"

	"golang.org/x/image/colornames"

	"crude/tui/recolor"
)

// mermaidStyles adapts the colors of a diagram's style, classDef and
// linkStyle rules to a dark page. Each property keeps its role, as Dark
// Reader's dynamic theme keeps it for CSS: a fill stays a dark background,
// a label color light text and a stroke a border between them. Other
// lines and properties stay as they are.
func mermaidStyles(source string, page recolor.Theme) string {
	lines := strings.Split(source, "\n")
	changed := false
	for i, line := range lines {
		trimmed := strings.TrimLeft(line, " \t")
		keyword, rest, ok := strings.Cut(trimmed, " ")
		if !ok || keyword != "style" && keyword != "classDef" && keyword != "linkStyle" {
			continue
		}
		ids, props, ok := strings.Cut(strings.TrimLeft(rest, " \t"), " ")
		if !ok {
			continue
		}
		adapted := adaptStyleProps(props, page)
		if adapted == props {
			continue
		}
		lines[i] = line[:len(line)-len(trimmed)] + keyword + " " + ids + " " + adapted
		changed = true
	}
	if !changed {
		return source
	}
	return strings.Join(lines, "\n")
}

// adaptStyleProps adapts the colors of comma-separated CSS properties.
// Commas inside rgb() belong to the color.
func adaptStyleProps(props string, page recolor.Theme) string {
	var out []string
	depth, start := 0, 0
	split := func(end int) {
		out = append(out, adaptStyleProp(props[start:end], page))
		start = end + 1
	}
	for i := 0; i < len(props); i++ {
		switch props[i] {
		case '(':
			depth++
		case ')':
			depth = max(0, depth-1)
		case ',':
			if depth == 0 {
				split(i)
			}
		}
	}
	split(len(props))
	return strings.Join(out, ",")
}

func adaptStyleProp(prop string, page recolor.Theme) string {
	name, value, ok := strings.Cut(prop, ":")
	if !ok {
		return prop
	}
	key := strings.ToLower(strings.TrimSpace(name))
	var role func(color.Color) color.NRGBA
	switch key {
	case "fill", "background", "background-color":
		role = page.Background
	case "color":
		role = page.Text
	case "stroke", "border-color":
		role = page.Border
	default:
		return prop
	}
	raw := strings.TrimSpace(value)
	important := ""
	if base, ok := strings.CutSuffix(raw, "!important"); ok {
		raw, important = strings.TrimSpace(base), " !important"
	}
	c, ok := parseCSSColor(raw)
	if !ok {
		return prop
	}
	adapted := role(c)
	text := fmt.Sprintf("#%02x%02x%02x", adapted.R, adapted.G, adapted.B)
	if adapted.A != 255 {
		text += fmt.Sprintf("%02x", adapted.A)
	}
	return name + ":" + text + important
}

// parseCSSColor reads a hexadecimal, rgb(), rgba() or named CSS color.
func parseCSSColor(s string) (color.NRGBA, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	if hex, ok := strings.CutPrefix(s, "#"); ok {
		if len(hex) == 3 || len(hex) == 4 {
			var b strings.Builder
			for _, r := range hex {
				b.WriteRune(r)
				b.WriteRune(r)
			}
			hex = b.String()
		}
		if len(hex) == 6 {
			hex += "ff"
		}
		v, err := strconv.ParseUint(hex, 16, 32)
		if len(hex) != 8 || err != nil {
			return color.NRGBA{}, false
		}
		return color.NRGBA{uint8(v >> 24), uint8(v >> 16), uint8(v >> 8), uint8(v)}, true
	}
	if body, ok := strings.CutPrefix(s, "rgb"); ok {
		body = strings.TrimPrefix(body, "a")
		body, ok = strings.CutPrefix(body, "(")
		if !ok || !strings.HasSuffix(body, ")") {
			return color.NRGBA{}, false
		}
		parts := strings.FieldsFunc(strings.TrimSuffix(body, ")"), func(r rune) bool { return r == ',' || r == ' ' || r == '/' })
		if len(parts) != 3 && len(parts) != 4 {
			return color.NRGBA{}, false
		}
		var v [4]float64
		v[3] = 1
		for i, p := range parts {
			scale := 1.0
			if pct, ok := strings.CutSuffix(p, "%"); ok {
				p, scale = pct, 2.55
				if i == 3 {
					scale = 0.01
				}
			}
			f, err := strconv.ParseFloat(p, 64)
			if err != nil {
				return color.NRGBA{}, false
			}
			v[i] = f * scale
		}
		clamp := func(f float64) uint8 { return uint8(max(0, min(255, f+0.5))) }
		return color.NRGBA{clamp(v[0]), clamp(v[1]), clamp(v[2]), clamp(v[3] * 255)}, true
	}
	if c, ok := colornames.Map[s]; ok {
		return color.NRGBA(c), true
	}
	return color.NRGBA{}, false
}
