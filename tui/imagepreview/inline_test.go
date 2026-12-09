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

func TestDataURIDecodesBase64AndPercentEncoding(t *testing.T) {
	data, mediaType, err := DataURI(dataURI("image/svg+xml", []byte(baselineIcon)))
	if err != nil || mediaType != "image/svg+xml" || string(data) != baselineIcon {
		t.Fatalf("base64 URI: %q %v", mediaType, err)
	}
	data, mediaType, err = DataURI("data:image/svg+xml," + url.PathEscape(baselineIcon))
	if err != nil || mediaType != "image/svg+xml" || string(data) != baselineIcon {
		t.Fatalf("percent-encoded URI: %q %v", mediaType, err)
	}
	if _, _, err := DataURI("https://example.com/icon.svg"); !errors.Is(err, ErrNotInline) {
		t.Fatalf("a web address was read as embedded: %v", err)
	}
	if _, _, err := DataURI("data:image/png;base64"); err == nil {
		t.Fatal("a URI without data decoded")
	}
}

// The icon is drawn with the style sheet of the current color scheme, grows
// to two rows so the cell preview stays legible, and keeps its aspect.
func TestPrepareInlineDrawsStyledSVGForTheColorScheme(t *testing.T) {
	source := dataURI("image/svg+xml", []byte(baselineIcon))
	for _, tc := range []struct {
		dark bool
		want color.NRGBA
	}{{true, color.NRGBA{0x12, 0x52, 0x25, 0xff}}, {false, color.NRGBA{0xc4, 0xee, 0xd0, 0xff}}} {
		inline, err := PrepareInline(context.Background(), source, InlineOptions{MaxCols: 40, MaxRows: 6, CellWidth: 8, CellHeight: 16, Protocol: tea.ImageNone, Dark: tc.dark})
		if err != nil {
			t.Fatal(err)
		}
		if inline.Cols != 8 || inline.Rows != 2 {
			t.Fatalf("an 18 × 10 icon takes %d × %d cells, want 8 × 2", inline.Cols, inline.Rows)
		}
		b := inline.Pixels.Bounds()
		if b.Dx() != 64 || b.Dy() != 32 {
			t.Fatalf("canvas is %v, want 64 × 32 pixels", b)
		}
		got := color.NRGBAModel.Convert(inline.Pixels.At(b.Dx()/2, b.Dy()/2)).(color.NRGBA)
		if got != tc.want {
			t.Fatalf("dark=%t: the icon is %v, want %v", tc.dark, got, tc.want)
		}
		if inline.Resource != nil {
			t.Fatal("a terminal without graphics got an image resource")
		}
	}
}

func TestPrepareInlineFitsRasterImagesAndPreparesTheProtocol(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 800, 200))
	for y := range 200 {
		for x := range 800 {
			img.SetNRGBA(x, y, color.NRGBA{R: 200, B: 40, A: 255})
		}
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, img); err != nil {
		t.Fatal(err)
	}
	inline, err := PrepareInline(context.Background(), dataURI("image/png", encoded.Bytes()),
		InlineOptions{MaxCols: 20, MaxRows: 6, CellWidth: 10, CellHeight: 20, Protocol: tea.ImageKitty})
	if err != nil {
		t.Fatal(err)
	}
	if inline.Cols != 20 || inline.Rows != 3 {
		t.Fatalf("a wide image takes %d × %d cells, want the 20-cell width", inline.Cols, inline.Rows)
	}
	if !inline.Resource.Supports(tea.ImageKitty) {
		t.Fatal("a Kitty terminal got no image resource")
	}
	if _, err := PrepareInline(context.Background(), "file:///etc/passwd", InlineOptions{MaxCols: 20, MaxRows: 6}); !errors.Is(err, ErrNotInline) {
		t.Fatalf("a file address was read: %v", err)
	}
}
