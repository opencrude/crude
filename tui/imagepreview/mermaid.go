package imagepreview

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"image/color"
	"strings"
	"unicode/utf8"

	"github.com/go-fonts/dejavu/dejavusans"
	"github.com/go-fonts/dejavu/dejavusansbold"
	"github.com/go-fonts/dejavu/dejavusansboldoblique"
	"github.com/go-fonts/dejavu/dejavusansmono"
	"github.com/go-fonts/dejavu/dejavusansoblique"
)

// Built from tools/mermaidcodec with no host imports, like the SVG engine.
//
//go:embed mermaidcodec.wasm.gz
var mermaidCodec []byte

var mermaidCompiler = wasmCodec{gz: mermaidCodec}

// MaxMermaidBytes is the longest Mermaid source that is drawn.
const MaxMermaidBytes = 256 << 10

// maxMermaidSVG bounds the SVG that the engine returns.
const maxMermaidSVG = 16 << 20

// MermaidError reports a diagram that the engine cannot draw. Message is the
// engine's own text, such as a parse error with its line.
type MermaidError struct {
	Message string
}

func (e *MermaidError) Error() string {
	return "cannot draw the diagram: " + e.Message
}

// MermaidTheme colors a diagram from the terminal theme. A diagram that
// chooses its own theme keeps it. Nil colors keep Mermaid's defaults.
type MermaidTheme struct {
	Dark bool
	// Text is the color of labels and Line of edges and borders.
	Text, Line color.Color
	// Primary, Secondary and Tertiary fill nodes, clusters and notes.
	Primary, Secondary, Tertiary color.Color
	// Background is the surface that the diagram sits on. The diagram
	// itself stays transparent.
	Background color.Color
	// Accents color series: mind map branches, pie slices, git branches,
	// chart bars and the like, in order.
	Accents []color.Color
}

// Key identifies the theme in a cache key.
func (t MermaidTheme) Key() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%t", t.Dark)
	for _, c := range append([]color.Color{t.Text, t.Line, t.Primary, t.Secondary, t.Tertiary, t.Background}, t.Accents...) {
		b.WriteByte('/')
		b.WriteString(hexColor(c))
	}
	return b.String()
}

// WarmMermaid compiles the Mermaid engine off the UI thread. The first
// compilation takes several seconds; later starts read the compilation
// cache that WarmSVG received. Call it when a document first shows a diagram.
func WarmMermaid(ctx context.Context) error {
	return mermaidCompiler.warm(ctx)
}

// MermaidSVG lays out and draws Mermaid source as an SVG document whose text
// is outlined, so it needs no fonts to draw. Run it on a worker.
func MermaidSVG(ctx context.Context, source string, theme MermaidTheme) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	source = strings.TrimSpace(source)
	if source == "" {
		return nil, &MermaidError{Message: "the diagram is empty"}
	}
	if len(source) > MaxMermaidBytes || !utf8.ValidString(source) {
		return nil, &MermaidError{Message: "the diagram is too long or is not text"}
	}
	if err := mermaidCompiler.warm(ctx); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("cannot start the diagram renderer")
	}
	doc, err := instantiate(ctx, mermaidCompiler.engine, errors.New("the diagram took too long to draw"))
	if err != nil {
		return nil, err
	}
	defer doc.close()
	// DejaVu Sans covers Latin, Greek, Cyrillic, Arabic and Hebrew labels.
	if err := doc.fonts(dejavusans.TTF, dejavusansbold.TTF, dejavusansoblique.TTF,
		dejavusansboldoblique.TTF, dejavusansmono.TTF); err != nil {
		return nil, err
	}
	if err := doc.input([]byte(themedMermaid(source, theme))); err != nil {
		return nil, err
	}
	n, err := doc.call("render")
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, &MermaidError{Message: doc.message()}
	}
	if n > maxMermaidSVG {
		return nil, errors.New("the diagram is too large to draw")
	}
	ptr, err := doc.call("input_ptr")
	if err != nil {
		return nil, err
	}
	data, ok := doc.module.Memory().Read(uint32(ptr), uint32(n))
	if !ok {
		return nil, errors.New("cannot read the drawn diagram")
	}
	return append([]byte(nil), data...), nil
}

// FitMermaid draws Mermaid source for terminal cells, as Fit draws an SVG.
// On a dark page a diagram that picks its own light theme adapts as a
// drawing made for paper. In a diagram that takes the terminal theme, the
// colors of its style rules take Dark Reader's dark counterparts by role.
// Run it on a worker.
func FitMermaid(ctx context.Context, source string, theme MermaidTheme, options FitOptions) (result Fitted, err error) {
	if err = ctx.Err(); err != nil {
		return Fitted{}, err
	}
	if len(source) > MaxMermaidBytes {
		return Fitted{}, &MermaidError{Message: "the diagram is too long"}
	}
	slot := options.slot("mermaid", []byte(source), theme.Key())
	if hit, ok := slot.read(options); ok {
		return hit.Fitted, nil
	}
	defer func() {
		if err == nil {
			slot.save(ctx, FittedMath{Fitted: result})
		}
	}()
	if options.Page.Dark() {
		if own, dark := mermaidOwnTheme(source); own {
			options.paper = !dark
		} else {
			source = mermaidStyles(source, options.Page)
		}
	}
	svg, err := options.Sources.diagram(ctx, source, theme)
	if err != nil {
		return Fitted{}, err
	}
	options.Partial = true
	return fitSVG(ctx, svg, options, trustedSVGLimits)
}

// mermaidHead returns a diagram's front matter and directives, where it
// can pick its own theme.
func mermaidHead(source string) string {
	head := source
	if strings.HasPrefix(head, "---") {
		if end := strings.Index(head[3:], "\n---"); end >= 0 {
			head = head[:end+3]
		}
	} else {
		head = ""
	}
	for rest := source; ; {
		i := strings.Index(rest, "%%{")
		if i < 0 {
			break
		}
		end := strings.Index(rest[i:], "}%%")
		if end < 0 {
			break
		}
		head += rest[i : i+end]
		rest = rest[i+end:]
	}
	return head
}

// mermaidOwnTheme reports a diagram that picks its own theme, and whether
// that theme is Mermaid's dark one.
func mermaidOwnTheme(source string) (own, dark bool) {
	head := strings.ToLower(mermaidHead(source))
	if !strings.Contains(head, "theme") {
		return false, false
	}
	compact := strings.NewReplacer(" ", "", "\t", "", "'", "", "\"", "").Replace(head)
	return true, strings.Contains(compact, "theme:dark") || strings.Contains(compact, "darkmode:true")
}

// themedMermaid prepends an init directive with the theme, unless the
// diagram already picks a theme in its front matter or a directive.
func themedMermaid(source string, theme MermaidTheme) string {
	head := mermaidHead(source)
	if strings.Contains(strings.ToLower(head), "theme") {
		return source
	}
	vars := map[string]any{"darkMode": theme.Dark, "fontFamily": "DejaVu Sans, sans-serif"}
	set := func(c color.Color, names ...string) {
		if c == nil {
			return
		}
		for _, name := range names {
			vars[name] = hexColor(c)
		}
	}
	set(theme.Background, "background", "edgeLabelBackground")
	set(theme.Primary, "primaryColor", "mainBkg", "nodeBkg")
	set(theme.Secondary, "secondaryColor", "clusterBkg")
	set(theme.Tertiary, "tertiaryColor", "noteBkgColor")
	set(theme.Text, "primaryTextColor", "secondaryTextColor", "tertiaryTextColor", "textColor",
		"titleColor", "nodeTextColor", "noteTextColor", "labelTextColor", "signalTextColor",
		"actorTextColor", "loopTextColor", "pieTitleTextColor", "pieLegendTextColor", "pieSectionTextColor",
		"classText", "taskTextColor", "taskTextOutsideColor")
	set(theme.Line, "lineColor", "primaryBorderColor", "secondaryBorderColor", "tertiaryBorderColor",
		"nodeBorder", "clusterBorder", "noteBorderColor", "actorBorder", "actorLineColor", "signalColor",
		"pieStrokeColor", "pieOuterStrokeColor")
	if len(theme.Accents) > 0 {
		palette := make([]string, 0, 12)
		for i := range 12 {
			c := theme.Accents[i%len(theme.Accents)]
			palette = append(palette, hexColor(c))
			vars[fmt.Sprintf("cScale%d", i)] = hexColor(c)
			vars[fmt.Sprintf("pie%d", i+1)] = hexColor(c)
			if i < 8 {
				vars[fmt.Sprintf("git%d", i)] = hexColor(c)
				vars[fmt.Sprintf("fillType%d", i)] = hexColor(c)
			}
			if theme.Background != nil {
				// Labels on a series color use the surface color, which
				// contrasts with an accent in both schemes.
				vars[fmt.Sprintf("cScaleLabel%d", i)] = hexColor(theme.Background)
				if i < 8 {
					vars[fmt.Sprintf("gitBranchLabel%d", i)] = hexColor(theme.Background)
				}
			}
		}
		vars["xyChart"] = map[string]any{"plotColorPalette": strings.Join(palette, ",")}
	}
	init, err := json.Marshal(map[string]any{"theme": "base", "themeVariables": vars})
	if err != nil {
		return source
	}
	directive := "%%{init: " + string(init) + "}%%\n"
	// A directive goes after front matter, which must start the source.
	if head != "" && strings.HasPrefix(source, "---") {
		if end := strings.Index(source[3:], "\n---"); end >= 0 {
			cut := end + 3 + len("\n---")
			if nl := strings.IndexByte(source[cut:], '\n'); nl >= 0 {
				cut += nl + 1
			} else {
				cut = len(source)
			}
			return source[:cut] + directive + source[cut:]
		}
	}
	return directive + source
}

func hexColor(c color.Color) string {
	if c == nil {
		return ""
	}
	n := color.NRGBAModel.Convert(c).(color.NRGBA)
	return fmt.Sprintf("#%02x%02x%02x", n.R, n.G, n.B)
}
