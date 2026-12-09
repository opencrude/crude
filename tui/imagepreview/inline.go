package imagepreview

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/srwiley/oksvg"
	"github.com/srwiley/rasterx"
	xdraw "golang.org/x/image/draw"
)

// Inline images are the images that a document names in its text, such as
// the icons in language-server documentation. They come only from data:
// URIs: an inline image never reads a file or the network.

// MaxInlineBytes is the largest data: URI payload that an inline image
// decodes.
const MaxInlineBytes = 128 << 10

// ErrNotInline reports an image source that is not a data: URI.
var ErrNotInline = errors.New("the image is not embedded in the document")

// Inline is an image prepared for Cols × Rows terminal cells. Pixels fill
// exactly Cols × cell width by Rows × cell height, with the image centered on
// a transparent canvas, so the cell preview and native graphics show the same
// picture. Resource is nil when the terminal draws no images.
type Inline struct {
	Cols, Rows int
	Pixels     image.Image
	Resource   *tea.TerminalImage
}

// InlineOptions fits an inline image to the text around it. Cell sizes are
// the terminal's measured cell pixels; zero selects 8 × 16. Protocol is the
// terminal's image protocol; its zero value is Kitty, so a terminal without
// images passes tea.ImageNone. Dark selects the dark color scheme of an SVG
// image.
type InlineOptions struct {
	MaxCols, MaxRows      int
	CellWidth, CellHeight int
	Protocol              tea.ImageProtocol
	Dark                  bool
}

// IsDataURI reports whether an image source is a data: URI.
func IsDataURI(source string) bool {
	return len(source) > 5 && strings.EqualFold(source[:5], "data:")
}

// DataURI decodes an RFC 2397 data: URI into its payload and media type.
func DataURI(source string) ([]byte, string, error) {
	if !IsDataURI(source) {
		return nil, "", ErrNotInline
	}
	header, payload, ok := strings.Cut(source[5:], ",")
	if !ok {
		return nil, "", errors.New("the data URI has no data")
	}
	params := strings.Split(header, ";")
	mediaType := strings.ToLower(strings.TrimSpace(params[0]))
	encoded := false
	for _, param := range params[1:] {
		if strings.EqualFold(strings.TrimSpace(param), "base64") {
			encoded = true
		}
	}
	if len(payload) > MaxInlineBytes*4/3+4 {
		return nil, "", errors.New("the embedded image is too large")
	}
	var data []byte
	var err error
	if encoded {
		payload = strings.Map(func(r rune) rune {
			if r == ' ' || r == '\n' || r == '\r' || r == '\t' {
				return -1
			}
			return r
		}, payload)
		if unescaped, unescapeErr := url.PathUnescape(payload); unescapeErr == nil {
			payload = unescaped
		}
		data, err = base64.StdEncoding.DecodeString(payload)
		if err != nil {
			data, err = base64.RawStdEncoding.DecodeString(strings.TrimRight(payload, "="))
		}
	} else {
		var text string
		text, err = url.PathUnescape(payload)
		data = []byte(text)
	}
	if err != nil {
		return nil, "", fmt.Errorf("cannot decode the embedded image: %w", err)
	}
	if len(data) > MaxInlineBytes {
		return nil, "", errors.New("the embedded image is too large")
	}
	return data, mediaType, nil
}

// PrepareInline decodes the image of a data: URI and fits it to the options.
// Small images grow to two rows so a cell preview stays legible; large ones
// shrink to MaxCols × MaxRows. Run it on a worker, never on Update.
func PrepareInline(ctx context.Context, source string, options InlineOptions) (Inline, error) {
	if err := ctx.Err(); err != nil {
		return Inline{}, err
	}
	data, mediaType, err := DataURI(source)
	if err != nil {
		return Inline{}, err
	}
	cellW, cellH := options.CellWidth, options.CellHeight
	if cellW <= 0 || cellH <= 0 {
		cellW, cellH = 8, 16
	}
	if options.MaxCols <= 0 || options.MaxRows <= 0 || cellW > 128 || cellH > 128 {
		return Inline{}, errors.New("there is no room for the image")
	}
	options.MaxCols = min(options.MaxCols, 90)
	options.MaxRows = min(options.MaxRows, 6)
	svg := mediaType == "image/svg+xml" || mediaType == "" && looksLikeSVG(data)
	var icon *oksvg.SvgIcon
	var raster image.Image
	var naturalW, naturalH float64
	if svg {
		icon, naturalW, naturalH, err = readSVG(data, options.Dark)
	} else {
		raster, err = decodeInlineRaster(ctx, data)
		if raster != nil {
			naturalW, naturalH = float64(raster.Bounds().Dx()), float64(raster.Bounds().Dy())
		}
	}
	if err != nil {
		return Inline{}, err
	}
	if err := ctx.Err(); err != nil {
		return Inline{}, err
	}
	if naturalW <= 0 || naturalH <= 0 || math.IsNaN(naturalW+naturalH) || math.IsInf(naturalW+naturalH, 0) {
		return Inline{}, errors.New("the image has no size")
	}
	// Grow a small image to two rows, then fit the result in the room.
	scale := math.Max(1, 2*float64(cellH)/naturalH)
	scale = math.Min(scale, float64(options.MaxCols*cellW)/naturalW)
	scale = math.Min(scale, float64(options.MaxRows*cellH)/naturalH)
	targetW, targetH := max(1, naturalW*scale), max(1, naturalH*scale)
	cols := max(1, int(math.Ceil(targetW/float64(cellW)-1e-6)))
	rows := max(1, int(math.Ceil(targetH/float64(cellH)-1e-6)))
	canvas := image.NewNRGBA(image.Rect(0, 0, cols*cellW, rows*cellH))
	x := (float64(canvas.Rect.Dx()) - targetW) / 2
	y := (float64(canvas.Rect.Dy()) - targetH) / 2
	if svg {
		icon.SetTarget(x, y, targetW, targetH)
		w, h := canvas.Rect.Dx(), canvas.Rect.Dy()
		icon.Draw(rasterx.NewDasher(w, h, rasterx.NewScannerGV(w, h, canvas, canvas.Bounds())), 1)
	} else {
		dst := image.Rect(int(math.Round(x)), int(math.Round(y)), int(math.Round(x+targetW)), int(math.Round(y+targetH)))
		xdraw.CatmullRom.Scale(canvas, dst, raster, raster.Bounds(), xdraw.Over, nil)
	}
	if err := ctx.Err(); err != nil {
		return Inline{}, err
	}
	out := Inline{Cols: cols, Rows: rows, Pixels: canvas}
	switch options.Protocol {
	case tea.ImageKitty:
		var encoded bytes.Buffer
		if err := png.Encode(&encoded, canvas); err == nil {
			out.Resource = tea.NewTerminalImage(encoded.Bytes(), canvas)
		}
	case tea.ImageSixel:
		out.Resource = tea.NewTerminalImage(nil, canvas)
	}
	return out, nil
}

func decodeInlineRaster(ctx context.Context, data []byte) (image.Image, error) {
	r := contextReader{ctx, bytes.NewReader(data)}
	config, _, err := image.DecodeConfig(r)
	if err != nil {
		return nil, err
	}
	if config.Width <= 0 || config.Height <= 0 || config.Width > 2_000_000/config.Height {
		return nil, errors.New("the embedded image has too many pixels")
	}
	r = contextReader{ctx, bytes.NewReader(data)}
	pixels, _, err := image.Decode(r)
	return pixels, err
}

func looksLikeSVG(data []byte) bool {
	head := data[:min(len(data), 512)]
	return bytes.Contains(bytes.ToLower(head), []byte("<svg"))
}

// readSVG parses an SVG document with its style sheet applied and returns
// its natural size: the width and height attributes, else the view box.
func readSVG(data []byte, dark bool) (*oksvg.SvgIcon, float64, float64, error) {
	if err := checkInlineSVG(data); err != nil {
		return nil, 0, 0, err
	}
	data = inlineSVGStyles(data, dark)
	icon, err := oksvg.ReadIconStream(bytes.NewReader(data), oksvg.IgnoreErrorMode)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("cannot read the SVG image: %w", err)
	}
	if icon.ViewBox.W <= 0 || icon.ViewBox.H <= 0 {
		return nil, 0, 0, errors.New("the SVG image has no size")
	}
	w, h := icon.ViewBox.W, icon.ViewBox.H
	if root := svgRoot.FindSubmatch(data); root != nil {
		width, wOK := svgLength(attributeValue(root[1], "width"))
		height, hOK := svgLength(attributeValue(root[1], "height"))
		switch {
		case wOK && hOK:
			w, h = width, height
		case wOK:
			w, h = width, width*h/w
		case hOK:
			w, h = height*w/h, height
		}
	}
	return icon, w, h, nil
}

// Embedded hover icons use static drawing primitives. In particular, do not
// admit referenced elements, repeated geometry, text fonts or entity loaders.
func checkInlineSVG(data []byte) error {
	d := xml.NewDecoder(bytes.NewReader(data))
	depth, elements := 0, 0
	for {
		token, err := d.Token()
		if err == io.EOF && depth == 0 && elements != 0 {
			return nil
		}
		if err != nil {
			return err
		}
		switch t := token.(type) {
		case xml.StartElement:
			if (elements == 0 && t.Name.Local != "svg") || depth >= 16 || elements >= 128 {
				return errors.New("the embedded SVG is too complex")
			}
			depth++
			elements++
			switch t.Name.Local {
			case "svg", "g", "path", "rect", "circle", "ellipse", "line", "polygon", "polyline", "style", "title", "desc":
			default:
				return errors.New("the embedded SVG uses unsupported elements")
			}
		case xml.EndElement:
			depth--
		case xml.Directive:
			return errors.New("the embedded SVG uses unsupported directives")
		}
	}
}

var (
	svgRoot      = regexp.MustCompile(`(?is)<svg\b([^>]*)>`)
	svgStyle     = regexp.MustCompile(`(?is)<style\b[^>]*>(.*?)</style\s*>`)
	svgStartTag  = regexp.MustCompile(`(?s)<([A-Za-z][\w:.-]*)((?:\s+[^\s=/>]+\s*=\s*(?:"[^"]*"|'[^']*'))*)\s*(/?)>`)
	svgAttribute = regexp.MustCompile(`(?s)\s([^\s=/>]+)\s*=\s*("[^"]*"|'[^']*')`)
	cssComment   = regexp.MustCompile(`(?s)/\*.*?\*/`)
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

// svgLength reads a length in pixels: a number with no unit or "px".
func svgLength(value string) (float64, bool) {
	value = strings.TrimSuffix(strings.TrimSpace(value), "px")
	n, err := strconv.ParseFloat(value, 64)
	return n, err == nil && n > 0
}

// cssRule is one style rule whose selector is a tag, a .class or an #id.
type cssRule struct {
	selectors    []string
	declarations string
}

// inlineSVGStyles applies the document's style sheet to its elements as
// style attributes, which the SVG reader understands, and removes the sheet.
// It supports simple selectors and prefers-color-scheme media queries, at the
// top level or nested in a rule.
func inlineSVGStyles(data []byte, dark bool) []byte {
	sheets := svgStyle.FindAllSubmatch(data, -1)
	if len(sheets) == 0 {
		return data
	}
	var rules []cssRule
	for _, sheet := range sheets {
		if len(sheet[1]) <= 4096 {
			rules = append(rules, parseCSS(cssComment.ReplaceAllString(string(sheet[1]), ""), nil, dark, 0)...)
		}
	}
	data = svgStyle.ReplaceAll(data, nil)
	if len(rules) == 0 {
		return data
	}
	return svgStartTag.ReplaceAllFunc(data, func(tag []byte) []byte {
		m := svgStartTag.FindSubmatch(tag)
		name, attrs, closing := string(m[1]), m[2], string(m[3])
		classes := strings.Fields(attributeValue(attrs, "class"))
		id := attributeValue(attrs, "id")
		var style strings.Builder
		for _, rule := range rules[:min(len(rules), 32)] {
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
		for _, selector := range strings.Split(prelude, ",") {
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
