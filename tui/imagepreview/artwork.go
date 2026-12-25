package imagepreview

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"image"
	"math"
	"strings"
	"unicode/utf8"
)

// Artwork is a vector drawing that a document places on a page at any size.
// SVG is normalized: it starts with its own root element, has a viewBox and
// carries no size of its own, so any part of it can be drawn at any scale.
type Artwork struct {
	SVG string
	// W and H are the drawing's natural size in points.
	W, H float64
}

const (
	// MaxArtworkBytes bounds one stored drawing.
	MaxArtworkBytes = 2 << 20
	// maxArtworkPixels bounds one raster. A larger view draws its parts.
	maxArtworkPixels = 16 << 20
	pointsPerPixel   = 72.0 / 96
)

// NewArtwork checks an SVG that somebody wrote and normalizes it. An SVG that
// uses features Crude cannot draw is an SVGFeatureError. Run it on a worker.
func NewArtwork(ctx context.Context, svg string) (Artwork, error) {
	return newArtwork(ctx, svg, false, fileSVGLimits)
}

func newArtwork(ctx context.Context, svg string, partial bool, limits svgLimits) (Artwork, error) {
	if len(svg) > MaxArtworkBytes {
		return Artwork{}, errors.New("the drawing is larger than 2 MiB")
	}
	// Text around the image, such as a code fence, is not part of it.
	if end := strings.LastIndex(svg, "</svg>"); end >= 0 {
		svg = svg[:end+len("</svg>")]
	}
	if start := strings.IndexByte(svg, '<'); start > 0 {
		svg = svg[start:]
	}
	if strings.Contains(svg, "xlink:") && !strings.Contains(svg, "xmlns:xlink") {
		// A web page accepts the old link prefix without its declaration.
		svg = strings.Replace(svg, "<svg", `<svg xmlns:xlink="http://www.w3.org/1999/xlink"`, 1)
	}
	doc, err := readSVG(ctx, []byte(svg), false, nil, partial, limits)
	if err != nil {
		if fault := svgFault(svg); fault != nil && ctx.Err() == nil {
			return Artwork{}, fault
		}
		return Artwork{}, err
	}
	defer doc.close()
	clean, err := normalizeSVG(svg, doc.width, doc.height)
	if err != nil {
		return Artwork{}, err
	}
	return Artwork{SVG: clean, W: doc.width * pointsPerPixel, H: doc.height * pointsPerPixel}, nil
}

// TypesetArtwork compiles Typst markup, such as a worked equation, as black
// ink on a transparent page. width wraps the text in points; zero makes the
// drawing as wide as its longest line. size is the text size, or zero to keep
// the size that part.Preamble or the markup sets. Page rules in the markup
// itself win, so a whole document keeps its own pages. A compile error is a
// TypstError.
func TypesetArtwork(ctx context.Context, sources *Sources, markup string, part TypstOptions, width, size float64) (Artwork, error) {
	markup = strings.TrimSpace(markup)
	if markup == "" {
		return Artwork{}, &TypstError{Message: "the text is empty"}
	}
	if len(markup)+len(part.Preamble) > MaxTypstBytes || !utf8.ValidString(markup) || !utf8.ValidString(part.Preamble) {
		return Artwork{}, &TypstError{Message: "the text is too long or is not text"}
	}
	var document strings.Builder
	if part.Preamble != "" {
		document.WriteString(part.Preamble)
		document.WriteByte('\n')
	}
	page := "auto"
	if width > 0 {
		page = fmt.Sprintf("%.2fpt", width)
	}
	fmt.Fprintf(&document, "#set page(width: %s, height: auto, margin: 2pt, fill: none, header: none, footer: none, numbering: none)\n", page)
	if size > 0 {
		fmt.Fprintf(&document, "#set text(size: %.2fpt)\n", size)
	}
	document.WriteString(markup)
	document.WriteByte('\n')
	drawn, err := sources.typst(ctx, document.String(), part)
	if err != nil {
		return Artwork{}, err
	}
	return newArtwork(ctx, string(drawn.svg), true, typstSVGLimits)
}

// svgFault names a mistake that the drawing engine refuses without a reason,
// so that its author can correct it.
func svgFault(svg string) error {
	d := xml.NewDecoder(strings.NewReader(svg))
	for {
		token, err := d.Token()
		if err != nil {
			return nil // readSVG reports broken XML
		}
		element, ok := token.(xml.StartElement)
		if !ok {
			continue
		}
		line, _ := d.InputPos()
		seen := make(map[xml.Name]bool, len(element.Attr))
		for _, a := range element.Attr {
			if seen[a.Name] {
				return fmt.Errorf("line %d: <%s> has the attribute %s two times", line, element.Name.Local, a.Name.Local)
			}
			seen[a.Name] = true
			if s := a.Name.Space; s != "" && s != "xmlns" && s != "xml" && !strings.Contains(s, ":") {
				return fmt.Errorf("line %d: the prefix %s: has no xmlns:%s declaration", line, s, s)
			}
		}
	}
}

// normalizeSVG rewrites only the root element. Nested content, styles and
// identifiers keep their original bytes.
func normalizeSVG(svg string, width, height float64) (string, error) {
	d := xml.NewDecoder(strings.NewReader(svg))
	for {
		start := d.InputOffset()
		token, err := d.Token()
		if err != nil {
			return "", errors.New("the drawing is not an SVG image")
		}
		root, ok := token.(xml.StartElement)
		if !ok {
			continue
		}
		end := d.InputOffset()
		if strings.HasSuffix(svg[start:end], "/>") {
			return "", errors.New("the drawing is empty")
		}
		view := fmt.Sprintf("0 0 %g %g", width, height)
		var attrs bytes.Buffer
		add := func(name, value string) {
			fmt.Fprintf(&attrs, " %s=\"", name)
			_ = xml.EscapeText(&attrs, []byte(value))
			attrs.WriteByte('"')
		}
		for _, a := range root.Attr {
			switch {
			case a.Name.Space == "xmlns":
				add("xmlns:"+a.Name.Local, a.Value)
			case a.Name.Space != "":
			case a.Name.Local == "viewBox":
				if strings.TrimSpace(a.Value) != "" {
					view = a.Value
				}
			case a.Name.Local != "xmlns" && a.Name.Local != "width" && a.Name.Local != "height" &&
				a.Name.Local != "x" && a.Name.Local != "y" && a.Name.Local != "preserveAspectRatio":
				add(a.Name.Local, a.Value)
			}
		}
		add("viewBox", view)
		return `<svg xmlns="` + svgNamespace + `"` + attrs.String() + ">" + svg[end:], nil
	}
}

// Draw draws the part of the artwork inside region when the whole of it is
// size pixels. The result's bounds are region. Its colors are those of ink
// on white paper. Run it on a worker.
func (a Artwork) Draw(ctx context.Context, size image.Point, region image.Rectangle) (*image.NRGBA, error) {
	region = region.Intersect(image.Rectangle{Max: size})
	if region.Empty() || region.Dx() > maxArtworkPixels/region.Dy() {
		return nil, errors.New("the drawing is too large to show")
	}
	body, ok := strings.CutPrefix(a.SVG, "<svg")
	if !ok {
		return nil, errors.New("the drawing is damaged")
	}
	w, h := region.Dx(), region.Dy()
	var b strings.Builder
	b.Grow(len(a.SVG) + 256)
	fmt.Fprintf(&b, `<svg xmlns="%s" width="%d" height="%d" viewBox="%d %d %d %d"><svg width="%d" height="%d"`,
		svgNamespace, w, h, region.Min.X, region.Min.Y, w, h, size.X, size.Y)
	b.WriteString(body)
	b.WriteString("</svg>")
	doc, err := readSVG(ctx, []byte(b.String()), false, nil, true, svgLimits{maxTypstSVG, 400000, maxSVGDepth + 1})
	if err != nil {
		return nil, err
	}
	defer doc.close()
	canvas := image.NewNRGBA(image.Rect(0, 0, w, h))
	if err := doc.draw(canvas, w, h); err != nil {
		return nil, err
	}
	canvas.Rect = canvas.Rect.Add(region.Min)
	return canvas, nil
}

// Colorful reports whether the artwork is an illustration, whose colors are
// its subject, and not a diagram or writing in dark ink with some color.
func (a Artwork) Colorful(ctx context.Context) (bool, error) {
	w, h := a.Fit(96, 96)
	size := image.Pt(max(1, int(w)), max(1, int(h)))
	pic, err := a.Draw(ctx, size, image.Rectangle{Max: size})
	if err != nil {
		return false, err
	}
	covered, colored := 0, 0
	for i := 0; i < len(pic.Pix); i += 4 {
		if r, g, b := pic.Pix[i], pic.Pix[i+1], pic.Pix[i+2]; pic.Pix[i+3] >= 128 {
			covered++
			if max(r, g, b)-min(r, g, b) > 40 {
				colored++
			}
		}
	}
	return colored*3 > covered, nil
}

// Fit returns the size of the artwork in a box, in points. A missing side
// follows the drawing's own proportions, and no side is ever stretched.
func (a Artwork) Fit(width, height float64) (float64, float64) {
	switch {
	case a.W <= 0 || a.H <= 0:
		return width, height
	case width <= 0 && height <= 0:
		return a.W, a.H
	case height <= 0:
		return width, width * a.H / a.W
	case width <= 0:
		return height * a.W / a.H, height
	}
	scale := math.Min(width/a.W, height/a.H)
	return a.W * scale, a.H * scale
}
