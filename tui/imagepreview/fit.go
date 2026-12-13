package imagepreview

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"

	tea "charm.land/bubbletea/v2"
	xdraw "golang.org/x/image/draw"
)

const (
	// MaxFitBytes is the largest image that a document shows in its text.
	MaxFitBytes = 16 << 20
	// MaxFitPixels bounds the decoded raster of an image shown in text.
	MaxFitPixels = 16 * 1024 * 1024
	// maxGridCells is the placeholder range of a Kitty or Sixel placement.
	maxGridCells = 297
	// maxCanvas bounds each side of a fitted canvas, in pixels.
	maxCanvas = 4096
)

// FitOptions fit an image to a grid of terminal cells. Cell sizes are the
// terminal's measured cell pixels; zero selects 8 × 16. Protocol is the
// terminal's image protocol; its zero value is Kitty, so a terminal without
// images passes tea.ImageNone.
type FitOptions struct {
	MaxCols, MaxRows      int
	CellWidth, CellHeight int
	Protocol              tea.ImageProtocol
	// Dark selects the dark color scheme of an SVG image; Ink is its
	// currentColor, the text color around it.
	Dark bool
	Ink  color.Color
	// Fill grows the image to the largest size that fits. Otherwise a small
	// image grows only to two rows, so a cell preview stays legible.
	Fill bool
	// Partial draws an SVG that uses features Crude cannot draw, and names
	// them in Fitted.Missing. Otherwise such an SVG is an SVGFeatureError.
	Partial bool
}

// Key identifies the options in a cache key.
func (o FitOptions) Key() string {
	ink := ""
	if o.Ink != nil {
		r, g, b, a := o.Ink.RGBA()
		ink = fmt.Sprintf("%04x%04x%04x%04x", r, g, b, a)
	}
	return fmt.Sprintf("%dx%d/%dx%d/%d/%t/%s/%t/%t", o.MaxCols, o.MaxRows, o.CellWidth, o.CellHeight, o.Protocol, o.Dark, ink, o.Fill, o.Partial)
}

// Fitted is an image prepared for Cols × Rows terminal cells. Pixels fill
// exactly Cols × cell width by Rows × cell height, with the image centered on
// a transparent canvas, so the cell preview and native graphics show the same
// picture. Resource is nil when the terminal draws no images. Fitted values
// are immutable and may be shared between goroutines.
type Fitted struct {
	Cols, Rows int
	Pixels     *image.NRGBA
	Resource   *tea.TerminalImage
	// Width and Height are the image's own size in pixels.
	Width, Height int
	// Missing names SVG features that are not drawn (see FitOptions.Partial).
	Missing []string
	// encoded is the size of the PNG that the resource keeps for Kitty.
	encoded int
}

// Bytes is the memory that the fitted image keeps.
func (f Fitted) Bytes() int64 {
	var n int64
	if f.Pixels != nil {
		n += int64(cap(f.Pixels.Pix))
	}
	return n + int64(f.encoded)
}

// Fit decodes an image by its content (PNG, JPEG, GIF, WebP, BMP or SVG) and
// fits it to the options. Run it on a worker, never on Update.
func Fit(ctx context.Context, data []byte, options FitOptions) (Fitted, error) {
	if err := ctx.Err(); err != nil {
		return Fitted{}, err
	}
	if len(data) > MaxFitBytes {
		return Fitted{}, errors.New("the image is larger than 16 MiB")
	}
	cellW, cellH := options.CellWidth, options.CellHeight
	if cellW <= 0 || cellH <= 0 {
		cellW, cellH = 8, 16
	}
	if cellW > 128 || cellH > 128 {
		return Fitted{}, errors.New("the terminal cells are too large for images")
	}
	maxCols := min(options.MaxCols, maxGridCells, maxCanvas/cellW)
	maxRows := min(options.MaxRows, maxGridCells, maxCanvas/cellH)
	if maxCols <= 0 || maxRows <= 0 {
		return Fitted{}, errors.New("there is no room for the image")
	}
	var svg *svgDocument
	var raster image.Image
	var naturalW, naturalH float64
	if isSVG(data) {
		doc, err := readSVG(ctx, data, options.Dark, options.Ink, options.Partial)
		if err != nil {
			return Fitted{}, err
		}
		defer doc.close()
		svg, naturalW, naturalH = doc, doc.width, doc.height
	} else {
		pixels, err := decodeBounded(ctx, data, MaxFitPixels)
		if err != nil {
			return Fitted{}, err
		}
		raster = pixels
		naturalW, naturalH = float64(pixels.Bounds().Dx()), float64(pixels.Bounds().Dy())
	}
	if err := ctx.Err(); err != nil {
		return Fitted{}, err
	}
	if naturalW <= 0 || naturalH <= 0 {
		return Fitted{}, errors.New("the image has no size")
	}
	roomW, roomH := float64(maxCols*cellW), float64(maxRows*cellH)
	scale := math.Min(roomW/naturalW, roomH/naturalH)
	if !options.Fill {
		// Grow a small image to two rows, then fit the result in the room.
		scale = math.Min(math.Max(1, 2*float64(cellH)/naturalH), scale)
	}
	targetW, targetH := max(1, naturalW*scale), max(1, naturalH*scale)
	cols := min(maxCols, max(1, int(math.Ceil(targetW/float64(cellW)-1e-6))))
	rows := min(maxRows, max(1, int(math.Ceil(targetH/float64(cellH)-1e-6))))
	canvas := image.NewNRGBA(image.Rect(0, 0, cols*cellW, rows*cellH))
	x := (float64(canvas.Rect.Dx()) - targetW) / 2
	y := (float64(canvas.Rect.Dy()) - targetH) / 2
	var missing []string
	if svg != nil {
		missing = svg.missing
		if err := svg.draw(canvas, int(math.Round(targetW)), int(math.Round(targetH))); err != nil {
			return Fitted{}, err
		}
	} else {
		dst := image.Rect(int(math.Round(x)), int(math.Round(y)), int(math.Round(x+targetW)), int(math.Round(y+targetH)))
		xdraw.CatmullRom.Scale(canvas, dst, raster, raster.Bounds(), xdraw.Over, nil)
	}
	if err := ctx.Err(); err != nil {
		return Fitted{}, err
	}
	out := Fitted{Cols: cols, Rows: rows, Pixels: canvas, Width: int(math.Round(naturalW)), Height: int(math.Round(naturalH)), Missing: missing}
	out.Resource, out.encoded = terminalResource(canvas, options.Protocol)
	return out, nil
}

// terminalResource prepares pixels for the terminal's image protocol and
// returns the size of the PNG it keeps.
func terminalResource(canvas *image.NRGBA, protocol tea.ImageProtocol) (*tea.TerminalImage, int) {
	switch protocol {
	case tea.ImageKitty:
		var encoded bytes.Buffer
		if err := png.Encode(&encoded, canvas); err == nil {
			return tea.NewTerminalImage(encoded.Bytes(), canvas), encoded.Len()
		}
	case tea.ImageSixel:
		return tea.NewTerminalImage(nil, canvas), 0
	}
	return nil, 0
}

// decodeBounded decodes a raster image after its header shows that it has at
// most maxPixels pixels.
func decodeBounded(ctx context.Context, data []byte, maxPixels int) (image.Image, error) {
	format, err := imageFormat(ctx, data)
	if err != nil {
		return nil, err
	}
	config, _, err := image.DecodeConfig(contextReader{ctx, bytes.NewReader(data)})
	if err != nil {
		return nil, fmt.Errorf("cannot read the %s image: %w", format, err)
	}
	if config.Width > maxPixels/config.Height {
		return nil, errors.New("the image has too many pixels to show here; open it on its own")
	}
	pixels, _, err := image.Decode(contextReader{ctx, bytes.NewReader(data)})
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, fmt.Errorf("cannot decode the %s image: %w", format, err)
	}
	return pixels, nil
}
