package imagepreview

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/color"
	"image/png"
	"net/url"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

// baselineIcon has the shape of the MDN Baseline icons that HTML and CSS
// language servers put in their documentation: an 18 × 10 SVG whose colors
// come from a style sheet with a nested dark-scheme media query.
const baselineIcon = `<svg width="18" height="10" viewBox="0 0 540 300" fill="none" xmlns="http://www.w3.org/2000/svg">
  <style>
    .green-shape {
      fill: #C4EED0; /* Light mode */

      @media (prefers-color-scheme: dark) {
        fill: #125225; /* Dark mode */
      }
    }
  </style>
  <path d="M0 0H540V300H0Z" class="green-shape"/>
</svg>`

func dataURI(mediaType string, data []byte) string {
	return "data:" + mediaType + ";base64," + base64.StdEncoding.EncodeToString(data)
}

func pngBytes(t *testing.T, w, h int, c color.NRGBA) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetNRGBA(x, y, c)
		}
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, img); err != nil {
		t.Fatal(err)
	}
	return encoded.Bytes()
}

func center(f Fitted) color.NRGBA {
	b := f.Pixels.Bounds()
	return color.NRGBAModel.Convert(f.Pixels.At(b.Dx()/2, b.Dy()/2)).(color.NRGBA)
}

func TestDataURIDecodesBase64AndPercentEncoding(t *testing.T) {
	data, mediaType, err := DataURI(dataURI("image/svg+xml", []byte(baselineIcon)))
	if err != nil || mediaType != "image/svg+xml" || string(data) != baselineIcon {
		t.Fatalf("base64 URI: %q %v", mediaType, err)
	}
	data, mediaType, err = DataURI("data:image/svg+xml," + url.PathEscape(baselineIcon))
	if err != nil || mediaType != "image/svg+xml" || string(data) != baselineIcon {
		t.Fatalf("percent-encoded URI: %q %v", mediaType, err)
	}
	if _, _, err := DataURI("https://example.com/icon.svg"); !errors.Is(err, ErrNotEmbedded) {
		t.Fatalf("a web address was read as embedded: %v", err)
	}
	if _, _, err := DataURI("data:image/png;base64"); err == nil {
		t.Fatal("a URI without data decoded")
	}
}

func TestClassifySeparatesEmbeddedFilesAndAddresses(t *testing.T) {
	for _, tc := range []struct {
		destination string
		kind        SourceKind
		path        string
	}{
		{"data:image/png;base64,AAAA", SourceEmbedded, "data:image/png;base64,AAAA"},
		{"docs/shot.png", SourceFile, "docs/shot.png"},
		{"docs/my%20shot.png#top", SourceFile, "docs/my shot.png"},
		{"docs/my%2520shot.png", SourceFile, "docs/my%20shot.png"},
		{"/abs/a.svg", SourceFile, "/abs/a.svg"},
		{`C:\work\a.png`, SourceFile, `C:\work\a.png`},
		{"C:/work/a.png", SourceFile, "C:/work/a.png"},
		{"my docs/my shot.png", SourceFile, "my docs/my shot.png"},
		{"C:/My%20Pics/a%20b.png", SourceFile, "C:/My Pics/a b.png"},
		{`C:\My Pics\100% done.png`, SourceFile, `C:\My Pics\100% done.png`},
		{"file:///C:/My Pics/a%20b.png", SourceFile, "C:/My Pics/a b.png"},
		{"file:///C:/work/a.png", SourceFile, "C:/work/a.png"},
		{"file:///home/me/a.png", SourceFile, "/home/me/a.png"},
		{`\\server\share\a.png`, SourceFile, `\\server\share\a.png`},
		{"https://example.com/a.png", SourceRemote, "https://example.com/a.png"},
		{"//cdn.example.com/a.png", SourceRemote, "//cdn.example.com/a.png"},
		{"file://host/a.png", SourceRemote, "file://host/a.png"},
	} {
		kind, path := Classify(tc.destination)
		if kind != tc.kind || path != tc.path {
			t.Errorf("Classify(%q) = %d %q, want %d %q", tc.destination, kind, path, tc.kind, tc.path)
		}
	}
}

func TestInlinePNGReuseKeepsEachDrawing(t *testing.T) {
	for _, w := range []int{24, 0, 62, 15, 450, 13} {
		canvas := image.NewNRGBA(image.Rect(0, 0, w, 24))
		for y := range 24 {
			for x := range w {
				canvas.SetNRGBA(x, y, color.NRGBA{uint8(x), uint8(y), uint8(w), uint8(1 + x%255)})
			}
		}
		res, size := TerminalResource(canvas, tea.ImageKitty)
		if w == 0 {
			if res != nil || size != 0 {
				t.Fatal("published a failed encode")
			}
			continue
		}
		var data bytes.Buffer
		if !res.WritePNG(&data) || size != data.Len() {
			t.Fatal("missing or mis-sized Kitty upload")
		}
		got, err := png.Decode(&data)
		if err != nil {
			t.Fatal(err)
		}
		if pixels, ok := got.(*image.NRGBA); !ok || pixels.Rect != canvas.Rect || !bytes.Equal(pixels.Pix, canvas.Pix) {
			t.Fatalf("wrong pixels after reusing the encoder at width %d", w)
		}
	}
}

// The icon is drawn with the style sheet of the current color scheme, grows
// to two rows so the cell preview stays legible, and keeps its aspect.
func TestFitDrawsStyledSVGForTheColorScheme(t *testing.T) {
	for _, tc := range []struct {
		dark bool
		want color.NRGBA
	}{{true, color.NRGBA{0x12, 0x52, 0x25, 0xff}}, {false, color.NRGBA{0xc4, 0xee, 0xd0, 0xff}}} {
		fitted, err := Fit(context.Background(), []byte(baselineIcon), FitOptions{MaxCols: 40, MaxRows: 6, CellWidth: 8, CellHeight: 16, Protocol: tea.ImageNone, Dark: tc.dark})
		if err != nil {
			t.Fatal(err)
		}
		if fitted.Cols != 8 || fitted.Rows != 2 || fitted.Width != 18 || fitted.Height != 10 {
			t.Fatalf("an 18 × 10 icon takes %d × %d cells (%d × %d), want 8 × 2", fitted.Cols, fitted.Rows, fitted.Width, fitted.Height)
		}
		if b := fitted.Pixels.Bounds(); b.Dx() != 64 || b.Dy() != 32 {
			t.Fatalf("canvas is %v, want 64 × 32 pixels", b)
		}
		if got := center(fitted); got != tc.want {
			t.Fatalf("dark=%t: the icon is %v, want %v", tc.dark, got, tc.want)
		}
		if fitted.Resource != nil {
			t.Fatal("a terminal without graphics got an image resource")
		}
	}
}

func TestFitFitsRasterImagesByContentAndPreparesTheProtocol(t *testing.T) {
	fitted, err := Fit(context.Background(), pngBytes(t, 800, 200, color.NRGBA{R: 200, B: 40, A: 255}),
		FitOptions{MaxCols: 20, MaxRows: 6, CellWidth: 10, CellHeight: 20, Protocol: tea.ImageKitty})
	if err != nil {
		t.Fatal(err)
	}
	if fitted.Cols != 20 || fitted.Rows != 3 {
		t.Fatalf("a wide image takes %d × %d cells, want the 20-cell width", fitted.Cols, fitted.Rows)
	}
	if !fitted.Resource.Supports(tea.ImageKitty) || fitted.Bytes() <= int64(cap(fitted.Pixels.Pix)) {
		t.Fatal("a Kitty terminal got no image resource, or its PNG is not counted")
	}
	if _, err := Fit(context.Background(), []byte("not an image"), FitOptions{MaxCols: 20, MaxRows: 6}); err == nil {
		t.Fatal("text decoded as an image")
	}
}

// Fill grows a small drawing to the room, as an SVG file preview does; the
// default keeps an icon small.
func TestFitFillGrowsToTheRoom(t *testing.T) {
	svg := `<svg xmlns="http://www.w3.org/2000/svg" width="10" height="10"><rect width="10" height="10" fill="#ff0000"/></svg>`
	fitted, err := Fit(context.Background(), []byte(svg), FitOptions{MaxCols: 40, MaxRows: 10, CellWidth: 8, CellHeight: 16, Protocol: tea.ImageNone, Fill: true})
	if err != nil {
		t.Fatal(err)
	}
	if fitted.Rows != 10 || fitted.Cols != 20 {
		t.Fatalf("a square filled %d × %d cells, want 20 × 10", fitted.Cols, fitted.Rows)
	}
	if got := center(fitted); got != (color.NRGBA{0xff, 0, 0, 0xff}) {
		t.Fatalf("the square is %v", got)
	}
}

// HTML is not SVG. A document keeps the image as a link; a file preview
// draws the rest without leaking the contents of foreignObject.
func TestSVGWithUnsupportedFeaturesIsNamedNotDrawnWrongly(t *testing.T) {
	svg := `<?xml version="1.0"?>
<!DOCTYPE svg PUBLIC "-//W3C//DTD SVG 1.1//EN" "http://www.w3.org/Graphics/SVG/1.1/DTD/svg11.dtd">
<svg xmlns="http://www.w3.org/2000/svg" xmlns:inkscape="http://www.inkscape.org/namespaces/inkscape" viewBox="0 0 20 20" width="20" height="20">
  <metadata><rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#"/></metadata>
  <inkscape:grid/>
  <clipPath id="c"><rect width="20" height="20" fill="#ff0000"/></clipPath>
  <rect width="20" height="20" fill="#0000ff"/>
  <foreignObject><rect width="20" height="20" fill="red"/></foreignObject>
</svg>`
	options := FitOptions{MaxCols: 10, MaxRows: 5, CellWidth: 8, CellHeight: 16, Protocol: tea.ImageNone, Fill: true}
	var feature *SVGFeatureError
	if _, err := Fit(context.Background(), []byte(svg), options); !errors.As(err, &feature) ||
		strings.Join(feature.Missing, ",") != "embedded content" {
		t.Fatalf("a document image with embedded content: %v", err)
	}
	options.Partial = true
	fitted, err := Fit(context.Background(), []byte(svg), options)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(fitted.Missing, ",") != "embedded content" {
		t.Fatalf("missing features %v", fitted.Missing)
	}
	if got := center(fitted); got != (color.NRGBA{0, 0, 0xff, 0xff}) {
		t.Fatalf("the clip path's red shape was drawn over the blue one: %v", got)
	}
}

func TestSVGDiagramInDocumentsAndViewer(t *testing.T) {
	const diagram = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 160 80">
	<style>g text { font-size: 24px; fill: red }</style>
	<defs>
	  <clipPath id="crop"><circle cx="40" cy="60" r="15"/></clipPath>
	  <mask id="half"><rect x="80" y="40" width="40" height="40" fill="white"/></mask>
	  <symbol id="tile" viewBox="0 0 10 10"><path fill="blue" d="M0 0H10V10H0Z"/></symbol>
	</defs>
	<g transform="translate(80 30)"><text text-anchor="middle" font-family="Missing Font">A<tspan fill="blue">B</tspan></text></g>
	<rect width="80" height="80" fill="red" clip-path="url(#crop)"/>
	<g mask="url(#half)"><use href="#tile" x="80" y="40" width="80" height="40"/></g>
	</svg>`
	check := func(t *testing.T, img image.Image) {
		t.Helper()
		w, h := img.Bounds().Dx(), img.Bounds().Dy()
		at := func(x, y int) color.NRGBA {
			return color.NRGBAModel.Convert(img.At(x*w/160, y*h/80)).(color.NRGBA)
		}
		var red, blue int
		for y := 5; y < 31; y++ {
			for x := 60; x < 100; x++ {
				c := at(x, y)
				if c.A > 128 && c.R > 200 && x < 80 {
					red++
				}
				if c.A > 128 && c.B > 200 && x >= 80 {
					blue++
				}
			}
		}
		if red < 25 || blue < 25 {
			t.Errorf("missing or misplaced text: A=%d B=%d", red, blue)
		}
		if at(40, 60).R != 255 || at(10, 60).A != 0 || at(110, 60).B != 255 || at(130, 60).A != 0 {
			t.Error("clip path, mask or reused symbol was lost")
		}
	}
	for _, partial := range []bool{false, true} {
		f, err := Fit(t.Context(), []byte(diagram), FitOptions{MaxCols: 20, MaxRows: 5, Partial: partial, Protocol: tea.ImageSixel})
		if err != nil || len(f.Missing) != 0 || !f.Resource.Supports(tea.ImageSixel) {
			t.Errorf("partial=%v: missing=%v err=%v", partial, f.Missing, err)
			continue
		}
		check(t, f.Pixels)
	}
	d, err := Prepare(t.Context(), []byte(diagram), tea.ImageKitty)
	if err != nil {
		t.Fatal(err)
	}
	check(t, d.Pixels)
}

func TestSVGDrawsCurrentColorWithTheInkAndRejectsReferences(t *testing.T) {
	svg := `<svg xmlns="http://www.w3.org/2000/svg" width="4" height="4"><rect width="4" height="4" fill="currentColor"/></svg>`
	fitted, err := Fit(context.Background(), []byte(svg), FitOptions{MaxCols: 4, MaxRows: 2, CellWidth: 8, CellHeight: 16, Protocol: tea.ImageNone,
		Ink: color.NRGBA{0x11, 0x22, 0x33, 0xff}})
	if err != nil {
		t.Fatal(err)
	}
	if got := center(fitted); got != (color.NRGBA{0x11, 0x22, 0x33, 0xff}) {
		t.Fatalf("currentColor drew %v", got)
	}
	external := `<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" width="4" height="4"><use xlink:href="other.svg#a"/></svg>`
	if _, err := Fit(context.Background(), []byte(external), FitOptions{MaxCols: 4, MaxRows: 2}); err == nil {
		t.Fatal("an SVG that names another file was drawn")
	}
	if _, err := Fit(context.Background(), []byte(`<html><svg/></html>`), FitOptions{MaxCols: 4, MaxRows: 2}); err == nil {
		t.Fatal("an HTML page was read as an SVG image")
	}
}

func TestSVGTextPathAndThemeStaySeparate(t *testing.T) {
	const svg = `<svg viewBox="0 0 160 48"><defs><path id="line" d="M4 35L156 30"/></defs>
	<text fill="currentColor" font-size="18"><textPath href="#line">currentColor</textPath></text></svg>`
	for _, dark := range []bool{false, true} {
		t.Run(map[bool]string{true: "dark", false: "light"}[dark], func(t *testing.T) {
			t.Parallel()
			f, err := Fit(t.Context(), []byte(svg), FitOptions{MaxCols: 20, MaxRows: 3, Dark: dark, Protocol: tea.ImageNone})
			if err != nil {
				t.Fatal(err)
			}
			ink := 0
			for y := range 48 {
				for x := range 160 {
					c := f.Pixels.NRGBAAt(x, y)
					if c.A > 128 {
						if (c.R > 128) != dark {
							t.Fatal("wrong inherited color")
						}
						ink++
					}
				}
			}
			if ink < 250 {
				t.Fatalf("the text-only drawing has only %d ink pixels", ink)
			}
		})
	}
}

func TestSVGIsolatedRenderAndLimits(t *testing.T) {
	if err := WarmSVG(t.Context(), ""); err != nil {
		t.Fatal(err)
	}
	engine := svgCompiler.engine
	if len(engine.code.ImportedFunctions()) != 0 || len(engine.code.ImportedMemories()) != 0 {
		t.Fatal("SVG renderer has host imports")
	}
	opts := FitOptions{MaxCols: 16, MaxRows: 8, Protocol: tea.ImageNone}
	for _, body := range []string{
		`<image href="file:///not-an-image.png"/>`,
		`<image href="https://example.org/image.png"/>`,
		`<defs><use href="another.svg#part"/></defs>`,
		strings.Repeat("<g>", maxSVGDepth) + strings.Repeat("</g>", maxSVGDepth),
		strings.Repeat("<path/>", maxSVGElements),
	} {
		if _, err := Fit(t.Context(), []byte(`<svg width="8" height="8">`+body+`</svg>`), opts); err == nil {
			t.Fatalf("accepted external or oversized content: %.60s", body)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	doc, err := readSVG(ctx, []byte(baselineIcon), false, nil, false, fileSVGLimits)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	defer doc.close()
	cancel()
	if err := doc.draw(image.NewNRGBA(image.Rect(0, 0, 18, 10)), 18, 10); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled drawing: %v", err)
	}
	if _, err := Fit(t.Context(), []byte(baselineIcon), opts); err != nil {
		t.Fatalf("a cancelled instance broke the next render: %v", err)
	}
}

// The viewer decodes SVG bytes too: the pipeline is keyed on content.
func TestPrepareDrawsSVGForTheViewer(t *testing.T) {
	decoded, err := Prepare(context.Background(), []byte(baselineIcon), tea.ImageKitty)
	if err != nil {
		t.Fatal(err)
	}
	if b := decoded.Pixels.Bounds(); b.Dx() != 1024 || b.Dy() < 568 || b.Dy() > 569 {
		t.Fatalf("an 18 × 10 icon was drawn at %v, want a 1024-pixel long side", b)
	}
	if !decoded.Resource.Supports(tea.ImageKitty) {
		t.Fatal("the viewer got no Kitty resource")
	}
	if err := CheckHeader(context.Background(), []byte(baselineIcon)); err != nil {
		t.Fatalf("the header check refused an SVG: %v", err)
	}
}

// A picture with few colors is sent with a palette. The terminal must get the
// same pixels, and a picture with more colors stays as it is.
func TestPicturesWithFewColorsKeepEveryPixel(t *testing.T) {
	for _, colors := range []int{1, 2, 200, 256, 257, 5000} {
		page, clear := image.NewRGBA(image.Rect(0, 0, 200, 100)), image.NewNRGBA(image.Rect(0, 0, 200, 100))
		for i := range 200 * 100 {
			n := i % colors
			page.SetRGBA(i%200, i/200, color.RGBA{R: uint8(n), G: uint8(n >> 8), B: 9, A: 255})
			clear.SetNRGBA(i%200, i/200, color.NRGBA{R: uint8(n), G: uint8(n >> 8), B: 200, A: uint8(37 + n%90)})
		}
		for _, canvas := range []image.Image{page, clear} {
			var data bytes.Buffer
			if err := encodePicture(&data, canvas); err != nil {
				t.Fatal(err)
			}
			got, err := png.Decode(&data)
			if err != nil {
				t.Fatal(err)
			}
			p, few := got.(*image.Paletted)
			if few != (colors <= 256) {
				t.Fatalf("%d colors: %T", colors, got)
			}
			if few {
				got = unpaletted(p)
			}
			for y := range 100 {
				for x := range 200 {
					if a, b := color.NRGBAModel.Convert(got.At(x, y)), color.NRGBAModel.Convert(canvas.At(x, y)); a != b {
						t.Fatalf("%d colors: pixel %d,%d of %T is %v, not %v", colors, x, y, canvas, a, b)
					}
				}
			}
		}
	}
}

// BenchmarkEncodePage is a tile of a PDF page with text on a dark page.
func BenchmarkEncodePage(b *testing.B) {
	page := image.NewRGBA(image.Rect(0, 0, 552, 504))
	for i := range 552 * 504 {
		v := uint8(20)
		if i/552%18 < 9 && i*2654435761>>7&3 == 0 {
			v = uint8(20 + i%200)
		}
		page.SetRGBA(i%552, i/552, color.RGBA{R: v, G: v, B: v + 4, A: 255})
	}
	for b.Loop() {
		var data bytes.Buffer
		if err := encodePicture(&data, page); err != nil {
			b.Fatal(err)
		}
		b.ReportMetric(float64(data.Len()), "bytes")
	}
}
