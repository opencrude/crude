package imagepreview

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"

	tea "charm.land/bubbletea/v2"

	"crude/tui/recolor"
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
	// Sources is optional and does not change the result or its key.
	Sources               *Sources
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
	// Page is the dark page that pictures made for white paper adapt to:
	// the pane's background and text color. Its zero value keeps every
	// picture's own colors. Images adapt by what they show (see recolor):
	// drawings and plots take the theme, photographs keep their colors
	// and a photograph's white backdrop takes the page color.
	Page recolor.Theme
	// paper marks a drawing made for white paper with black ink, such as a
	// Typst part or a diagram's own theme: it always adapts.
	paper bool
	// typst adapts a drawn Typst part to the dark page.
	typst *typstPaper
}

// Key identifies the options in a cache key.
func (o FitOptions) Key() string {
	ink := ""
	if o.Ink != nil {
		r, g, b, a := o.Ink.RGBA()
		ink = fmt.Sprintf("%04x%04x%04x%04x", r, g, b, a)
	}
	return fmt.Sprintf("%dx%d/%dx%d/%d/%t/%s/%t/%t/%s", o.MaxCols, o.MaxRows, o.CellWidth, o.CellHeight, o.Protocol, o.Dark, ink, o.Fill, o.Partial, o.Page.Key())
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

// Fit decodes an image by its content and
// fits it to the options. Run it on a worker, never on Update.
func Fit(ctx context.Context, data []byte, options FitOptions) (result Fitted, err error) {
	if ctx.Err() == nil && len(data) <= MaxFitBytes {
		slot := options.slot("image", data, "")
		if hit, ok := slot.read(options); ok {
			return hit.Fitted, nil
		}
		defer func() {
			if err == nil {
				slot.save(ctx, FittedMath{Fitted: result})
			}
		}()
	}
	return fitSVG(ctx, data, options, fileSVGLimits)
}

// fitSVG is Fit with the limits for an SVG image.
func fitSVG(ctx context.Context, data []byte, options FitOptions, limits svgLimits) (Fitted, error) {
	if err := ctx.Err(); err != nil {
		return Fitted{}, err
	}
	if len(data) > MaxFitBytes {
		return Fitted{}, errors.New("the image is larger than 16 MiB")
	}
	cellW, cellH, maxCols, maxRows, err := fitRoom(options)
	if err != nil {
		return Fitted{}, err
	}
	var svg *svgDocument
	var raster image.Image
	if isSVG(data) {
		doc, err := readSVG(ctx, data, options.Dark, options.Ink, options.Partial, limits)
		if err != nil {
			return Fitted{}, err
		}
		defer doc.close()
		svg = doc
	} else {
		pixels, err := options.Sources.photo(ctx, data)
		if err != nil {
			return Fitted{}, err
		}
		raster = pixels
	}
	return fitSource(ctx, options, svg, raster, cellW, cellH, maxCols, maxRows)
}

func fitSource(ctx context.Context, options FitOptions, svg *svgDocument, raster image.Image, cellW, cellH, maxCols, maxRows int) (Fitted, error) {
	if err := ctx.Err(); err != nil {
		return Fitted{}, err
	}
	var naturalW, naturalH float64
	if svg != nil {
		naturalW, naturalH = svg.width, svg.height
	} else {
		naturalW, naturalH = float64(raster.Bounds().Dx()), float64(raster.Bounds().Dy())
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
		scaleRaster(ctx, canvas, dst, raster)
	}
	if err := ctx.Err(); err != nil {
		return Fitted{}, err
	}
	drawn := image.Rect(int(math.Round(x)), int(math.Round(y)), int(math.Round(x+targetW)), int(math.Round(y+targetH))).Intersect(canvas.Rect)
	adaptPicture(canvas, drawn, raster, svg != nil, options)
	out := Fitted{Cols: cols, Rows: rows, Pixels: canvas, Width: int(math.Round(naturalW)), Height: int(math.Round(naturalH)), Missing: missing}
	out.Resource, out.encoded = TerminalResource(canvas, options.Protocol)
	return out, nil
}

// TerminalResource prepares immutable pixels for the terminal's image
// protocol and returns the size of the PNG it keeps. Run it on a worker.
func TerminalResource(canvas image.Image, protocol tea.ImageProtocol) (*tea.TerminalImage, int) {
	switch protocol {
	case tea.ImageKitty:
		var encoded bytes.Buffer
		if err := encodePicture(&encoded, canvas); err == nil {
			return tea.NewTerminalImage(encoded.Bytes(), canvas), encoded.Len()
		}
	case tea.ImageSixel:
		return tea.NewTerminalImage(nil, canvas), 0
	}
	return nil, 0
}

var fastPNG = png.Encoder{CompressionLevel: png.BestSpeed}

// The PNG encoder retains its last image and writer as well as deflate
// scratch space. Reuse only small, in-memory drawings, never large source
// images, cancellable writers or arbitrary subimages.
type pngBuffers chan *png.EncoderBuffer

func (p pngBuffers) Get() *png.EncoderBuffer {
	select {
	case b := <-p:
		return b
	default:
		return nil
	}
}

func (p pngBuffers) Put(b *png.EncoderBuffer) {
	select {
	case p <- b:
	default:
	}
}

var smallPNG = png.Encoder{CompressionLevel: png.BestSpeed, BufferPool: make(pngBuffers, 2)}

func encodePicture(dst *bytes.Buffer, canvas image.Image) error {
	if p, ok := canvas.(*image.NRGBA); ok && p.Rect.Min == (image.Point{}) && cap(p.Pix) <= 64<<10 {
		return smallPNG.Encode(dst, p)
	}
	if p := paletted(canvas); p != nil {
		return fastPNG.Encode(dst, p)
	}
	if browserEncode(dst, canvas) {
		return nil
	}
	return fastPNG.Encode(dst, canvas)
}

// paletted returns the same picture with a palette, or nil if it has more than
// 256 colors. A page of text has fewer. Its PNG needs no filters, which take
// most of the time of an encoding, and is several times smaller.
func paletted(canvas image.Image) *image.Paletted {
	var pix []uint8
	var stride int
	switch p := canvas.(type) {
	case *image.RGBA:
		pix, stride = p.Pix, p.Stride
	case *image.NRGBA:
		pix, stride = p.Pix, p.Stride
	default:
		return nil
	}
	size := canvas.Bounds().Size()
	if size.X <= 0 || size.Y <= 0 {
		return nil
	}
	const slots = 1024
	var colors [slots]uint32
	var index [slots]int16 // one more than the place in the palette
	out := &image.Paletted{Pix: make([]uint8, size.X*size.Y), Stride: size.X, Rect: image.Rectangle{Max: size}}
	var last uint32
	var place uint8
	known := false
	for y := range size.Y {
		row, to := pix[y*stride:][:4*size.X], out.Pix[y*size.X:][:size.X]
		for x := range to {
			pixel := binary.NativeEndian.Uint32(row[4*x:])
			if pixel != last || !known {
				slot := pixel * 2654435761 >> 22
				for index[slot] != 0 && colors[slot] != pixel {
					slot = (slot + 1) % slots
				}
				if index[slot] == 0 {
					if len(out.Palette) == 256 {
						return nil
					}
					out.Palette = append(out.Palette, canvas.At(canvas.Bounds().Min.X+x, canvas.Bounds().Min.Y+y))
					colors[slot], index[slot] = pixel, int16(len(out.Palette))
				}
				last, place, known = pixel, uint8(index[slot]-1), true
			}
			to[x] = place
		}
	}
	return out
}

// unpaletted returns the pixels of a picture that paletted made.
func unpaletted(p *image.Paletted) *image.NRGBA {
	var colors [256]color.NRGBA
	for i, c := range p.Palette {
		colors[i] = color.NRGBAModel.Convert(c).(color.NRGBA)
	}
	out := image.NewNRGBA(image.Rectangle{Max: p.Rect.Size()})
	for y := range out.Rect.Max.Y {
		to := out.Pix[y*out.Stride:]
		for x, i := range p.Pix[y*p.Stride:][:out.Rect.Max.X] {
			c := colors[i]
			copy(to[4*x:4*x+4], []uint8{c.R, c.G, c.B, c.A})
		}
	}
	return out
}

// adaptPicture adapts a drawn picture to a dark page, before the terminal
// copy is made. Dark Reader's analysis of the source decides: a raster
// image shows at its own resolution whether it is a photograph, and a
// vector drawing never is. A drawing made for paper with black ink always
// adapts.
func adaptPicture(canvas *image.NRGBA, drawn image.Rectangle, raster image.Image, vector bool, options FitOptions) {
	filter := options.Page.Filter()
	if !filter.Active() || drawn.Empty() {
		return
	}
	treatment := recolor.Adapt
	if !options.paper {
		source, bounds := image.Image(canvas), drawn
		if raster != nil {
			source, bounds = raster, raster.Bounds()
		}
		treatment = recolor.Analyze(source, bounds).Treatment(vector)
	}
	switch treatment {
	case recolor.Adapt:
		filter.NRGBA(canvas, drawn)
	case recolor.Backdrop:
		filter.BackdropNRGBA(canvas, drawn)
	}
}
