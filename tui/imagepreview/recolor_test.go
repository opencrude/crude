package imagepreview

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math/rand/v2"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/recolor"
)

var darkPage = recolor.NewTheme(color.NRGBA{0x1e, 0x1e, 0x2e, 255}, color.NRGBA{0xcd, 0xd6, 0xf4, 255})

func encodePNG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// whiteShare is the share of the opaque pixels that are near white.
func whiteShare(img *image.NRGBA) float64 {
	white, opaque := 0, 0
	for i := 0; i < len(img.Pix); i += 4 {
		if img.Pix[i+3] < 200 {
			continue
		}
		opaque++
		if min(img.Pix[i], img.Pix[i+1], img.Pix[i+2]) > 235 {
			white++
		}
	}
	if opaque == 0 {
		return 0
	}
	return float64(white) / float64(opaque)
}

// A plot on white paper adapts to a dark page; a photograph keeps its
// colors; the original-colors choice keeps both.
func TestFitAdaptsPicturesMadeForPaper(t *testing.T) {
	plot := image.NewRGBA(image.Rect(0, 0, 320, 200))
	for i := range plot.Pix {
		plot.Pix[i] = 255
	}
	for x := 20; x < 300; x++ {
		y := 180 - x*x/600
		for dy := range 3 {
			plot.SetRGBA(x, y+dy, color.RGBA{31, 119, 180, 255})
		}
		plot.SetRGBA(x, 190, color.RGBA{0, 0, 0, 255})
	}
	photo := image.NewRGBA(image.Rect(0, 0, 320, 200))
	rng := rand.New(rand.NewPCG(3, 4))
	for y := range 200 {
		for x := range 320 {
			photo.SetRGBA(x, y, color.RGBA{uint8(150 + x/4 + rng.IntN(20)), uint8(130 + y/2), uint8(100 + rng.IntN(60)), 255})
		}
	}
	options := FitOptions{MaxCols: 40, MaxRows: 12, CellWidth: 8, CellHeight: 16, Protocol: tea.ImageNone}
	for _, tc := range []struct {
		name  string
		data  []byte
		page  recolor.Theme
		white bool
	}{
		{"plot", encodePNG(t, plot), darkPage, false},
		{"plot, original colors", encodePNG(t, plot), recolor.Theme{}, true},
	} {
		o := options
		o.Page = tc.page
		got, err := Fit(t.Context(), tc.data, o)
		if err != nil {
			t.Fatal(err)
		}
		if share := whiteShare(got.Pixels); tc.white != (share > 0.5) {
			t.Errorf("%s: %.2f of the picture is white", tc.name, share)
		}
	}
	o := options
	original, err := Fit(t.Context(), encodePNG(t, photo), o)
	if err != nil {
		t.Fatal(err)
	}
	o.Page = darkPage
	adapted, err := Fit(t.Context(), encodePNG(t, photo), o)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(original.Pixels.Pix, adapted.Pixels.Pix) {
		t.Error("a photograph changed its colors")
	}
	if o.Key() == options.Key() {
		t.Error("the page is not part of the cache key")
	}
}

// A diagram that picks Mermaid's light theme adapts like paper. A diagram
// in the terminal theme keeps it, and its white style rules become dark
// fills by Dark Reader's background rule.
func TestMermaidAdaptsAuthorColorsToADarkPage(t *testing.T) {
	cache := NewSources()
	defer cache.Close()
	options := FitOptions{MaxCols: 60, MaxRows: 16, CellWidth: 8, CellHeight: 16, Protocol: tea.ImageNone, Fill: true, Sources: cache, Dark: true, Page: darkPage}
	theme := MermaidTheme{Dark: true, Text: color.White, Line: color.Gray{0x88}, Primary: color.NRGBA{0x31, 0x32, 0x44, 255}, Background: color.NRGBA{0x1e, 0x1e, 0x2e, 255}}
	for _, source := range []string{
		"%%{init: {'theme': 'default'}}%%\ngraph TD\n  A[Start] --> B[End]",
		"graph TD\n  A[Start] --> B[End]\n  style A fill:#ffffff,stroke:#333,color:#000\n  classDef pale fill:rgb(250, 250, 250)\n  class B pale",
	} {
		got, err := FitMermaid(t.Context(), source, theme, options)
		if err != nil {
			t.Fatal(err)
		}
		if share := whiteShare(got.Pixels); share > 0.02 {
			t.Errorf("%.2f of the diagram stays white:\n%s", share, source)
		}
	}
	if own, dark := mermaidOwnTheme("---\nconfig:\n  theme: dark\n---\ngraph TD\nA-->B"); !own || !dark {
		t.Error("a dark author theme must stay as it is")
	}
}

func TestStyleRulesKeepTheirRoles(t *testing.T) {
	got := mermaidStyles("graph TD\n  style A fill:#fff,stroke:black,color:#000000,stroke-width:4px", darkPage)
	line := got[strings.LastIndex(got, "\n")+1:]
	if !strings.Contains(line, "stroke-width:4px") || strings.Contains(line, "#fff,") || strings.Contains(line, "black") {
		t.Fatalf("style rule %q", line)
	}
	for _, s := range []string{"#abc", "#a0b0c0", "#a0b0c080", "rgb(1, 2, 3)", "rgba(1,2,3,0.5)", "rgb(10% 20% 30%)", "white", "cornflowerblue"} {
		if _, ok := parseCSSColor(s); !ok {
			t.Errorf("cannot read %s", s)
		}
	}
	if _, ok := parseCSSColor("var(--x)"); ok {
		t.Error("a variable is not a color")
	}
}
