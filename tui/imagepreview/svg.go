package imagepreview

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"image"
	"image/color"
	"io"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/srwiley/oksvg"
	"github.com/srwiley/rasterx"
)

// SVG images are drawn with oksvg from a checked copy of the document. The
// check bounds the work, removes parts that oksvg would draw wrongly (the
// shapes inside a clip path or a mask would show as ordinary shapes) and
// names what is not drawn. Nothing in an SVG reads a file or the network.

const (
	maxSVGBytes    = 4 << 20
	maxSVGElements = 20000
	maxSVGDepth    = 64
	// A reused shape is drawn again for each use. Bound uses times the
	// elements that a use can name.
	maxSVGUseWork  = 200000
	maxSVGStyle    = 64 << 10
	maxSVGRules    = 256
	svgNamespace   = "http://www.w3.org/2000/svg"
	xlinkNamespace = "http://www.w3.org/1999/xlink"
)

// SVGFeatureError reports an SVG that uses features Crude cannot draw.
type SVGFeatureError struct {
	// Missing names the features in the user's words, such as "text".
	Missing []string
}

func (e *SVGFeatureError) Error() string {
	return "Crude cannot draw " + strings.Join(e.Missing, ", ") + " in SVG images"
}

// svgDrawn are the elements oksvg draws, or uses to draw. Children of a
// link or a switch are drawn as ordinary content.
var svgDrawn = map[string]bool{
	"svg": true, "g": true, "path": true, "rect": true, "circle": true, "ellipse": true, "line": true,
	"polygon": true, "polyline": true, "linearGradient": true, "radialGradient": true, "stop": true,
	"defs": true, "style": true, "title": true, "desc": true, "a": true, "switch": true,
}

// svgUnsupported are the elements whose content oksvg cannot draw, with
// the feature they give a picture.
var svgUnsupported = map[string]string{
	"text": "text", "tspan": "text", "textPath": "text",
	"image": "embedded images", "foreignObject": "embedded content",
	"clipPath": "clipping", "mask": "masks", "filter": "filters",
	"pattern": "patterns", "marker": "markers", "symbol": "symbols",
}

// svgSilent are elements that draw nothing in a still picture.
var svgSilent = map[string]bool{
	"metadata": true, "animate": true, "animateMotion": true, "animateTransform": true, "set": true,
	"script": true, "cursor": true, "view": true,
}

// svgDocument is a parsed SVG with its natural size in pixels.
type svgDocument struct {
	icon          *oksvg.SvgIcon
	width, height float64
	missing       []string
}

// isSVG reports bytes that start like an SVG document.
func isSVG(data []byte) bool {
	head := bytes.ToLower(data[:min(len(data), 4096)])
	at := bytes.Index(head, []byte("<svg"))
	if at < 0 {
		return false
	}
	// Only a declaration, comments, a document type or white space may
	// come before the root element.
	before := bytes.TrimSpace(head[:at])
	return len(before) == 0 || before[0] == '<' || bytes.HasPrefix(before, []byte("\xef\xbb\xbf"))
}

// readSVG reads an SVG for the color scheme. ink is currentColor. When
// partial is false, an SVG that uses a feature Crude cannot draw is an
// SVGFeatureError; otherwise the document names the features it leaves out.
func readSVG(data []byte, dark bool, ink color.Color, partial bool) (svgDocument, error) {
	if len(data) > maxSVGBytes {
		return svgDocument{}, errors.New("the SVG image is larger than 4 MiB")
	}
	clean, missing, err := checkSVG(data)
	if err != nil {
		return svgDocument{}, err
	}
	if len(missing) > 0 && !partial {
		return svgDocument{}, &SVGFeatureError{Missing: missing}
	}
	clean = inlineSVGStyles(clean, dark)
	if bytes.Contains(clean, []byte("currentColor")) {
		if ink == nil {
			ink = color.Black
			if dark {
				ink = color.White
			}
		}
		r, g, b, _ := ink.RGBA()
		clean = bytes.ReplaceAll(clean, []byte("currentColor"), fmt.Appendf(nil, "#%02x%02x%02x", r>>8, g>>8, b>>8))
	}
	icon, err := oksvg.ReadIconStream(bytes.NewReader(clean), oksvg.IgnoreErrorMode)
	if err != nil {
		return svgDocument{}, fmt.Errorf("cannot read the SVG image: %w", err)
	}
	w, h := icon.ViewBox.W, icon.ViewBox.H
	if root := svgRoot.FindSubmatch(clean); root != nil {
		width, wOK := svgLength(attributeValue(root[1], "width"))
		height, hOK := svgLength(attributeValue(root[1], "height"))
		switch {
		case wOK && hOK:
			w, h = width, height
		case wOK && w > 0:
			w, h = width, width*h/w
		case hOK && h > 0:
			w, h = height*w/h, height
		case wOK:
			w, h = width, width
		case hOK:
			w, h = height, height
		}
		if icon.ViewBox.W <= 0 || icon.ViewBox.H <= 0 {
			// Without a view box the drawing uses its own units.
			icon.ViewBox.W, icon.ViewBox.H = w, h
		}
	}
	if w <= 0 || h <= 0 || math.IsNaN(w+h) || math.IsInf(w+h, 0) || icon.ViewBox.W <= 0 || icon.ViewBox.H <= 0 {
		return svgDocument{}, errors.New("the SVG image has no size")
	}
	return svgDocument{icon: icon, width: w, height: h, missing: missing}, nil
}

// draw paints the document at (x, y) with size w × h on a transparent canvas.
func (d svgDocument) draw(canvas *image.NRGBA, x, y, w, h float64) {
	d.icon.SetTarget(x, y, w, h)
	cw, ch := canvas.Rect.Dx(), canvas.Rect.Dy()
	d.icon.Draw(rasterx.NewDasher(cw, ch, rasterx.NewScannerGV(cw, ch, canvas, canvas.Bounds())), 1)
}

// checkSVG bounds an SVG and returns it without the parts oksvg cannot draw
// correctly, with those parts named in the user's words.
func checkSVG(data []byte) ([]byte, []string, error) {
	type span struct{ start, end int64 }
	d := xml.NewDecoder(bytes.NewReader(data))
	var cuts []span
	var missing []string
	depth, elements, uses, defsElements, inDefs := 0, 0, 0, 0, 0
	skip, skipStart := 0, int64(0)
	var names []string
	for {
		start := d.InputOffset()
		token, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, nil, fmt.Errorf("the SVG image is not valid XML: %w", err)
		}
		switch t := token.(type) {
		case xml.StartElement:
			depth++
			elements++
			if depth > maxSVGDepth || elements > maxSVGElements {
				return nil, nil, errors.New("the SVG image is too complex to draw")
			}
			if elements == 1 && (t.Name.Local != "svg" || t.Name.Space != "" && t.Name.Space != svgNamespace) {
				return nil, nil, errors.New("the file is not an SVG image")
			}
			names = append(names, t.Name.Local)
			if inDefs > 0 {
				defsElements++
			}
			if skip > 0 {
				skip++
				continue
			}
			name := t.Name.Local
			feature, unsupported := svgUnsupported[name]
			foreign := t.Name.Space != "" && t.Name.Space != svgNamespace
			switch {
			case foreign || svgSilent[name]:
				skip = 1
			case unsupported:
				skip = 1
				if !slices.Contains(missing, feature) {
					missing = append(missing, feature)
				}
			case name == "use":
				if inDefs > 0 {
					// A use inside a reused shape could repeat without end.
					skip = 1
					if !slices.Contains(missing, "nested reused shapes") {
						missing = append(missing, "nested reused shapes")
					}
					break
				}
				for _, attr := range t.Attr {
					if attr.Name.Local == "href" && (attr.Name.Space == "" || attr.Name.Space == xlinkNamespace || attr.Name.Space == "xlink") &&
						!strings.HasPrefix(attr.Value, "#") {
						return nil, nil, errors.New("the SVG image refers to another file")
					}
				}
				uses++
			case !svgDrawn[name]:
				// An unknown element draws nothing; oksvg would draw its
				// children as if they were in its parent.
				skip = 1
			case name == "defs":
				inDefs++
			}
			if skip == 1 {
				skipStart = start
			}
		case xml.EndElement:
			depth--
			name := ""
			if n := len(names); n > 0 {
				name, names = names[n-1], names[:n-1]
			}
			if skip > 0 {
				if skip--; skip == 0 {
					cuts = append(cuts, span{skipStart, d.InputOffset()})
				}
				continue
			}
			if name == "defs" {
				inDefs--
			}
		}
	}
	if elements == 0 {
		return nil, nil, errors.New("the file is not an SVG image")
	}
	if uses*max(1, defsElements) > maxSVGUseWork {
		return nil, nil, errors.New("the SVG image is too complex to draw")
	}
	if len(cuts) == 0 {
		return data, missing, nil
	}
	out := make([]byte, 0, len(data))
	last := int64(0)
	for _, cut := range cuts {
		out = append(out, data[last:cut.start]...)
		last = cut.end
	}
	return append(out, data[last:]...), missing, nil
}

var (
	svgRoot      = regexp.MustCompile(`(?is)<svg\b([^>]*)>`)
	svgStyle     = regexp.MustCompile(`(?is)<style\b[^>]*>(.*?)</style\s*>`)
	svgStartTag  = regexp.MustCompile(`(?s)<([A-Za-z][\w:.-]*)((?:\s+[^\s=/>]+\s*=\s*(?:"[^"]*"|'[^']*'))*)\s*(/?)>`)
	svgAttribute = regexp.MustCompile(`(?s)\s([^\s=/>]+)\s*=\s*("[^"]*"|'[^']*')`)
	cssComment   = regexp.MustCompile(`(?s)/\*.*?\*/`)
	cdata        = regexp.MustCompile(`(?s)<!\[CDATA\[(.*?)\]\]>`)
	// cssSimpleSelector is a tag, a .class, an #id or *.
	cssSimpleSelector = regexp.MustCompile(`^(\*|[A-Za-z][\w-]*|[.#][\w-]+)$`)
)

func attributeValue(attrs []byte, name string) string {
	for _, m := range svgAttribute.FindAllSubmatch(attrs, -1) {
		if strings.EqualFold(string(m[1]), name) {
			return string(m[2][1 : len(m[2])-1])
		}
	}
	return ""
}

// svgLength reads an absolute length in pixels. A percentage, or a unit that
// depends on the page, is not a natural size.
func svgLength(value string) (float64, bool) {
	value = strings.TrimSpace(value)
	scale := 1.0
	for _, unit := range []struct {
		suffix string
		pixels float64
	}{{"px", 1}, {"pt", 4.0 / 3}, {"pc", 16}, {"mm", 96 / 25.4}, {"cm", 96 / 2.54}, {"in", 96}, {"em", 16}} {
		if strings.HasSuffix(value, unit.suffix) {
			value, scale = strings.TrimSuffix(value, unit.suffix), unit.pixels
			break
		}
	}
	n, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
	return n * scale, err == nil && n > 0 && !math.IsInf(n, 0)
}

// cssRule is one style rule whose selector is a tag, a .class or an #id.
type cssRule struct {
	selectors    []string
	declarations string
}

// inlineSVGStyles applies the document's style sheets to its elements as
// style attributes, which the SVG reader understands, and removes the
// sheets. It supports simple selectors and prefers-color-scheme media
// queries, at the top level or nested in a rule.
func inlineSVGStyles(data []byte, dark bool) []byte {
	sheets := svgStyle.FindAllSubmatch(data, -1)
	if len(sheets) == 0 {
		return data
	}
	var rules []cssRule
	for _, sheet := range sheets {
		body := cdata.ReplaceAll(sheet[1], []byte("$1"))
		if len(body) <= maxSVGStyle {
			rules = append(rules, parseCSS(cssComment.ReplaceAllString(string(body), ""), nil, dark, 0)...)
		}
	}
	data = svgStyle.ReplaceAll(data, nil)
	if len(rules) == 0 {
		return data
	}
	rules = rules[:min(len(rules), maxSVGRules)]
	return svgStartTag.ReplaceAllFunc(data, func(tag []byte) []byte {
		m := svgStartTag.FindSubmatch(tag)
		name, attrs, closing := string(m[1]), m[2], string(m[3])
		classes := strings.Fields(attributeValue(attrs, "class"))
		id := attributeValue(attrs, "id")
		var style strings.Builder
		for _, rule := range rules {
			for _, selector := range rule.selectors {
				if selector == name || selector == "*" || id != "" && selector == "#"+id ||
					strings.HasPrefix(selector, ".") && slices.Contains(classes, selector[1:]) {
					style.WriteString(rule.declarations)
					style.WriteByte(';')
					break
				}
			}
		}
		if style.Len() == 0 {
			return tag
		}
		inline := attributeValue(attrs, "style")
		attrs = svgAttribute.ReplaceAllFunc(attrs, func(attr []byte) []byte {
			if a := svgAttribute.FindSubmatch(attr); strings.EqualFold(string(a[1]), "style") {
				return nil
			}
			return attr
		})
		value := strings.ReplaceAll(style.String()+inline, `"`, "'")
		return []byte("<" + name + string(attrs) + ` style="` + value + `"` + closing + ">")
	})
}

// parseCSS returns the rules of a style sheet or of one rule's body. A
// rule's own declarations come first, so a nested block that matches
// overrides them. A media block applies only when it asks for the current
// color scheme; nested in a rule, it applies to the rule's selectors.
func parseCSS(css string, selectors []string, dark bool, depth int) []cssRule {
	if depth >= 4 {
		return nil
	}
	var own strings.Builder
	var nested []cssRule
	for i := 0; i < len(css); {
		open := strings.IndexAny(css[i:], "{};")
		if open < 0 {
			own.WriteString(css[i:])
			break
		}
		open += i
		switch css[open] {
		case ';':
			own.WriteString(css[i : open+1])
			i = open + 1
			continue
		case '}':
			i = open + 1
			continue
		}
		prelude := strings.TrimSpace(css[i:open])
		end := matchingBrace(css, open)
		body := css[open+1 : end]
		i = min(len(css), end+1)
		if strings.HasPrefix(prelude, "@") {
			if mediaApplies(prelude, dark) {
				nested = append(nested, parseCSS(body, selectors, dark, depth+1)...)
			}
			continue
		}
		var simple []string
		for selector := range strings.SplitSeq(prelude, ",") {
			if selector = strings.TrimSpace(selector); cssSimpleSelector.MatchString(selector) {
				simple = append(simple, selector)
			}
		}
		if len(simple) > 0 {
			nested = append(nested, parseCSS(body, simple, dark, depth+1)...)
		}
	}
	var rules []cssRule
	if text := strings.TrimSpace(own.String()); text != "" && len(selectors) > 0 {
		rules = append(rules, cssRule{selectors: selectors, declarations: text})
	}
	return append(rules, nested...)
}

func matchingBrace(css string, open int) int {
	depth := 0
	for i := open; i < len(css); i++ {
		switch css[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return len(css)
}

// mediaApplies reports whether a media rule matches: only a
// prefers-color-scheme condition for the current scheme does.
func mediaApplies(prelude string, dark bool) bool {
	p := strings.ToLower(strings.Join(strings.Fields(prelude), ""))
	if !strings.HasPrefix(p, "@media") {
		return false
	}
	switch {
	case strings.Contains(p, "prefers-color-scheme:dark"):
		return dark
	case strings.Contains(p, "prefers-color-scheme:light"):
		return !dark
	}
	return false
}
