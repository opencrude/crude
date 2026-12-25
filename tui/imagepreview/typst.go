package imagepreview

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"crude/tui/recolor"
)

// MaxTypstBytes is the longest Typst part, preamble included, that is drawn.
const MaxTypstBytes = 256 << 10

// maxTypstSVG bounds the SVG that the engine returns.
const maxTypstSVG = 16 << 20

// typstSVGLimits apply to the SVG that the Typst engine writes: its glyphs
// are outlines, so a page of text has many elements.
var typstSVGLimits = svgLimits{maxTypstSVG, 400000, maxSVGDepth}

// typstPoints is the text size of a drawn part. One em is mathEm cell
// heights, the same as a TeX formula, so Typst and TeX math match.
const typstPoints = 11

// TypstFragment lets a part of a document name labels and sources that are in
// another part. The compiler sees only this part, so it would refuse them.
// They show as they do in the live text, such as "@results". The rules come
// before the document's own, which win.
const TypstFragment = `#show ref: it => context if it.element == none and query(bibliography).len() == 0 { "@" + str(it.target) } else { it }
#show cite: it => context if query(bibliography).len() == 0 { "@" + str(it.key) } else { it }
#show footnote: it => context if type(it.body) == label and query(it.body).len() == 0 { super(str(it.body)) } else { it }
`

// TypstError reports a Typst part that does not compile. Message is the
// compiler's own text, such as "unknown variable: foo".
type TypstError struct {
	Message string
}

func (e *TypstError) Error() string {
	return "cannot draw the Typst part: " + e.Message
}

// TypstOptions describe one part of a Typst document.
type TypstOptions struct {
	// Imports is nil for isolated content. Bundled packages are always available.
	Imports *TypstImports
	// Display lays out a block as wide as the room. Otherwise the part is
	// inline in a line of text, as wide as its content.
	Display bool
	// Preamble holds the document's own rules that come before the part,
	// such as #import, #set, #show and #let lines, so the part looks as it does in
	// the whole document. When the part does not compile with them, it is
	// drawn without them, so one broken rule does not hide every part.
	Preamble string
}

// WarmTypst compiles the Typst engine off the UI thread. Call it when a
// document first shows a Typst part.
func WarmTypst(ctx context.Context) error {
	return typstCompiler.warm(ctx)
}

// FitTypst compiles a part of a Typst document, such as an equation or a
// #figure, and draws it at the text size that the cells imply, like FitMath.
// The part is Typst markup, so an equation keeps its dollar signs.
// options.Ink colors its text. Run it on a worker, never on Update.
func FitTypst(ctx context.Context, source string, part TypstOptions, options FitOptions) (result FittedMath, err error) {
	if err := ctx.Err(); err != nil {
		return FittedMath{}, err
	}
	source = strings.TrimSpace(source)
	if source == "" {
		return FittedMath{}, &TypstError{Message: "the part is empty"}
	}
	if len(source)+len(part.Preamble) > MaxTypstBytes || !utf8.ValidString(source) || !utf8.ValidString(part.Preamble) {
		return FittedMath{}, &TypstError{Message: "the part is too long or is not text"}
	}
	cellW, cellH, maxCols, maxRows, err := fitRoom(options)
	if err != nil {
		return FittedMath{}, err
	}
	slot := options.slot("typst", []byte(source), fmt.Sprintf("%t:%s", part.Display, part.Preamble))
	if hit, ok := slot.read(options); ok {
		return hit, nil
	}
	portable := true
	var date *dateWindow
	defer func() {
		if err == nil && portable {
			slot.saveDuring(ctx, result, date)
		}
	}()
	em := mathEm * float64(cellH)
	perPoint := em / typstPoints
	width := float64(maxCols*cellW) / perPoint
	// On a dark page, draw the part as its author sees it: black ink on
	// white paper. The page's filter then gives every color its dark
	// counterpart, as it does for a PDF page, so black text takes the text
	// color and a white box the background. Otherwise draw in the text color.
	ink, paper := options.Ink, options.Page.Dark()
	if paper {
		ink = color.Black
	}
	compile := func(part TypstOptions, ink color.Color) ([]byte, float64, error) {
		v, err := options.Sources.typst(ctx, TypstFragment+typstDocument(source, part, ink, width), part)
		if _, broken := err.(*TypstError); broken && part.Preamble != "" {
			portable = false // a failed preamble may depend on a missing project file
			part.Preamble = ""
			// Keep the original error when the standalone retry also fails. In
			// particular, do not replace a package error with "unknown variable".
			if fallback, retryErr := options.Sources.typst(ctx, TypstFragment+typstDocument(source, part, ink, width), part); retryErr == nil {
				v, err = fallback, nil
			}
		}
		date = date.intersect(v.date)
		portable = portable && v.portable
		return v.svg, v.ascent, err
	}
	svg, ascent, err := compile(part, ink)
	if err == nil && paper {
		options.typst, svg, err = newTypstPaper(ctx, svg, options, maxCols*cellW)
	}
	if err != nil {
		return FittedMath{}, err
	}
	doc, err := readSVG(ctx, svg, options.Dark, ink, true, typstSVGLimits)
	if err != nil {
		return FittedMath{}, err
	}
	defer doc.close()
	// The SVG gives its size in points, which the SVG engine reads as
	// 96 pixels per inch.
	perUnit := perPoint * 72 / 96
	if !part.Display {
		// An inline part sits on the text's baseline; a block has none.
		return drawFormula(ctx, doc, perUnit, ascent, options, cellW, cellH, maxCols, maxRows)
	}
	if doc.height*perUnit > float64(maxRows*cellH) {
		// A template can impose a paper size even on two lines of text.
		// Draw once at reading width and fit the ink, not the empty sheet.
		// Bound the temporary guest raster even for a long stack of pages.
		scale := min(perUnit, float64(maxCols*cellW)/doc.width, maxCanvas/doc.height)
		page, err := doc.render(max(1, int(math.Round(doc.width*scale))), max(1, int(math.Round(doc.height*scale))))
		if err != nil {
			return FittedMath{}, err
		}
		if options.typst != nil {
			sheet := image.NewNRGBA(page.Rect)
			draw.Draw(sheet, sheet.Rect, page, image.Point{}, draw.Src)
			if err := options.typst.adapt(ctx, sheet, sheet.Rect.Dx(), sheet.Rect.Dy()); err != nil {
				return FittedMath{}, err
			}
			page = image.NewRGBA(sheet.Rect)
			draw.Draw(page, page.Rect, sheet, image.Point{}, draw.Src)
			options.Page = recolor.Theme{}
		}
		bounds := inkRows(page.Pix, page.Stride, page.Rect)
		if bounds.Empty() {
			return FittedMath{}, nil
		}
		fitted, err := fitSource(ctx, options, nil, page.SubImage(bounds), cellW, cellH, maxCols, maxRows)
		fitted.Missing = doc.missing
		return FittedMath{Fitted: fitted}, err
	}
	fitted, err := drawFormula(ctx, doc, perUnit, 0, options, cellW, cellH, maxCols, maxRows)
	if p := fitted.Pixels; p != nil && inkRows(p.Pix, p.Stride, p.Rect).Empty() {
		// A rule with no front matter must keep its editable source.
		return FittedMath{}, nil
	}
	return fitted, err
}

// inkRows trims only fully transparent outer rows. Horizontal alignment,
// spacing between items and opaque page backgrounds remain intact.
func inkRows(pixels []byte, stride int, bounds image.Rectangle) image.Rectangle {
	blank := func(row int) bool {
		start := row * stride
		for i := start + 3; i < start+bounds.Dx()*4; i += 4 {
			if pixels[i] != 0 {
				return false
			}
		}
		return true
	}
	for bounds.Min.Y < bounds.Max.Y && blank(bounds.Min.Y) {
		bounds.Min.Y++
	}
	for bounds.Min.Y < bounds.Max.Y && blank(bounds.Max.Y-1) {
		bounds.Max.Y--
	}
	return bounds
}

// typstDocument wraps a part in a page that fits it. The page rules come
// after the preamble, so a document's own page size or text size cannot
// make the picture a full page. An inline part starts with a transparent,
// zero-width marker, whose baseline is the line's.
func typstDocument(source string, part TypstOptions, ink color.Color, widthPoints float64) string {
	if ink == nil {
		ink = color.White
	}
	c := color.NRGBAModel.Convert(ink).(color.NRGBA)
	var b strings.Builder
	if part.Preamble != "" {
		b.WriteString(part.Preamble)
		b.WriteString("\n")
	}
	width := "auto"
	if part.Display {
		width = fmt.Sprintf("%.2fpt", widthPoints)
	}
	fmt.Fprintf(&b, "#set page(width: %s, height: auto, margin: 0pt, fill: none, header: none, footer: none, numbering: none, background: none, foreground: none)\n", width)
	// The page holds the glyphs' own bounds, so descenders and tall
	// fractions are not cut at the cap height and the baseline.
	fmt.Fprintf(&b, "#set text(fill: rgb(%d, %d, %d, %d), size: %dpt, top-edge: \"bounds\", bottom-edge: \"bounds\")\n", c.R, c.G, c.B, c.A, typstPoints)
	if !part.Display {
		b.WriteString("#box(width: 0pt, text(fill: rgb(0, 0, 0, 0))[x])")
	}
	b.WriteString(source)
	b.WriteString("\n")
	return b.String()
}

// typstSVG compiles a whole Typst document and returns its pages as an SVG
// document whose text is outlined, and the part of the first page's height
// above its first baseline.
func (s *Sources) typstSVG(ctx context.Context, document string, imports *TypstImports) (vector, error) {
	if err := typstCompiler.warm(ctx); err != nil {
		if ctx.Err() != nil {
			return vector{}, ctx.Err()
		}
		return vector{}, errors.New("cannot start the Typst renderer")
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	scope := imports.Key()
	if imports != nil && imports.Scope == "" {
		scope = ""
	} // a provider without a stable scope is never pooled
	doc, err := s.partCompiler(ctx, scope)
	if err != nil {
		return vector{}, err
	}
	retained := false
	defer func() {
		if !retained {
			doc.close()
		}
	}()
	portable := true
	n, err := s.renderTypst(ctx, doc, document, imports, &portable)
	if err != nil {
		return vector{}, err
	}
	if n == 0 {
		return vector{}, &TypstError{Message: doc.message()}
	}
	if n > maxTypstSVG {
		return vector{}, errors.New("the Typst part is too large to draw")
	}
	baseline, err := doc.call("baseline")
	if err != nil {
		return vector{}, err
	}
	height, err := doc.call("height")
	if err != nil {
		return vector{}, err
	}
	ptr, err := doc.call("input_ptr")
	if err != nil {
		return vector{}, err
	}
	data, ok := doc.module.read(uint32(ptr), uint32(n))
	if !ok {
		return vector{}, errors.New("cannot read the drawn Typst part")
	}
	ascent := 0.0
	if height > 0 {
		ascent = float64(baseline) / float64(height)
	}
	from, err := doc.call("date_from")
	if err != nil {
		return vector{}, err
	}
	until, err := doc.call("date_until")
	if err != nil {
		return vector{}, err
	}
	out := vector{svg: append([]byte(nil), data...), ascent: ascent, portable: portable}
	if int64(from) != math.MinInt64 || int64(until) != math.MaxInt64 {
		out.portable = false
		if s != nil {
			_, zone := s.asOf.Zone()
			out.date = &dateWindow{int64(from), int64(until), zone}
			out.portable = portable && out.date.valid(s.asOf)
		}
	}
	if s != nil && scope != "" && out.portable && out.date == nil && ctx.Err() == nil {
		retained = s.worker.keep(scope, doc)
	}
	return out, nil
}
