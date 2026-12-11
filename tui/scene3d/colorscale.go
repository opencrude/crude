package scene3d

import (
	"image/color"
	"math"
	"sort"
	"strconv"
	"strings"
)

// ColorStop is one color of a Colorscale at a position from 0 to 1.
type ColorStop struct {
	Pos   float64
	Color color.RGBA
}

// Colorscale maps numbers from 0 to 1 to colors, as Plotly colorscales do.
// Stops are sorted by position.
type Colorscale []ColorStop

// At returns the color at t, interpolated in RGB between the nearest stops.
// Values outside 0..1 take the end colors; NaN takes the first color.
func (c Colorscale) At(t float64) color.RGBA {
	if len(c) == 0 {
		return defaultMeshColor
	}
	if math.IsNaN(t) || t <= c[0].Pos {
		return c[0].Color
	}
	last := c[len(c)-1]
	if t >= last.Pos {
		return last.Color
	}
	i := sort.Search(len(c), func(i int) bool { return c[i].Pos >= t })
	a, b := c[i-1], c[i]
	f := 0.0
	if b.Pos > a.Pos {
		f = (t - a.Pos) / (b.Pos - a.Pos)
	}
	mix := func(x, y uint8) uint8 { return uint8(math.Round(float64(x) + (float64(y)-float64(x))*f)) }
	return color.RGBA{R: mix(a.Color.R, b.Color.R), G: mix(a.Color.G, b.Color.G), B: mix(a.Color.B, b.Color.B), A: 255}
}

// Reversed returns c from its last color to its first.
func (c Colorscale) Reversed() Colorscale {
	out := make(Colorscale, len(c))
	for i, s := range c {
		out[len(c)-1-i] = ColorStop{Pos: 1 - s.Pos, Color: s.Color}
	}
	return out
}

// Map returns the color of v between lo and hi.
func (c Colorscale) Map(v, lo, hi float64) color.RGBA {
	if !(hi > lo) {
		return c.At(.5)
	}
	return c.At((v - lo) / (hi - lo))
}

// colorscaleNames holds the Plotly named colorscales, with keys in lower case.
var colorscaleNames = map[string][]string{
	"greys":    {"0 rgb(0,0,0)", "1 rgb(255,255,255)"},
	"ylgnbu":   {"0 rgb(8,29,88)", ".125 rgb(37,52,148)", ".25 rgb(34,94,168)", ".375 rgb(29,145,192)", ".5 rgb(65,182,196)", ".625 rgb(127,205,187)", ".75 rgb(199,233,180)", ".875 rgb(237,248,217)", "1 rgb(255,255,217)"},
	"greens":   {"0 rgb(0,68,27)", ".125 rgb(0,109,44)", ".25 rgb(35,139,69)", ".375 rgb(65,171,93)", ".5 rgb(116,196,118)", ".625 rgb(161,217,155)", ".75 rgb(199,233,192)", ".875 rgb(229,245,224)", "1 rgb(247,252,245)"},
	"ylorrd":   {"0 rgb(128,0,38)", ".125 rgb(189,0,38)", ".25 rgb(227,26,28)", ".375 rgb(252,78,42)", ".5 rgb(253,141,60)", ".625 rgb(254,178,76)", ".75 rgb(254,217,118)", ".875 rgb(255,237,160)", "1 rgb(255,255,204)"},
	"bluered":  {"0 rgb(0,0,255)", "1 rgb(255,0,0)"},
	"rdbu":     {"0 rgb(5,10,172)", ".35 rgb(106,137,247)", ".5 rgb(190,190,190)", ".6 rgb(220,170,132)", ".7 rgb(230,145,90)", "1 rgb(178,10,28)"},
	"reds":     {"0 rgb(220,220,220)", ".2 rgb(245,195,157)", ".4 rgb(245,160,105)", "1 rgb(178,10,28)"},
	"blues":    {"0 rgb(5,10,172)", ".35 rgb(40,60,190)", ".5 rgb(70,100,245)", ".6 rgb(90,120,245)", ".7 rgb(106,137,247)", "1 rgb(220,220,220)"},
	"portland": {"0 rgb(12,51,131)", ".25 rgb(10,136,186)", ".5 rgb(242,211,56)", ".75 rgb(242,143,56)", "1 rgb(217,30,30)"},
	"jet":      {"0 rgb(0,0,131)", ".125 rgb(0,60,170)", ".375 rgb(5,255,255)", ".625 rgb(255,255,0)", ".875 rgb(250,0,0)", "1 rgb(128,0,0)"},
	"hot":      {"0 rgb(0,0,0)", ".3 rgb(230,0,0)", ".6 rgb(255,210,0)", "1 rgb(255,255,255)"},
	"earth":    {"0 rgb(0,0,130)", ".1 rgb(0,180,180)", ".2 rgb(40,210,40)", ".4 rgb(230,230,50)", ".6 rgb(120,70,20)", "1 rgb(255,255,255)"},
	"electric": {"0 rgb(0,0,0)", ".15 rgb(30,0,100)", ".4 rgb(120,0,100)", ".6 rgb(160,90,0)", ".8 rgb(230,200,0)", "1 rgb(255,250,220)"},
	"viridis": {"0 #440154", ".06274509803921569 #48186a", ".12549019607843137 #472d7b", ".18823529411764706 #424086",
		".25098039215686274 #3b528b", ".3137254901960784 #33638d", ".3764705882352941 #2c728e", ".4392156862745098 #26828e",
		".5019607843137255 #21918c", ".5647058823529412 #1fa088", ".6274509803921569 #28ae80", ".6901960784313725 #3fbc73",
		".7529411764705882 #5ec962", ".8156862745098039 #84d44b", ".8784313725490196 #addc30", ".9411764705882353 #d8e219", "1 #fde725"},
	"cividis": {"0 rgb(0,32,76)", ".058824 rgb(0,42,102)", ".117647 rgb(0,52,110)", ".176471 rgb(39,63,108)", ".235294 rgb(60,74,107)",
		".294118 rgb(76,85,107)", ".352941 rgb(91,95,109)", ".411765 rgb(104,106,112)", ".470588 rgb(117,117,117)", ".529412 rgb(131,129,120)",
		".588235 rgb(146,140,120)", ".647059 rgb(161,152,118)", ".705882 rgb(176,165,114)", ".764706 rgb(192,177,109)", ".823529 rgb(209,191,102)",
		".882353 rgb(225,204,92)", ".941176 rgb(243,219,79)", "1 rgb(255,233,69)"},
	"plasma":  evenStops("#0d0887", "#46039f", "#7201a8", "#9c179e", "#bd3786", "#d8576b", "#ed7953", "#fb9f3a", "#fdca26", "#f0f921"),
	"inferno": evenStops("#000004", "#1b0c41", "#4a0c6b", "#781c6d", "#a52c60", "#cf4446", "#ed6925", "#fb9b06", "#f7d13d", "#fcffa4"),
	"magma":   evenStops("#000004", "#180f3d", "#440f76", "#721f81", "#9e2f7f", "#cd4071", "#f1605d", "#fd9668", "#feca8d", "#fcfdbf"),
}

func evenStops(colors ...string) []string {
	out := make([]string, len(colors))
	for i, c := range colors {
		out[i] = strconv.FormatFloat(float64(i)/float64(len(colors)-1), 'g', -1, 64) + " " + c
	}
	return out
}

// NamedColorscale returns a Plotly colorscale by name, ignoring case. A name
// that ends in "_r" returns the scale reversed.
func NamedColorscale(name string) (Colorscale, bool) {
	key := strings.ToLower(strings.TrimSpace(name))
	reverse := strings.HasSuffix(key, "_r")
	key = strings.TrimSuffix(key, "_r")
	stops, ok := colorscaleNames[key]
	if !ok {
		return nil, false
	}
	scale := make(Colorscale, 0, len(stops))
	for _, stop := range stops {
		pos, col, _ := strings.Cut(stop, " ")
		p, _ := strconv.ParseFloat(pos, 64)
		c, _ := ParseColor(col)
		scale = append(scale, ColorStop{Pos: p, Color: c})
	}
	if reverse {
		scale = scale.Reversed()
	}
	return scale, true
}
