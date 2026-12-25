package mdsyntax

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
)

// dump writes a tree with every span, for comparing two parses.
func dump(b *strings.Builder, n *Node, depth int) {
	fmt.Fprintf(b, "%s%s %v c%v m%v x%v i%v t%v %d %d %v %q", strings.Repeat(" ", depth), n.Kind, n.Span, n.Content,
		n.Marker, n.Closer, n.Info, n.TaskBox, n.Level, n.Task, n.Tight, n.Literal)
	if n.Link != nil {
		fmt.Fprintf(b, " %+v", *n.Link)
	}
	b.WriteByte('\n')
	for _, c := range n.Children {
		dump(b, c, depth+1)
	}
}

func dumpTree(t *Tree) string {
	var b strings.Builder
	for i := range t.Len() {
		dump(&b, t.Block(i), 0)
	}
	return b.String()
}

func dumpParse(src string) string {
	var b strings.Builder
	for _, n := range Parse(src, Extended).Children {
		dump(&b, n, 0)
	}
	return b.String()
}

// edits are snippets that change block structure when typed anywhere.
var edits = []string{"", "\n", "\n\n", "# ", "- ", "1. ", "> ", "```", "~~~\n", "$$", "$$\n", "---\n", "===\n",
	"    ", "|", "| a | b |\n|---|---|\n", "[x]: /u\n", "[x]", "*", "**", "`", "<div>\n", "-->", "\t", "a", "[ ] ", "\\"}

func TestTreeMatchesFullParse(t *testing.T) {
	seeds := []string{
		corpus(t, 1)[:12000],
		"---\ntitle: x\n---\n# A\n\npara [x] text\n\n- a\n- b\n\n  c\n\n> q\n\n```go\ncode\n```\n\n| a | b |\n|---|:-:|\n| 1 | 2 |\n\n$$\nx^2\n$$\n\n[x]: /old\n",
	}
	r := rand.New(rand.NewPCG(1, 2))
	for _, seed := range seeds {
		tree := NewTree(seed, Extended)
		src := seed
		for step := range 1500 {
			start := r.IntN(len(src) + 1)
			oldEnd := min(len(src), start+r.IntN(8))
			if r.IntN(3) == 0 {
				oldEnd = start
			}
			text := edits[r.IntN(len(edits))]
			next := src[:start] + text + src[oldEnd:]
			tree.Edit(next, start, oldEnd, start+len(text))
			src = next
			if got, want := dumpTree(tree), dumpParse(src); got != want {
				t.Fatalf("step %d: edit %q at %d..%d\nsource:\n%s\ngot:\n%s\nwant:\n%s", step, text, start, oldEnd, src, got, want)
			}
		}
	}
}

func BenchmarkTreeTyping(b *testing.B) {
	src := corpus(b, 4<<20)
	tree := NewTree(src, Extended)
	at := len(src) / 2
	b.ResetTimer()
	for b.Loop() {
		src = src[:at] + "a" + src[at:]
		tree.Edit(src, at, at, at+1)
		at++
	}
}

// A file can be one long line of markers. Its readers call themselves for each
// level, and a million levels ended the program.
func TestNestingIsBounded(t *testing.T) {
	const n = 1 << 20
	for name, c := range map[string]struct {
		src     string
		options Options
	}{
		"quotes":          {strings.Repeat(">", n) + "end", Extended},
		"lists":           {strings.Repeat("- ", n/8) + "end", Extended},
		"Typst lists":     {strings.Repeat("- ", n/8) + "end", TypstMarkup},
		"Typst, unclosed": {strings.Repeat("#a[", 40) + "end", TypstMarkup}, // each level doubled the time
	} {
		var depth func(*Node) int
		depth = func(n *Node) int {
			deepest := 0
			for _, child := range n.Children {
				deepest = max(deepest, depth(child))
			}
			return deepest + 1
		}
		if got := depth(Parse(c.src, c.options)); got > 2*maxNesting+10 {
			t.Errorf("%s: %d levels", name, got)
		}
	}
}
