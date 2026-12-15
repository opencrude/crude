package mdsyntax

import (
	"slices"
	"sort"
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
}

type treeBlock struct {
	node *Node
	// delta is a move not yet applied to node.
	delta int
	// defines marks a block with link reference definitions.
	defines bool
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
	for _, b := range f.Blocks {
		t.blocks = append(t.blocks, treeBlock{node: b, defines: defines(b)})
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
	for i, b := range f.Blocks {
		fresh[i] = treeBlock{node: b, defines: defines(b)}
	}
	t.blocks = slices.Replace(t.blocks, first, last, fresh...)
	end = first + len(fresh)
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
	return first, end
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
