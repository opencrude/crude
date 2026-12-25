package imagepreview

import (
	"context"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"math"
	"time"
)

// errNoExport reports an operation that a renderer does not have.
var errNoExport = errors.New("the renderer does not support this operation")

// guest is one instance of a bundled renderer with its own memory. One
// worker owns it. A computer runs it in this process, and a browser in a
// worker beside the shell.
type guest interface {
	call(ctx context.Context, name string, args ...uint64) (uint64, error)
	// read returns guest memory that is valid until the next call.
	read(ptr, n uint32) ([]byte, bool)
	write(ptr uint32, data []byte) bool
	// font gives a bundled font to the document's font database.
	font(d *svgDocument, file font) error
	size() uint32
	close()
}

// font is a text font that comes with Crude.
type font struct {
	file string
	data []byte // nil where the font is beside the renderer
}

type svgDocument struct {
	ctx           context.Context
	cancel        context.CancelFunc
	module        guest
	width, height float64
	missing       []string
}

func (d *svgDocument) close() {
	d.cancel()
	d.module.close()
}

func readSVG(ctx context.Context, data []byte, dark bool, ink color.Color, partial bool, limits svgLimits) (*svgDocument, error) {
	clean, text, missing, err := checkSVG(ctx, data, dark, ink, limits)
	if err != nil {
		return nil, err
	}
	if !partial && len(missing) != 0 {
		return nil, &SVGFeatureError{Missing: missing}
	}
	doc, err := newSVGDocument(ctx)
	if err != nil {
		return nil, err
	}
	doc.missing = missing
	if err := doc.parse(clean, text); err != nil {
		doc.close()
		return nil, err
	}
	return doc, nil
}

// newSVGDocument starts one renderer instance with its own memory and time
// budget. The caller closes it.
func newSVGDocument(ctx context.Context) (*svgDocument, error) {
	if err := svgCompiler.warm(ctx); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("cannot start the SVG renderer")
	}
	return svgCompiler.instantiate(ctx, errors.New("the SVG image took too long to draw"))
}

const drawTimeout = 5 * time.Second

// call uses the fixed ABI in tools/svgcodec/src/lib.rs. Never show a guest
// trap or stack trace as part of the document.
func (d *svgDocument) call(name string, args ...uint64) (uint64, error) {
	result, err := d.module.call(d.ctx, name, args...)
	switch cause := context.Cause(d.ctx); {
	case err == nil:
		return result, nil
	case errors.Is(err, errNoExport):
		return 0, err
	case cause != nil:
		return 0, cause
	}
	return 0, errors.New("the SVG image is too complex to draw")
}

func (d *svgDocument) input(data []byte) error {
	ptr, err := d.call("input", uint64(len(data)))
	if err != nil {
		return err
	}
	if !d.module.write(uint32(ptr), data) {
		return errors.New("cannot load the SVG image")
	}
	return nil
}

// fonts loads the bundled text fonts into the document's font database.
func (d *svgDocument) fonts(files ...font) error {
	for _, file := range files {
		if err := d.module.font(d, file); err != nil {
			return err
		}
	}
	return nil
}

func (d *svgDocument) parse(data []byte, text bool) error {
	if text {
		if err := d.fonts(sansFont, sansBoldFont, sansObliqueFont,
			sansBoldObliqueFont, monoFont, serifFont); err != nil {
			return err
		}
	}
	if err := d.input(data); err != nil {
		return err
	}
	return d.size()
}

// size parses the document in the input buffer and keeps its size.
func (d *svgDocument) size() error {
	size, err := d.call("parse")
	if err != nil {
		return err
	}
	d.width = float64(math.Float32frombits(uint32(size >> 32)))
	d.height = float64(math.Float32frombits(uint32(size)))
	if d.width <= 0 || d.height <= 0 || math.IsNaN(d.width+d.height) || math.IsInf(d.width+d.height, 0) {
		return errors.New("cannot read the SVG image or its size")
	}
	return nil
}

// render returns premultiplied pixels borrowed from the guest. They are
// valid only until the next guest call or close.
func (d *svgDocument) render(w, h int) (*image.RGBA, error) {
	ptr, err := d.call("render", uint64(w), uint64(h))
	if err != nil {
		return nil, err
	}
	pixels, ok := d.module.read(uint32(ptr), uint32(w*h*4))
	if !ok {
		return nil, errors.New("cannot draw the SVG image")
	}
	return &image.RGBA{Pix: pixels, Stride: w * 4, Rect: image.Rect(0, 0, w, h)}, context.Cause(d.ctx)
}

func (d *svgDocument) draw(canvas *image.NRGBA, w, h int) error {
	src, err := d.render(w, h)
	if err != nil {
		return err
	}
	// tiny-skia returns premultiplied RGBA. Copy out of guest memory and
	// unpremultiply once, keeping the cell padding transparent.
	offset := image.Pt((canvas.Rect.Dx()-w)/2, (canvas.Rect.Dy()-h)/2)
	draw.Draw(canvas, src.Rect.Add(offset), src, image.Point{}, draw.Src)
	return context.Cause(d.ctx)
}
