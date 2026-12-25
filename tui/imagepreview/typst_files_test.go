package imagepreview

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io/fs"
	"path"
	"strings"
	"testing"

	"crude/tui/recolor"
)

const testPlotSVG = `<svg xmlns="http://www.w3.org/2000/svg" width="400" height="160"><rect width="400" height="160" fill="#36c"/></svg>`

func testPNG(t *testing.T, c color.Color) []byte {
	t.Helper()
	pic := image.NewNRGBA(image.Rect(0, 0, 60, 40))
	for i := range 60 * 40 {
		pic.Set(i%60, i/60, c)
	}
	var data bytes.Buffer
	if err := png.Encode(&data, pic); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

// projectImports gives a document in folder the files of a project, by their
// paths from its root.
func projectImports(folder string, files map[string][]byte) *TypstImports {
	return &TypstImports{Folder: folder, File: func(_ context.Context, name string) ([]byte, error) {
		if data, ok := files[path.Clean(name)]; ok {
			return data, nil
		}
		return nil, fs.ErrNotExist
	}}
}

func blue(p *image.NRGBA) int {
	n := 0
	for i := 0; p != nil && i < len(p.Pix); i += 4 {
		if p.Pix[i+3] > 200 && p.Pix[i+2] > 150 && p.Pix[i] < 100 {
			n++
		}
	}
	return n
}

// A part of a document shows the files that the document names: pictures,
// data and code, by the same paths as the document on disk.
func TestTypstPartsReadProjectFiles(t *testing.T) {
	cache := NewSources()
	defer cache.Close()
	options := FitOptions{MaxCols: 80, MaxRows: 40, CellWidth: 10, CellHeight: 20, Ink: color.Black, Sources: cache}
	photo := testPNG(t, color.NRGBA{B: 0xff, A: 0xff})
	files := map[string][]byte{
		"paper/figures/normal-metrics-visual.svg": []byte(testPlotSVG),
		"paper/photo.png":                         photo,
		"shared/photo.png":                        photo,
		"paper/data/rows.csv":                     []byte("a,b\n1,2\n"),
		"paper/data/rows.json":                    []byte(`{"n": 40}`),
		"paper/data/conf.toml":                    []byte("n = 40"),
		"paper/data/notes.txt":                    []byte("Text"),
		"paper/chapters/one.typ":                  []byte(`#figure(image("../photo.png"), caption: [Nested])`),
	}
	for name, source := range map[string]string{
		"figure": `#figure(
  image("figures/normal-metrics-visual.svg", width: 100%),
  caption: [Each source point $s_i$ is paired with $d_(j_D(s_i))$, and
    $theta_i^(S -> D) = arccos(q_i^(S -> D))$. See @other.],
) <normal-metrics-visual>`,
		"grid":        `#figure(grid(columns: 2, image("photo.png"), [#image("photo.png")]), caption: "Two` + "\n" + `lines")`,
		"parent":      `#image("../shared/photo.png")`,
		"root":        `#image("/shared/photo.png")`,
		"beside root": `#image("/photo.png")`,
		"nested list": "#list[A #box(image(\"photo.png\", height: 1em))][#enum[#image(\"photo.png\")]]",
		"include":     `#include "chapters/one.typ"`,
		"bytes":       `#image(read("photo.png", encoding: none))`,
		"data":        `#rect(width: json("data/rows.json").n * 1pt + toml("data/conf.toml").n * 1pt, fill: blue)[#read("data/notes.txt") #table(columns: 2, ..csv("data/rows.csv").flatten())]`,
	} {
		t.Run(name, func(t *testing.T) {
			got, err := FitTypst(t.Context(), source, TypstOptions{Display: true, Imports: projectImports("paper", files)}, options)
			if err != nil || blue(got.Pixels) == 0 {
				t.Fatalf("%d blue pixels, %v", blue(got.Pixels), err)
			}
		})
	}
	t.Run("many", func(t *testing.T) {
		many := map[string][]byte{}
		for _, a := range "abcdefgh" {
			for _, b := range "123456" {
				many[string([]rune{a, b})+".svg"] = []byte(testPlotSVG)
			}
		}
		source := `#grid(columns: 8, .."abcdefgh".codepoints().map(a => "123456".codepoints().map(b => image(a + b + ".svg"))).flatten())`
		got, err := FitTypst(t.Context(), source, TypstOptions{Display: true, Imports: projectImports("", many)}, options)
		if err != nil || blue(got.Pixels) == 0 {
			t.Fatalf("%d pictures: %v", len(many), err)
		}
	})
}

func TestTypstFileErrorsNameTheFile(t *testing.T) {
	secret := errors.New("read a protected file")
	imports := func(only bool) *TypstImports {
		return &TypstImports{Folder: "paper", PicturesOnly: only, File: func(_ context.Context, name string) ([]byte, error) {
			if strings.Contains(name, ".env") || strings.Contains(name, ".git") || only && !strings.HasSuffix(name, ".png") {
				t.Errorf("%v: %s", secret, name)
			}
			if name == "paper/photo.png" {
				return testPNG(t, color.NRGBA{B: 0xff, A: 0xff}), nil
			}
			return nil, fs.ErrNotExist
		}}
	}
	options := FitOptions{MaxCols: 80, MaxRows: 40, CellWidth: 10, CellHeight: 20, Ink: color.Black}
	for _, tc := range []struct {
		source  string
		only    bool
		message string
	}{
		{`#figure(image("img/gone.png"))`, false, "cannot read paper/img/gone.png"},
		{`#read(".env")`, false, "cannot read paper/.env"},
		{`#read("../.git/config")`, false, "cannot read .git/config"},
		{`#image("../../outside.png")`, false, "outside.png"},
		{`#read("notes.txt")`, true, "cannot read paper/notes.txt. Open the document in a trusted workspace"},
		{`#import "lib.typ": x`, true, "cannot read paper/lib.typ. Open the document in a trusted workspace"},
		{`#image("photo.png")`, true, ""},
	} {
		_, err := FitTypst(t.Context(), tc.source, TypstOptions{Display: true, Imports: imports(tc.only)}, options)
		if tc.message == "" && err != nil || tc.message != "" && (err == nil || !strings.Contains(err.Error(), tc.message)) {
			t.Errorf("%s: %v, want %q", tc.source, err, tc.message)
		}
	}
}

// The compiler sees one part. A name from another part shows as its text and
// does not hide the part.
func TestTypstPartsNameOtherParts(t *testing.T) {
	options := FitOptions{MaxCols: 80, MaxRows: 40, CellWidth: 10, CellHeight: 20, Ink: color.Black}
	for _, source := range []string{
		`#figure(rect(), caption: [As @other and #ref(<results>), not @this.]) <this>`,
		`#block[From @smith2020[p. 3] and #cite(<jones>).]`,
		`#block[Text#footnote[See @other.] and again#footnote(<note>).]`,
	} {
		// A document's own rule for references can expect an element.
		for _, preamble := range []string{"", "#show ref: it => if it.element.func() == figure { [F] } else { it }"} {
			if got, err := FitTypst(t.Context(), source, TypstOptions{Display: true, Preamble: preamble}, options); err != nil || !inked(got) {
				t.Errorf("%s after %q: %v", source, preamble, err)
			}
		}
	}
}

// On a dark page a plot takes the theme's colors, as in Markdown. The black
// lines of a plot without a background would not show, and a white one would
// flash. A photograph beside it keeps its colors.
func TestTypstImagesAdaptToADarkPage(t *testing.T) {
	cache := NewSources()
	defer cache.Close()
	paper, ink := color.NRGBA{0x10, 0x14, 0x1c, 0xff}, color.NRGBA{0xe6, 0xe6, 0xe6, 0xff}
	options := FitOptions{MaxCols: 60, MaxRows: 40, CellWidth: 10, CellHeight: 20, Ink: ink, Dark: true,
		Page: recolor.NewTheme(paper, ink), Sources: cache}
	photo := image.NewNRGBA(image.Rect(0, 0, 200, 120))
	for i := range 200 * 120 {
		x, y := i%200, i/200
		photo.Set(x, y, color.NRGBA{uint8(60 + x/2), uint8(80 + y + x*y%7), uint8(120 + (x+y)/4), 0xff})
	}
	var photoPNG bytes.Buffer
	if err := png.Encode(&photoPNG, photo); err != nil {
		t.Fatal(err)
	}
	plot := func(background string) []byte {
		return []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="300" height="120">` + background +
			`<path d="M10 110 H290 M10 110 V10 M10 100 L280 20" stroke="black" stroke-width="6" fill="none"/></svg>`)
	}
	files := map[string][]byte{
		"clear.svg": plot(""), "white.svg": plot(`<rect width="300" height="120" fill="white"/>`), "photo.png": photoPNG.Bytes(),
	}
	count := func(p *image.NRGBA, match func(r, g, b uint8) bool) (n int) {
		for i := 0; i < len(p.Pix); i += 4 {
			if p.Pix[i+3] > 200 && match(p.Pix[i], p.Pix[i+1], p.Pix[i+2]) {
				n++
			}
		}
		return n
	}
	bright := func(r, g, b uint8) bool { return min(r, g, b) > 200 }
	black := func(r, g, b uint8) bool { return max(r, g, b) < 8 }
	for _, name := range []string{"clear.svg", "white.svg"} {
		got, err := FitTypst(t.Context(), `#image("`+name+`", width: 100%)`, TypstOptions{Display: true, Imports: projectImports("", files)}, options)
		if err != nil {
			t.Fatal(name, err)
		}
		all := got.Pixels.Rect.Dx() * got.Pixels.Rect.Dy()
		if light := count(got.Pixels, bright); light == 0 || light > all/4 || count(got.Pixels, black) > 0 {
			t.Errorf("%s: %d light and %d black pixels of %d", name, light, count(got.Pixels, black), all)
		}
	}
	// The table and its text adapt around the photograph.
	got, err := FitTypst(t.Context(), `#table(columns: (1fr, 4fr), fill: white, [Text], image("photo.png", width: 100%))`, TypstOptions{Display: true, Imports: projectImports("", files)}, options)
	if err != nil {
		t.Fatal(err)
	}
	size := got.Pixels.Rect.Size()
	r, g, b, _ := got.Pixels.At(size.X*6/10, size.Y/2).RGBA()
	wr, wg, wb, _ := photo.At(100, 60).RGBA()
	for _, pair := range [][2]uint32{{r, wr}, {g, wg}, {b, wb}} {
		if d := int(pair[0]>>8) - int(pair[1]>>8); d > 12 || d < -12 {
			t.Errorf("the photograph changed: %d %d %d, want %d %d %d", r>>8, g>>8, b>>8, wr>>8, wg>>8, wb>>8)
			break
		}
	}
	text := got.Pixels.SubImage(image.Rect(0, 0, size.X/5, size.Y)).(*image.NRGBA)
	light, below := 0, 0
	for y := range text.Rect.Dy() {
		for x := range text.Rect.Dx() {
			if c := text.NRGBAAt(x, y); c.A > 200 && bright(c.R, c.G, c.B) {
				light++
			} else if c.A > 200 {
				below++
			}
		}
	}
	if light == 0 || light > below/4 {
		t.Errorf("the table cell has %d light and %d dark pixels", light, below)
	}
}
