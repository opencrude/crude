package imagepreview

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"image/color"
	"io"
	"regexp"
	"slices"
	"strings"
)

const (
	maxSVGBytes    = 4 << 20
	maxSVGElements = 20000
	maxSVGDepth    = 64
	svgNamespace   = "http://www.w3.org/2000/svg"
)

// svgLimits bound the XML of an SVG before the engine reads it.
type svgLimits struct {
	bytes, elements, depth int
}

var (
	// fileSVGLimits apply to SVG images from files and documents.
	fileSVGLimits = svgLimits{maxSVGBytes, maxSVGElements, maxSVGDepth}
	// trustedSVGLimits apply to SVG that Crude's own engines write, such as
	// a Mermaid diagram with outlined labels: larger, but still bounded.
	trustedSVGLimits = svgLimits{maxMermaidSVG, 400000, maxSVGDepth}
)

// SVGFeatureError reports an SVG that uses features Crude cannot draw.
type SVGFeatureError struct {
	// Missing names the features in the user's words, such as "external images".
	Missing []string
}

func (e *SVGFeatureError) Error() string {
	return "Crude cannot draw " + strings.Join(e.Missing, ", ") + " in SVG images"
}

// isSVG reports bytes that start like an SVG document.
func isSVG(data []byte) bool {
	head := bytes.ToLower(data[:min(len(data), 4096)])
	before0, _, ok := bytes.Cut(head, []byte("<svg"))
	if !ok {
		return false
	}
	// Only a declaration, comments, a document type or white space may
	// come before the root element.
	before := bytes.TrimSpace(before0)
	return len(before) == 0 || before[0] == '<' || bytes.HasPrefix(before, []byte("\xef\xbb\xbf"))
}

// checkSVG bounds the XML before the renderer sees it. Keep the original
// names, namespaces, text and selectors: only change unsupported subtrees,
// the inherited color and media queries that depend on the terminal theme.
func checkSVG(ctx context.Context, data []byte, dark bool, ink color.Color, limits svgLimits) (clean []byte, text bool, missing []string, err error) {
	if len(data) > limits.bytes {
		return nil, false, nil, fmt.Errorf("the SVG image is larger than %d MiB", limits.bytes>>20)
	}
	d := xml.NewDecoder(contextReader{ctx, bytes.NewReader(data)})
	var out bytes.Buffer
	var last int64
	depth, elements, skip, styleDepth := 0, 0, 0, 0
	for {
		start := d.InputOffset()
		token, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, false, nil, fmt.Errorf("the SVG image is not valid XML: %w", err)
		}
		switch t := token.(type) {
		case xml.StartElement:
			depth++
			elements++
			if depth > limits.depth || elements > limits.elements {
				return nil, false, nil, errors.New("the SVG image is too complex to draw")
			}
			if skip != 0 {
				continue
			}
			name := t.Name.Local
			foreign := t.Name.Space != "" && t.Name.Space != svgNamespace
			if depth == 1 {
				if elements != 1 || name != "svg" || foreign {
					return nil, false, nil, errors.New("the file is not an SVG image")
				}
				var sized, colored bool
				for _, a := range t.Attr {
					if a.Name.Space != "" || strings.TrimSpace(a.Value) == "" {
						continue
					}
					switch a.Name.Local {
					case "width", "height", "viewBox":
						sized = true
					case "color":
						colored = true
					}
				}
				if !sized {
					return nil, false, nil, errors.New("the SVG image has no size")
				}
				if !colored && (ink != nil || dark) {
					if ink == nil {
						ink = color.White
					}
					c := color.NRGBAModel.Convert(ink).(color.NRGBA)
					last = d.InputOffset() - 1
					if data[last-1] == '/' {
						last--
					}
					out.Write(data[:last])
					fmt.Fprintf(&out, ` color="#%02x%02x%02x"`, c.R, c.G, c.B)
				}
			}
			feature := ""
			switch {
			case foreign || name == "script" || name == "metadata":
				skip = depth
			case name == "foreignObject":
				feature = "embedded content"
			case name == "text":
				text = true
			case name == "style":
				styleDepth = depth
			case name == "image" || name == "feImage" || name == "use":
				for _, a := range t.Attr {
					if a.Name.Local != "href" || strings.HasPrefix(a.Value, "#") {
						continue
					}
					if name == "use" {
						return nil, false, nil, errors.New("the SVG image refers to another file")
					}
					if !strings.HasPrefix(a.Value, "data:image/") {
						feature = "external images"
					} else if strings.HasPrefix(a.Value, "data:image/svg+xml") {
						text = true // The embedded document can have its own labels.
					}
				}
			}
			if feature != "" {
				skip = depth
				if !slices.Contains(missing, feature) {
					missing = append(missing, feature)
				}
			}
			if skip != 0 {
				out.Write(data[last:start])
			}
		case xml.CharData:
			if skip == 0 && styleDepth == depth && depth > 0 && bytes.Contains(t, []byte("@media")) {
				out.Write(data[last:start])
				css := schemeCSS(cssComment.ReplaceAllString(string(t), ""), dark, 0)
				if err := xml.EscapeText(&out, []byte(css)); err != nil {
					return nil, false, nil, err
				}
				last = d.InputOffset()
			}
		case xml.EndElement:
			if skip == depth {
				skip = 0
				last = d.InputOffset()
			}
			if styleDepth == depth {
				styleDepth = 0
			}
			depth--
		}
	}
	if elements == 0 {
		return nil, false, nil, errors.New("the file is not an SVG image")
	}
	if last == 0 {
		return data, text, missing, nil
	}
	out.Write(data[last:])
	return out.Bytes(), text, missing, nil
}

var cssComment = regexp.MustCompile(`(?s)/\*.*?\*/`)

// schemeCSS unwraps matching media blocks, including those nested inside a
// selector. Leave CSS specificity and inheritance to the SVG engine.
func schemeCSS(css string, dark bool, depth int) string {
	if depth >= 8 {
		return ""
	}
	var out strings.Builder
	for {
		i := strings.Index(css, "@media")
		if i < 0 {
			out.WriteString(css)
			break
		}
		out.WriteString(css[:i])
		css = css[i:]
		open := strings.IndexByte(css, '{')
		if open < 0 {
			break
		}
		end := matchingBrace(css, open)
		if mediaApplies(css[:open], dark) {
			out.WriteString(schemeCSS(css[open+1:end], dark, depth+1))
		}
		css = css[min(end+1, len(css)):]
	}
	return out.String()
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
