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

// Shapes inside a clip path or a mask are not content: oksvg would draw them
// as ordinary shapes. A document keeps such an image as a link; a file
// preview draws the rest and names what is missing.
func TestSVGWithUnsupportedFeaturesIsNamedNotDrawnWrongly(t *testing.T) {
	svg := `<?xml version="1.0"?>
<!DOCTYPE svg PUBLIC "-//W3C//DTD SVG 1.1//EN" "http://www.w3.org/Graphics/SVG/1.1/DTD/svg11.dtd">
<svg xmlns="http://www.w3.org/2000/svg" xmlns:inkscape="http://www.inkscape.org/namespaces/inkscape" viewBox="0 0 20 20" width="20" height="20">
  <metadata><rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#"/></metadata>
  <inkscape:grid/>
  <clipPath id="c"><rect width="20" height="20" fill="#ff0000"/></clipPath>
  <rect width="20" height="20" fill="#0000ff"/>
  <text x="2" y="10">Label</text>
</svg>`
	options := FitOptions{MaxCols: 10, MaxRows: 5, CellWidth: 8, CellHeight: 16, Protocol: tea.ImageNone, Fill: true}
	var feature *SVGFeatureError
	if _, err := Fit(context.Background(), []byte(svg), options); !errors.As(err, &feature) ||
		strings.Join(feature.Missing, ",") != "clipping,text" {
		t.Fatalf("a document image with clipping and text: %v", err)
	}
	options.Partial = true
	fitted, err := Fit(context.Background(), []byte(svg), options)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(fitted.Missing, ",") != "clipping,text" {
		t.Fatalf("missing features %v", fitted.Missing)
	}
	if got := center(fitted); got != (color.NRGBA{0, 0, 0xff, 0xff}) {
		t.Fatalf("the clip path's red shape was drawn over the blue one: %v", got)
	}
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
