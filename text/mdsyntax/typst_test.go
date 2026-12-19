package mdsyntax

import (
	"math/rand/v2"
	"strings"
	"testing"
)

const typstSample = `#set page(paper: "a4")
#show heading: it => {
  set text(blue)
  it
}

= Introduction <intro>
This is *strong* and _emphasis_ with ` + "`raw`" + ` and $x^2$, see @intro.
A second line \
breaks here. Visit https://typst.app/docs. -- and --- and ~ and ...

== Lists
- one
- two
  continued
  - nested
+ first
+ second

3. third
/ Term: what it means

$ sum_(i=1)^n i = (n(n+1))/2 $

#figure(
  table(columns: 2, [a], [b]),
  caption: [A table],
)

` + "```rust\nfn main() {}\n```" + `

// a comment
/* a block
   comment */
Text with #box[inline] code, #link("https://x.org")[a link] and #strong[bold].
`

func kinds(n *Node, depth int, b *strings.Builder) {
	b.WriteString(strings.Repeat(" ", depth))
	b.WriteString(n.Kind.String())
	b.WriteByte('\n')
	for _, c := range n.Children {
		kinds(c, depth+1, b)
	}
}

func TestTypstBlocks(t *testing.T) {
	doc := Parse(typstSample, TypstMarkup)
	var got []string
	for _, b := range doc.Children {
		got = append(got, b.Kind.String())
	}
	want := []string{"code_expr", "code_expr", "heading", "paragraph", "heading", "list", "list", "list", "math_block",
		"code_expr", "code_block", "html_block", "html_block", "paragraph"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		var b strings.Builder
		kinds(doc, 0, &b)
		t.Fatalf("blocks %v, want %v\n%s", got, want, b.String())
	}
	show := doc.Children[1]
	if typstSample[show.Info.Start:show.Info.End] != "show" || len(show.Lines) != 4 {
		t.Fatalf("#show block: info %q, %d lines", typstSample[show.Info.Start:show.Info.End], len(show.Lines))
	}
	h := doc.Children[2]
	if h.Level != 1 || typstSample[h.Content.Start:h.Content.End] != "Introduction <intro>" {
		t.Fatalf("heading level %d content %q", h.Level, typstSample[h.Content.Start:h.Content.End])
	}
	bullets := doc.Children[5]
	if bullets.Delimiter != '-' || len(bullets.Children) != 2 || len(bullets.Children[1].Children) != 2 ||
		bullets.Children[1].Children[1].Kind != List {
		var b strings.Builder
		kinds(bullets, 0, &b)
		t.Fatalf("bullet list:\n%s", b.String())
	}
	enum := doc.Children[6]
	if !enum.Ordered || len(enum.Children) != 3 || enum.Children[1].Number != 2 || enum.Children[2].Number != 3 || enum.Tight {
		t.Fatalf("enum: ordered %v, %d items, tight %v", enum.Ordered, len(enum.Children), enum.Tight)
	}
	term := doc.Children[7].Children[0].Children[0]
	if term.Children[0].Kind != Strong || typstSample[term.Children[0].Content.Start:term.Children[0].Content.End] != "Term" {
		t.Fatalf("term: first node %v", term.Children[0].Kind)
	}
	math := doc.Children[8]
	if typstSample[math.Marker.Start:math.Marker.End] != "$" || typstSample[math.Closer.Start:math.Closer.End] != "$" {
		t.Fatal("block equation markers")
	}
	code := doc.Children[10]
	if code.Literal != "fn main() {}" || typstSample[code.Info.Start:code.Info.End] != "rust" {
		t.Fatalf("raw block %q", code.Literal)
	}
}

func TestTypstInlines(t *testing.T) {
	doc := Parse(typstSample, TypstMarkup)
	var got []string
	doc.Walk(func(n *Node) bool {
		if !n.Kind.IsBlock() && n.Kind != Text && n.Kind != SoftBreak {
			got = append(got, n.Kind.String()+":"+typstSample[n.Start:n.End])
		}
		return true
	})
	want := []string{
		"html_inline:<intro>",
		"strong:*strong*", "emph:_emphasis_", "code:`raw`", "math_inline:$x^2$", "html_inline:@intro",
		`linebreak:\`, "autolink:https://typst.app/docs",
		"embed:#box[inline]", `link:#link("https://x.org")[a link]`, "strong:#strong[bold]",
	}
	var filtered []string
	for _, g := range got {
		if !strings.HasPrefix(g, "strong:Term") {
			filtered = append(filtered, g)
		}
	}
	if strings.Join(filtered, "\n") != strings.Join(want, "\n") {
		t.Fatalf("inlines:\n%s\nwant:\n%s", strings.Join(filtered, "\n"), strings.Join(want, "\n"))
	}
}

func TestTypstTextStaysText(t *testing.T) {
	for _, src := range []string{"a*b*c", "cost $5", "#notclosed(", "= ", "-1 degrees", "x_1 and y", "#x-y"} {
		doc := Parse(src, TypstMarkup)
		if len(doc.Children) == 0 {
			t.Fatalf("%q: no blocks", src)
		}
	}
	doc := Parse("a*b*c", TypstMarkup)
	if p := doc.Children[0]; len(p.Children) != 1 || p.Children[0].Kind != Text {
		t.Fatal("* inside a word made strong text")
	}
}

var typstEdits = []string{"", "\n", "\n\n", "= ", "- ", "+ ", "1. ", "/ ", "```", "```\n", "$", "$ ", " $\n", "#", "#set ",
	"#f(", ")", "[", "]", "{", "}", "  ", "*", "_", "`", "//", "/*", "*/", "\\", "a", "\"", "<x>", "@"}

func TestTypstTreeMatchesFullParse(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	tree := NewTree(typstSample, TypstMarkup)
	src := typstSample
	for step := range 3000 {
		start := r.IntN(len(src) + 1)
		oldEnd := min(len(src), start+r.IntN(8))
		if r.IntN(3) == 0 {
			oldEnd = start
		}
		text := typstEdits[r.IntN(len(typstEdits))]
		next := src[:start] + text + src[oldEnd:]
		tree.Edit(next, start, oldEnd, start+len(text))
		src = next
		var want strings.Builder
		for _, n := range Parse(src, TypstMarkup).Children {
			dump(&want, n, 0)
		}
		if got := dumpTree(tree); got != want.String() {
			g, w := strings.Split(got, "\n"), strings.Split(want.String(), "\n")
			i := 0
			for i < len(g) && i < len(w) && g[i] == w[i] {
				i++
			}
			t.Fatalf("step %d: edit %q at %d..%d\nsource:\n%q\nfirst difference at line %d:\ngot:  %s\nwant: %s", step, text, start, oldEnd, src, i,
				strings.Join(g[max(0, i-2):min(len(g), i+3)], "\n"), strings.Join(w[max(0, i-2):min(len(w), i+3)], "\n"))
		}
		fresh := NewTree(src, TypstMarkup)
		if got, want := tree.Preamble(tree.Len()), fresh.Preamble(fresh.Len()); got != want {
			t.Fatalf("step %d: preamble %q, want %q", step, got, want)
		}
		if len(src) > 6000 {
			src = typstSample
			tree.Reset(src)
		}
	}
}

func TestTypstDocumentTemplateDrawsOnce(t *testing.T) {
	const src = `#import "@preview/charged-ieee:0.1.4": ieee
#show : ieee.with(
  title: [Results],
)
#show math.equation: set text(blue)
Equation $x^2$.`
	tree := NewTree(src, TypstMarkup)
	if tree.Len() != 4 || IsRule(src, tree.Block(1)) {
		t.Fatal("document title is not a drawable block")
	}
	if got, want := tree.Preamble(3), "#import \"@preview/charged-ieee:0.1.4\": ieee\n#show math.equation: set text(blue)\n"; got != want {
		t.Fatalf("equation preamble %q, want %q", got, want)
	}
}

func TestTypstPreamble(t *testing.T) {
	src := "#set text(size: 9pt)\n\n= Title\n\n#let x = 1\n\nBody $x$\n\n#import \"a.typ\"\n"
	tree := NewTree(src, TypstMarkup)
	var kinds []string
	for i := range tree.Len() {
		kinds = append(kinds, tree.Block(i).Kind.String())
	}
	if got := strings.Join(kinds, " "); got != "code_expr heading code_expr paragraph code_expr" {
		t.Fatalf("blocks %s", got)
	}
	if got := tree.Preamble(0); got != "" {
		t.Fatalf("preamble before the first block %q", got)
	}
	if got, want := tree.Preamble(3), "#set text(size: 9pt)\n#let x = 1\n"; got != want {
		t.Fatalf("preamble %q, want %q", got, want)
	}
	if !strings.HasSuffix(tree.Preamble(tree.Len()), "#import \"a.typ\"\n") {
		t.Fatal("later parts lost their module import")
	}
	// Editing a rule changes every block after it.
	at := strings.Index(src, "9pt")
	next := src[:at] + "1" + src[at:]
	first, end := tree.Edit(next, at, at, at+1)
	if first != 0 || end != tree.Len() {
		t.Fatalf("changed %d..%d, want 0..%d", first, end, tree.Len())
	}
}

func BenchmarkTypstParse(b *testing.B) {
	src := strings.Repeat(typstSample, 2000)
	b.SetBytes(int64(len(src)))
	for b.Loop() {
		tree := NewTree(src, TypstMarkup)
		tree.Block(tree.Len() / 2)
	}
}

func TestTypstLineBreaks(t *testing.T) {
	for src, want := range map[string]string{
		"a \\ b\n":    "text:a  linebreak:\\  text:b",
		"a \\  \nb\n": "text:a  linebreak:\\   text:b",
		"a\\\nb\n":    "text:a linebreak:\\ text:b",
		"a\nb\n":      "text:a softbreak: text:b",
	} {
		doc := Parse(src, TypstMarkup)
		var got []string
		for _, n := range doc.Children[0].Children {
			got = append(got, n.Kind.String()+":"+src[n.Start:n.End])
		}
		if strings.Join(got, " ") != want {
			t.Errorf("%q: %s, want %s", src, strings.Join(got, " "), want)
		}
	}
}

func TestTypstInlineMathOwnsItsContinuation(t *testing.T) {
	src := "Before `$` and $a " + "\n+ b \n- c$, then $d$.\n+ actual list item\n"
	doc := Parse(src, TypstMarkup)
	if len(doc.Children) != 2 || doc.Children[0].Kind != Paragraph || doc.Children[1].Kind != List {
		t.Fatalf("formula operators became list markers: %v", doc.Children)
	}
	var eq []string
	doc.Children[0].Walk(func(n *Node) bool {
		if n.Kind == InlineMath {
			eq = append(eq, src[n.Start:n.End])
		}
		return true
	})
	if strings.Join(eq, "|") != "$a \n+ b \n- c$|$d$" {
		t.Fatal(eq)
	}
}
