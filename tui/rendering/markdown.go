package rendering

import (
	"bytes"
	"fmt"
	"image/color"
	"reflect"
	"slices"

	"crude/tui/theme"

	"charm.land/glamour/v2/ansi"
	"charm.land/glamour/v2/styles"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// MarkdownRenderer is Glamour's ANSI node renderer over a goldmark parser that
// does not recognize raw HTML. Chat text is not a web page: models routinely
// write literal tags (<context>, Vec<T>), and Glamour sanitizes recognized HTML
// away, silently deleting the user's or model's words. With HTML parsing off,
// every angle bracket stays ordinary text and no escaping pass is needed.
type MarkdownRenderer struct {
	md      goldmark.Markdown
	options ansi.Options
}

// Render returns the ANSI-styled Markdown projection of in.
func (r *MarkdownRenderer) Render(in string) (string, error) {
	var buf bytes.Buffer
	err := r.md.Convert([]byte(in), &buf)
	return buf.String(), err
}

// MarkdownDocument is Goldmark's parsed source. Its geometry is not known
// until the owning content box is laid out.
type MarkdownDocument struct {
	source []byte
	node   ast.Node
}

func (r *MarkdownRenderer) Parse(in string) MarkdownDocument {
	source := []byte(in)
	return MarkdownDocument{source, r.md.Parser().Parse(text.NewReader(source))}
}

func (r *MarkdownRenderer) renderParsed(doc MarkdownDocument, trace ansi.SourceTrace) (string, error) {
	options := r.options
	if trace != nil {
		options.Source = trace
	}
	out := renderer.NewRenderer(renderer.WithNodeRenderers(util.Prioritized(ansi.NewRenderer(options), 1000)))
	var buf bytes.Buffer
	err := out.Render(&buf, doc.source, doc.node)
	return buf.String(), err
}

func newMarkdownRenderer(options ansi.Options) *MarkdownRenderer {
	withoutHTML := func(values []util.PrioritizedValue, html any) []util.PrioritizedValue {
		return slices.DeleteFunc(values, func(value util.PrioritizedValue) bool {
			return reflect.TypeOf(value.Value) == reflect.TypeOf(html)
		})
	}
	md := goldmark.New(
		goldmark.WithParser(parser.NewParser(
			parser.WithBlockParsers(withBlockStarts(withoutHTML(parser.DefaultBlockParsers(), parser.NewHTMLBlockParser()))...),
			parser.WithInlineParsers(withSpacedPaths(withoutHTML(parser.DefaultInlineParsers(), parser.NewRawHTMLParser()))...),
			parser.WithParagraphTransformers(parser.DefaultParagraphTransformers()...),
		)),
		// Same extensions and options as glamour.NewTermRenderer.
		goldmark.WithExtensions(extension.GFM, extension.DefinitionList),
		goldmark.WithParserOptions(parser.WithAutoHeadingID(),
			parser.WithASTTransformers(util.Prioritized(fileReferences{}, 200), util.Prioritized(documentLinks{}, 100))),
	)
	md.SetRenderer(renderer.NewRenderer(renderer.WithNodeRenderers(util.Prioritized(ansi.NewRenderer(options), 1000))))
	return &MarkdownRenderer{md: md, options: options}
}

// MakeMdRenderer lays out Markdown in a content box of exactly width columns.
// Its caller owns the viewport, margins, and any reserved transcript chrome.
func MakeMdRenderer(width int, th *theme.Theme) *MarkdownRenderer {
	return MakeProjectMarkdown(width, th, nil)
}

// MakeProjectMarkdown projects file link labels before wrapping. The label
// provider belongs to this renderer; it never changes the source or target.
func MakeProjectMarkdown(width int, th *theme.Theme, label func(string) (string, string)) *MarkdownRenderer {
	style := styles.DarkStyleConfig
	c := th.Colors
	r, g, b, _ := c.Bg.RGBA()
	light := 299*r+587*g+114*b >= 500*65535
	if light {
		style = styles.LightStyleConfig
	}
	ink := func(value color.Color) *string {
		r, g, b, _ := value.RGBA()
		return new(fmt.Sprintf("#%02x%02x%02x", r>>8, g>>8, b>>8))
	}
	style.Document.Color = ink(c.Fg)
	// Links and images take the theme's colors in every theme, so a link in
	// a rendered document looks like a link in any other text (ui.LinkRole).
	style.Link.Color, style.LinkText.Color = ink(c.Accent2), ink(c.Success)
	style.Image.Color, style.ImageText.Color = ink(c.Code.Function), ink(c.Muted)
	// Retain Glamour's established heading/inline-code hierarchy. A blanket
	// Text.Color overrides inherited heading colours, not just prose.
	if light {
		style.Code.Color = ink(c.Code.Keyword)
		style.HorizontalRule.Color = ink(c.Border)
	}
	style.Document.Margin = new(uint(0))
	style.CodeBlock.Margin = new(uint(0))
	style.CodeBlock.Chroma = &ansi.Chroma{
		Text:                ansi.StylePrimitive{Color: ink(c.Fg)},
		Error:               ansi.StylePrimitive{Color: ink(c.Error)},
		Comment:             ansi.StylePrimitive{Color: ink(c.Code.Comment)},
		CommentPreproc:      ansi.StylePrimitive{Color: ink(c.Code.Type)},
		Keyword:             ansi.StylePrimitive{Color: ink(c.Code.Keyword)},
		KeywordReserved:     ansi.StylePrimitive{Color: ink(c.Code.Keyword)},
		KeywordNamespace:    ansi.StylePrimitive{Color: ink(c.Code.Keyword)},
		KeywordType:         ansi.StylePrimitive{Color: ink(c.Code.Type)},
		Operator:            ansi.StylePrimitive{Color: ink(c.Code.Operator)},
		Punctuation:         ansi.StylePrimitive{Color: ink(c.Fg)},
		Name:                ansi.StylePrimitive{Color: ink(c.Fg)},
		NameBuiltin:         ansi.StylePrimitive{Color: ink(c.Code.Type)},
		NameTag:             ansi.StylePrimitive{Color: ink(c.Success)},
		NameAttribute:       ansi.StylePrimitive{Color: ink(c.Code.Property)},
		NameClass:           ansi.StylePrimitive{Color: ink(c.Code.Type)},
		NameConstant:        ansi.StylePrimitive{Color: ink(c.Code.Number)},
		NameDecorator:       ansi.StylePrimitive{Color: ink(c.Code.Function)},
		NameFunction:        ansi.StylePrimitive{Color: ink(c.Code.Function)},
		LiteralNumber:       ansi.StylePrimitive{Color: ink(c.Code.Number)},
		LiteralString:       ansi.StylePrimitive{Color: ink(c.Code.String)},
		LiteralStringEscape: ansi.StylePrimitive{Color: ink(c.Code.Type)},
		GenericDeleted:      ansi.StylePrimitive{Color: ink(c.Diff.Delete)},
		GenericInserted:     ansi.StylePrimitive{Color: ink(c.Diff.Add)},
		GenericStrong:       ansi.StylePrimitive{Color: ink(c.Fg)},
		GenericSubheading:   ansi.StylePrimitive{Color: ink(c.Fg)},
	}
	style.CodeBlock.Color = ink(c.Fg)
	style.CodeBlock.BackgroundColor = ink(c.Code.Bg)
	style.CodeBlock.BlockPrefix = ""
	style.Paragraph.Margin = new(uint(0))
	style.Heading.Margin = new(uint(0))
	style.List.Margin = new(uint(0))
	style.Table.Margin = new(uint(0))

	return newMarkdownRenderer(ansi.Options{ChromaFormatter: codeFormatter, LinkLabel: label, WordWrap: max(1, width), Styles: style, BalanceTableColumns: true})
}

// MarkdownImage is an image that a Markdown document names. Link is the
// destination of the link that encloses the image, as in a badge that opens
// a page; it is empty for an image outside a link.
type MarkdownImage struct {
	Alt, Destination, Link string
}

// ImageCaption formats a loaded image like its file link before loading.
func (r *MarkdownRenderer) ImageCaption(image MarkdownImage) string {
	prefix, text := r.options.Caption(image.Alt, image.Destination)
	return prefix + text
}

// RemoveImages removes the images that drop selects, so the document renders
// without them. A link left with no text goes with its image. It changes this
// parsed document only, never its source.
func (d MarkdownDocument) RemoveImages(drop func(MarkdownImage) bool) {
	var remove []*ast.Image
	d.walkImages(func(n *ast.Image) {
		if drop(d.markdownImage(n)) {
			remove = append(remove, n)
		}
	})
	for _, n := range remove {
		parent := n.Parent()
		if parent == nil {
			continue
		}
		parent.RemoveChild(parent, n)
		if link, ok := parent.(*ast.Link); ok && !link.HasChildren() {
			if outer := link.Parent(); outer != nil {
				outer.RemoveChild(outer, link)
			}
		}
	}
}

func (d MarkdownDocument) walkImages(visit func(*ast.Image)) {
	if d.node == nil {
		return
	}
	_ = ast.Walk(d.node, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if image, ok := n.(*ast.Image); ok && entering {
			visit(image)
			return ast.WalkSkipChildren, nil
		}
		return ast.WalkContinue, nil
	})
}

func (d MarkdownDocument) markdownImage(n *ast.Image) MarkdownImage {
	var alt bytes.Buffer
	_ = ast.Walk(n, func(child ast.Node, entering bool) (ast.WalkStatus, error) {
		if t, ok := child.(*ast.Text); ok && entering {
			alt.Write(t.Segment.Value(d.source))
		}
		return ast.WalkContinue, nil
	})
	image := MarkdownImage{Alt: alt.String(), Destination: string(n.Destination)}
	if link, ok := n.Parent().(*ast.Link); ok {
		image.Link = string(link.Destination)
	}
	return image
}
