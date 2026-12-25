package imagepreview

import (
	"errors"
	"image"
	"strings"
	"testing"
)

const testDrawing = `<?xml version="1.0"?><!-- sketch --><svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" width="200" height="100" stroke="#111" fill="none">
<defs><path id="leg" d="M20 60 L20 95"/></defs>
<path d="M10 50 C40 5 160 5 190 50" stroke-width="4"/><circle cx="150" cy="60" r="20" fill="#a52a2a"/><use xlink:href="#leg"/></svg>`

// A close zoom draws only the part that a tile shows. That part must be the
// same picture as the matching part of the whole drawing.
func TestArtworkPartMatchesWhole(t *testing.T) {
	art, err := NewArtwork(t.Context(), testDrawing)
	if err != nil {
		t.Fatal(err)
	}
	if art.W != 150 || art.H != 75 || !strings.HasPrefix(art.SVG, "<svg ") {
		t.Fatalf("size %v x %v, %q", art.W, art.H, art.SVG[:40])
	}
	size := image.Pt(600, 300)
	whole, err := art.Draw(t.Context(), size, image.Rectangle{Max: size})
	if err != nil {
		t.Fatal(err)
	}
	region := image.Rect(330, 90, 560, 270)
	part, err := art.Draw(t.Context(), size, region)
	if err != nil {
		t.Fatal(err)
	}
	if part.Rect != region {
		t.Fatalf("part bounds %v", part.Rect)
	}
	inked, wrong := 0, 0
	for y := region.Min.Y; y < region.Max.Y; y++ {
		for x := region.Min.X; x < region.Max.X; x++ {
			a, b := whole.NRGBAAt(x, y), part.NRGBAAt(x, y)
			if a.A > 0 {
				inked++
			}
			if d := int(a.A) - int(b.A); d > 24 || d < -24 {
				wrong++
			}
		}
	}
	if inked < 1000 || wrong > inked/200 {
		t.Fatalf("%d of %d inked pixels moved", wrong, inked)
	}
}

func TestTypesetArtworkWrapsAndReportsErrors(t *testing.T) {
	const markup = "The roots are $ x = (-b plus.minus sqrt(b^2 - 4 a c)) / (2 a) $ so the equation has two real solutions when the discriminant is positive."
	wide, err := TypesetArtwork(t.Context(), nil, markup, TypstOptions{Display: true}, 0, 11)
	if err != nil {
		t.Fatal(err)
	}
	narrow, err := TypesetArtwork(t.Context(), nil, markup, TypstOptions{Display: true}, 160, 11)
	if err != nil {
		t.Fatal(err)
	}
	if narrow.W < 158 || narrow.W > 162 || narrow.H <= wide.H {
		t.Fatalf("wide %v x %v, narrow %v x %v", wide.W, wide.H, narrow.W, narrow.H)
	}
	pic, err := narrow.Draw(t.Context(), image.Pt(320, int(narrow.H*2)), image.Rect(0, 0, 320, int(narrow.H*2)))
	if err != nil || inkRows(pic.Pix, pic.Stride, image.Rectangle{Max: pic.Rect.Size()}).Empty() {
		t.Fatalf("no ink: %v", err)
	}
	var failed *TypstError
	if _, err := TypesetArtwork(t.Context(), nil, "$ missingname $", TypstOptions{Display: true}, 0, 11); !errors.As(err, &failed) || !strings.Contains(failed.Message, "missingname") {
		t.Fatalf("the author cannot repair this: %v", err)
	}
}

func TestArtworkRefusesWhatItCannotDraw(t *testing.T) {
	for name, svg := range map[string]string{
		"not xml":  "a horse",
		"no size":  `<svg xmlns="http://www.w3.org/2000/svg"><path d="M0 0"/></svg>`,
		"external": `<svg xmlns="http://www.w3.org/2000/svg" width="9" height="9"><image href="https://example.com/a.png"/></svg>`,
		"empty":    `<svg xmlns="http://www.w3.org/2000/svg" width="9" height="9"/>`,
	} {
		if _, err := NewArtwork(t.Context(), svg); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	art := Artwork{W: 200, H: 100}
	for _, tc := range [][4]float64{{0, 0, 200, 100}, {50, 0, 50, 25}, {0, 50, 100, 50}, {50, 500, 50, 25}} {
		if w, h := art.Fit(tc[0], tc[1]); w != tc[2] || h != tc[3] {
			t.Errorf("fit %v = %v x %v", tc, w, h)
		}
	}
}

func TestArtworkNamesTheMistakeInAnSVG(t *testing.T) {
	const head = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100">`
	art, err := NewArtwork(t.Context(), head+`<defs><circle id="a" cx="50" cy="50" r="40" fill="#8b4513"/></defs><use xlink:href="#a"/></svg>`)
	if err != nil {
		t.Fatalf("a link without its declaration: %v", err)
	}
	if colorful, err := art.Colorful(t.Context()); err != nil || !colorful {
		t.Fatalf("the linked circle did not draw: %v %v", colorful, err)
	}
	if art, err = NewArtwork(t.Context(), "```svg\n"+head+`<path d="M0 0h9v9z"/></svg>"} ]}} ~`); err != nil || strings.HasSuffix(art.SVG, "~") {
		t.Fatalf("text around the image: %v %q", err, art.SVG)
	}
	for body, want := range map[string]string{
		"\n<path fill=\"red\" d=\"M0 0h9v9z\" fill=\"blue\"/>": "line 2: <path> has the attribute fill two times",
		`<path art:mood="calm" d="M0 0h9v9z"/>`:                "the prefix art: has no xmlns:art declaration",
		`<g><path d="M0 0h9v9z"/>`:                             "element <g> closed by </svg>",
	} {
		if _, err := NewArtwork(t.Context(), head+body+"</svg>"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", body, err, want)
		}
	}
}
