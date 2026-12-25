package imagepreview

import (
	"context"
	"errors"
	"image"
	"image/color"
	"math"
	"strings"
	"unicode/utf8"
)

// MaxMathBytes is the longest TeX source that FitMath lays out.
const MaxMathBytes = 64 << 10

// mathEm is the size of one em, in cell heights. KaTeX's x² is about 1.1 em
// from top to bottom, so a simple inline formula fits one text row.
const mathEm = 0.82

// MathError reports TeX that KaTeX cannot lay out. Message is KaTeX's own
// text, such as "Undefined control sequence: \foo".
type MathError struct {
	Message string
}

func (e *MathError) Error() string {
	return "cannot lay out the formula: " + e.Message
}

// MathOptions describe one formula.
type MathOptions struct {
	// Display lays out block math, centered, with its tag at the right edge.
	// Otherwise the formula is inline math in a text line.
	Display bool
}

// FittedMath is a formula or a Typst part drawn for terminal cells.
type FittedMath struct {
	Fitted
	// Baseline is the row that holds the formula's baseline, from the top.
	// Text beside an inline formula of several rows goes on this row.
	Baseline int
}

// FitMath lays out TeX with KaTeX and draws it at the text size that the
// cells imply: one em is 0.82 cell heights. A formula wider or taller than the
// room shrinks to fit; with options.Fill it also grows to fill the room.
// Display math is centered in MaxCols. options.Ink is the formula's color.
// Run it on a worker, never on Update.
func FitMath(ctx context.Context, tex string, formula MathOptions, options FitOptions) (result FittedMath, err error) {
	if err := ctx.Err(); err != nil {
		return FittedMath{}, err
	}
	tex = strings.TrimSpace(tex)
	if tex == "" {
		return FittedMath{}, &MathError{Message: "the formula is empty"}
	}
	if len(tex) > MaxMathBytes || !utf8.ValidString(tex) {
		return FittedMath{}, &MathError{Message: "the formula is too long or is not text"}
	}
	cellW, cellH, maxCols, maxRows, err := fitRoom(options)
	if err != nil {
		return FittedMath{}, err
	}
	kind := "math-inline"
	if formula.Display {
		kind = "math-display"
	}
	slot := options.slot(kind, []byte(tex), "")
	if hit, ok := slot.read(options); ok {
		return hit, nil
	}
	defer func() {
		if err == nil {
			slot.save(ctx, result)
		}
	}()
	em := mathEm * float64(cellH)
	widthEm := 0.0
	if formula.Display {
		widthEm = float64(maxCols*cellW) / em
	}
	doc, height, depth, err := readMath(ctx, tex, formula.Display, options.Ink, widthEm)
	if err != nil {
		return FittedMath{}, err
	}
	defer doc.close()
	return drawFormula(ctx, doc, em, height/(height+depth), options, cellW, cellH, maxCols, maxRows)
}

// drawFormula draws a laid-out formula or Typst part at scale pixels per
// unit of its SVG, shrunk to fit the room, or grown to fill it with
// options.Fill. ascent is the part of its height above the baseline, 0 to 1.
func drawFormula(ctx context.Context, doc *svgDocument, scale, ascent float64, options FitOptions, cellW, cellH, maxCols, maxRows int) (FittedMath, error) {
	roomW, roomH := float64(maxCols*cellW), float64(maxRows*cellH)
	if fit := math.Min(roomW/doc.width, roomH/doc.height); fit < scale || options.Fill {
		scale = fit
	}
	targetW, targetH := max(1, doc.width*scale), max(1, doc.height*scale)
	cols := min(maxCols, max(1, int(math.Ceil(targetW/float64(cellW)-1e-6))))
	rows := min(maxRows, max(1, int(math.Ceil(targetH/float64(cellH)-1e-6))))
	canvas := image.NewNRGBA(image.Rect(0, 0, cols*cellW, rows*cellH))
	if err := doc.draw(canvas, int(math.Round(targetW)), int(math.Round(targetH))); err != nil {
		return FittedMath{}, err
	}
	if err := ctx.Err(); err != nil {
		return FittedMath{}, err
	}
	// draw centers the drawing vertically, so the baseline is its ascent
	// below the top of the drawing.
	top := (float64(rows*cellH) - targetH) / 2
	baseline := 0
	if ascent > 0 && !math.IsNaN(ascent) {
		baseline = min(rows-1, max(0, int((top+targetH*min(ascent, 1))/float64(cellH)-1e-6)))
	}
	out := FittedMath{Baseline: baseline, Cols: cols, Rows: rows, Pixels: canvas,
		Width: int(math.Round(targetW)), Height: int(math.Round(targetH)), Missing: doc.missing}
	if options.typst != nil {
		// A Typst part drawn for paper: its black ink takes the text color.
		if err := options.typst.adapt(ctx, canvas, int(math.Round(targetW)), int(math.Round(targetH))); err != nil {
			return FittedMath{}, err
		}
	}
	out.Resource, out.encoded = TerminalResource(canvas, options.Protocol)
	return out, nil
}

// readMath lays out TeX in a new renderer instance. Height and depth are the
// formula's extent above and below its baseline, in ems.
func readMath(ctx context.Context, tex string, display bool, ink color.Color, widthEm float64) (*svgDocument, float64, float64, error) {
	doc, err := newSVGDocument(ctx)
	if err != nil {
		return nil, 0, 0, err
	}
	fail := func(err error) (*svgDocument, float64, float64, error) {
		doc.close()
		return nil, 0, 0, err
	}
	// KaTeX's fonts come with the formula. DejaVu Sans draws \text{} in
	// scripts that KaTeX's fonts lack, such as Persian.
	if err := doc.fonts(sansFont); err != nil {
		return fail(err)
	}
	if err := doc.input([]byte(tex)); err != nil {
		return fail(err)
	}
	if ink == nil {
		ink = color.White
	}
	c := color.NRGBAModel.Convert(ink).(color.NRGBA)
	rgba := uint64(c.R)<<24 | uint64(c.G)<<16 | uint64(c.B)<<8 | uint64(c.A)
	displayFlag := uint64(0)
	if display {
		displayFlag = 1
	}
	extent, err := doc.call("math", displayFlag, rgba, uint64(math.Float32bits(float32(widthEm))))
	if err != nil {
		return fail(err)
	}
	if extent == 0 {
		return fail(&MathError{Message: doc.message()})
	}
	height := float64(math.Float32frombits(uint32(extent >> 32)))
	depth := float64(math.Float32frombits(uint32(extent)))
	if err := doc.size(); err != nil {
		return fail(err)
	}
	return doc, height, depth, nil
}

// message reads the text that a failed step left in the input buffer.
func (d *svgDocument) message() string {
	n, err := d.call("input_len")
	if err != nil {
		return "unknown error"
	}
	ptr, err := d.call("input_ptr")
	if err != nil {
		return "unknown error"
	}
	text, ok := d.module.read(uint32(ptr), uint32(min(n, 512)))
	if !ok || len(text) == 0 {
		return "unknown error"
	}
	return strings.ToValidUTF8(string(text), "?")
}

// fitRoom checks the cell size and the room for a fitted image.
func fitRoom(options FitOptions) (cellW, cellH, maxCols, maxRows int, err error) {
	cellW, cellH = options.CellWidth, options.CellHeight
	if cellW <= 0 || cellH <= 0 {
		cellW, cellH = 8, 16
	}
	if cellW > 128 || cellH > 128 {
		return 0, 0, 0, 0, errors.New("the terminal cells are too large for images")
	}
	maxCols = min(options.MaxCols, maxGridCells, maxCanvas/cellW)
	maxRows = min(options.MaxRows, maxGridCells, maxCanvas/cellH)
	if maxCols <= 0 || maxRows <= 0 {
		return 0, 0, 0, 0, errors.New("there is no room for the image")
	}
	return cellW, cellH, maxCols, maxRows, nil
}
