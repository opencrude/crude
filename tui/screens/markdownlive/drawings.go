package markdownlive

import (
	"strings"

	"crude/text/mdsyntax"
)

// DrawingKind is the language of a part that a document draws.
type DrawingKind string

// The parts of a Markdown document that show as pictures of their source.
const (
	DrawMath    DrawingKind = "math"
	DrawMermaid DrawingKind = "mermaid"
	DrawTypst   DrawingKind = "typst"
)

// Drawing is a formula or a diagram in a Markdown document.
type Drawing struct {
	Kind    DrawingKind
	Line    int // from one
	Source  string
	Display bool
}

// Drawings returns the formulas and diagrams between two lines, from one, in
// reading order. It follows the same rules as the view.
func Drawings(src string, first, last int) []Drawing {
	var out []Drawing
	tree := mdsyntax.NewTree(src, mdsyntax.Extended)
	line, at := 1, 0
	for i := range tree.Len() {
		tree.Block(i).Walk(func(n *mdsyntax.Node) bool {
			d := Drawing{Display: true}
			switch n.Kind {
			case mdsyntax.MathBlock:
				d.Kind, d.Source = DrawMath, codeText(src, n.Lines)
			case mdsyntax.InlineMath:
				d.Kind, d.Source, d.Display = DrawMath, n.Literal, n.Level == 2
			case mdsyntax.CodeBlock:
				d.Source = codeText(src, n.Lines)
				switch lang := codeLang(src, n); {
				case lang == "mermaid":
					d.Kind = DrawMermaid
				case lang == "typst":
					d.Kind = DrawTypst
				case isMath(lang):
					d.Kind = DrawMath
				}
			}
			if d.Kind == "" || strings.TrimSpace(d.Source) == "" {
				return true
			}
			line += strings.Count(src[at:n.Start], "\n")
			at = n.Start
			end := line + strings.Count(src[n.Start:n.End], "\n")
			if d.Line = line; end >= first && line <= last {
				out = append(out, d)
			}
			return false
		})
	}
	return out
}

// TypstRules is the text of the rules, such as #import and #set, that come
// before an offset and set up how the document draws after it.
func TypstRules(src string, offset int) string {
	tree := mdsyntax.NewTree(src, mdsyntax.TypstMarkup)
	i := tree.Find(offset)
	if i == tree.Len() {
		return tree.Preamble(i)
	}
	return tree.Preamble(i) + tree.Numbering(i)
}
