package mdsyntax

import (
	"slices"
	"sort"
	"strings"
)

// Tree is a document that parses again only the blocks an edit touched.
// An edit parses from the clean line start before it until the parser
// reaches, after the edit, a clean line start of the old text: from there
// on the old blocks are still right and only move. Blocks after an edit
// move lazily, when they are read, so typing in a large document costs
// the size of the block under the caret.
type Tree struct {
	src     string
	options Options
	blocks  []treeBlock
	// clean are the clean line starts, in order; the first is 0.
	clean []int
	refs  Refs
	// rules are the indexes of the Typst blocks that set up the blocks
	// after them: imports, set, show and let rules, in order.
	rules []int
}

type treeBlock struct {
	node *Node
	// delta is a move not yet applied to node.
	delta int
	// defines marks a block with link reference definitions.
	defines bool
	// counts are the Typst figures and equations that the block numbers.
	counts typstCounts
}

func (t *Tree) block(src string, n *Node) treeBlock {
	b := treeBlock{node: n, defines: defines(n)}
	if t.options.Typst {
		b.counts = countTypst(src, n)
	}
	return b
}

func sumCounts(blocks []treeBlock) (sum typstCounts) {
	for i := range blocks {
		for kind, n := range blocks[i].counts {
			sum[kind] += n
		}
	}
	return sum
}

// Numbering is the Typst code that continues the numbers of the figures and
// equations before block i, so that block i draws "Figure 3" and not
// "Figure 1". It is empty when block i has nothing to number.
func (t *Tree) Numbering(i int) string {
	own := t.blocks[i].counts
	if own == (typstCounts{}) {
		return ""
	}
	return sumCounts(t.blocks[:i]).advance(own)
}

// NewTree parses src.
func NewTree(src string, options Options) *Tree {
	t := &Tree{options: options}
	t.Reset(src)
	return t
}

// Reset parses src from the start.
func (t *Tree) Reset(src string) {
	t.src = src
	f := ParseBlocks(src, 0, t.options, nil)
	t.blocks = t.blocks[:0]
	t.rules = t.rules[:0]
	for i, b := range f.Blocks {
		t.blocks = append(t.blocks, t.block(src, b))
		if IsRule(src, b) {
			t.rules = append(t.rules, i)
		}
	}
	t.clean = f.Clean
	t.refs = f.Refs
}

// Source is the text the tree describes.
func (t *Tree) Source() string { return t.src }

// Options are the extensions the tree parses.
func (t *Tree) Options() Options { return t.options }

// Refs are the document's link reference definitions.
func (t *Tree) Refs() Refs { return t.refs }

// Len is the number of top-level blocks.
func (t *Tree) Len() int { return len(t.blocks) }

// Start is the offset of block i without moving it.
func (t *Tree) Start(i int) int { return t.blocks[i].node.Start + t.blocks[i].delta }

// End is the end of block i without moving it.
func (t *Tree) End(i int) int { return t.blocks[i].node.End + t.blocks[i].delta }

// Block returns top-level block i with its inline content.
func (t *Tree) Block(i int) *Node {
	b := &t.blocks[i]
	if b.delta != 0 {
		b.node.Shift(b.delta)
		b.delta = 0
	}
	Inlines(t.src, b.node, t.options, t.refs)
	return b.node
}

// Find returns the index of the first block that ends at or after offset,
// or Len when there is none. The block at offset, if any, is that one.
func (t *Tree) Find(offset int) int {
	return sort.Search(len(t.blocks), func(i int) bool { return t.End(i) >= offset })
}

// Clean returns the last clean line start at or before offset.
func (t *Tree) Clean(offset int) int {
	i := sort.SearchInts(t.clean, offset+1) - 1
	return t.clean[max(0, i)]
}

// Edit updates the tree after src replaced the old text's bytes
// [start, oldEnd) with the new bytes [start, newEnd). src is the whole new
// text. It returns the range of block indexes that changed, [first, end),
// in the new tree.
func (t *Tree) Edit(src string, start, oldEnd, newEnd int) (first, end int) {
	delta := newEnd - oldEnd
	from := t.Clean(start)
	// Old clean starts after the edit, in new offsets, where the parser can
	// stop: text from there on is unchanged.
	at := sort.SearchInts(t.clean, oldEnd)
	if at < len(t.clean) && t.clean[at] < oldEnd {
		at++
	}
	stopOld := -1
	f := ParseBlocks(src, from, t.options, func(offset int) bool {
		if offset < newEnd {
			return false
		}
		old := offset - delta
		for at < len(t.clean) && t.clean[at] < old {
			at++
		}
		if at < len(t.clean) && t.clean[at] == old {
			stopOld = old
			return true
		}
		return false
	})
	first = sort.Search(len(t.blocks), func(i int) bool { return t.Start(i) >= from })
	last := len(t.blocks)
	if stopOld >= 0 {
		last = sort.Search(len(t.blocks), func(i int) bool { return t.Start(i) >= stopOld })
	}
	refsChanged := len(f.Refs) > 0
	for _, b := range t.blocks[first:last] {
		refsChanged = refsChanged || b.defines
	}
	fresh := make([]treeBlock, len(f.Blocks))
	var freshRules []int
	for i, b := range f.Blocks {
		fresh[i] = t.block(src, b)
		if IsRule(src, b) {
			freshRules = append(freshRules, first+i)
		}
	}
	recounted := sumCounts(t.blocks[first:last]) != sumCounts(fresh)
	t.blocks = slices.Replace(t.blocks, first, last, fresh...)
	end = first + len(fresh)
	// A changed rule changes how every later block draws.
	ruleFrom, ruleTo := sort.SearchInts(t.rules, first), sort.SearchInts(t.rules, last)
	rulesChanged := ruleFrom < ruleTo || len(freshRules) > 0
	t.rules = slices.Replace(t.rules, ruleFrom, ruleTo, freshRules...)
	for i := ruleFrom + len(freshRules); i < len(t.rules); i++ {
		t.rules[i] += end - last
	}
	for i := end; i < len(t.blocks); i++ {
		t.blocks[i].delta += delta
	}
	cleanFrom := sort.SearchInts(t.clean, from)
	cleanTo := len(t.clean)
	if stopOld >= 0 {
		cleanTo = sort.SearchInts(t.clean, stopOld)
	}
	tail := t.clean[cleanTo:]
	for i := range tail {
		tail[i] += delta
	}
	t.clean = slices.Replace(t.clean, cleanFrom, cleanTo, f.Clean...)
	t.src = src
	if refsChanged {
		t.refs = Refs{}
		for i := range t.blocks {
			b := &t.blocks[i]
			if !b.defines {
				continue
			}
			b.node.Walk(func(n *Node) bool {
				if n.Kind == LinkDefinition {
					if _, dup := t.refs[n.Literal]; !dup {
						t.refs[n.Literal] = n
					}
				}
				return n.Kind.IsBlock()
			})
		}
		// Every reference link may now point elsewhere.
		for _, b := range t.blocks {
			clearInlines(b.node)
		}
		first, end = 0, len(t.blocks)
	}
	if rulesChanged || recounted {
		end = len(t.blocks)
	}
	return first, end
}

// Preamble is the text of the Typst rules before block i, one per line,
// which set up how block i draws.
func (t *Tree) Preamble(i int) string {
	n := sort.SearchInts(t.rules, i)
	if n == 0 {
		return ""
	}
	var b strings.Builder
	for _, r := range t.rules[:n] {
		b.WriteString(t.src[t.Start(r):t.End(r)])
		b.WriteByte('\n')
	}
	return b.String()
}

// IsRule reports whether n is a Typst import, set, show or let rule, which sets
// up the markup after it.
func IsRule(src string, n *Node) bool {
	if n.Kind != CodeExpr {
		return false
	}
	switch src[n.Info.Start:n.Info.End] {
	case "show":
		// A selector styles matching elements. A selectorless transform
		// wraps the document itself: draw its front matter at the rule,
		// not another copy around every subsequent formula and figure.
		return !strings.HasPrefix(strings.TrimLeft(src[n.Info.End:n.End], " \t"), ":")
	case "set", "let", "import":
		return true
	}
	return false
}

func defines(n *Node) bool {
	found := false
	n.Walk(func(n *Node) bool {
		found = found || n.Kind == LinkDefinition
		return !found && n.Kind.IsBlock()
	})
	return found
}

func clearInlines(n *Node) {
	n.Walk(func(n *Node) bool {
		if !n.parsed {
			return false
		}
		n.parsed = false
		switch n.Kind {
		case Paragraph, Heading, TableCell:
			n.Children = nil
			return false
		}
		return true
	})
}
