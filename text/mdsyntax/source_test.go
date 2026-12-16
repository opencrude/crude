package mdsyntax

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
)

func dumpLines(b *strings.Builder, n *Node) {
	fmt.Fprintf(b, "%s %v %v\n", n.Kind, n.Span, n.Lines)
}

func TestSourceBlocksHoldEveryLine(t *testing.T) {
	src := "a\n\nb\n" + strings.Repeat("x\n", sourceLines+2)
	doc := Parse(src, SourceCode)
	var got []string
	lines := 0
	for _, n := range doc.Children {
		if n.Kind != CodeBlock || n.Fenced {
			t.Fatalf("block %v", n.Kind)
		}
		got = append(got, fmt.Sprint(len(n.Lines)))
		for _, ln := range n.Lines {
			if strings.Contains(src[ln.Start:ln.End], "\n") {
				t.Fatalf("line %v holds a newline", ln)
			}
			lines++
		}
	}
	// a and the blank line, then b and 63 x, then 3 x and the empty line
	// after the last newline.
	if strings.Join(got, " ") != "2 64 4" {
		t.Fatalf("blocks of %s lines", strings.Join(got, " "))
	}
	if want := strings.Count(src, "\n") + 1; lines != want {
		t.Fatalf("%d lines, want %d", lines, want)
	}
	if doc := Parse("", SourceCode); len(doc.Children) != 1 || len(doc.Children[0].Lines) != 1 {
		t.Fatalf("an empty text has %d blocks", len(doc.Children))
	}
}

func TestSourceTreeMatchesFullParse(t *testing.T) {
	seed := strings.Repeat("func f() {\n\treturn 1\n}\n\n", 40) + strings.Repeat("line\n", 200)
	r := rand.New(rand.NewPCG(5, 6))
	tree := NewTree(seed, SourceCode)
	src := seed
	snippets := []string{"", "\n", "\n\n", "x", "  \n", "a\nb\nc\n"}
	for step := range 3000 {
		start := r.IntN(len(src) + 1)
		oldEnd := min(len(src), start+r.IntN(8))
		text := snippets[r.IntN(len(snippets))]
		next := src[:start] + text + src[oldEnd:]
		tree.Edit(next, start, oldEnd, start+len(text))
		src = next
		var want, got strings.Builder
		for _, n := range Parse(src, SourceCode).Children {
			dumpLines(&want, n)
		}
		for i := range tree.Len() {
			dumpLines(&got, tree.Block(i))
		}
		if got.String() != want.String() {
			t.Fatalf("step %d: edit %q at %d..%d\ngot:\n%s\nwant:\n%s", step, text, start, oldEnd, got.String(), want.String())
		}
		if len(src) > 8000 {
			src = seed
			tree.Reset(src)
		}
	}
}
