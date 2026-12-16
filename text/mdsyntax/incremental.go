package mdsyntax

import "slices"

// Refs are a document's link reference definitions, by normalized label.
// The first definition of a label wins.
type Refs map[string]*Node

// Lookup returns the definition of label, matched as CommonMark matches
// labels: case-insensitively and with runs of white space as one space.
func (r Refs) Lookup(label string) (*Node, bool) {
	n, ok := r[normalizeLabel(label)]
	return n, ok
}

// Fragment is the top-level blocks of a part of a document, parsed without
// their inline content.
type Fragment struct {
	// Blocks are the top-level blocks in document order.
	Blocks []*Node
	// Clean are the line starts in [Start, End) where no block was open:
	// the parser state there does not depend on the text before it, so
	// parsing can start again at each of them. Start is the first.
	Clean []int
	// Start and End are the parsed range. End is len(src), or the clean
	// line start where stop asked parsing to end.
	Start, End int
	// Refs are the definitions in the fragment.
	Refs Refs
}

// ParseBlocks parses the blocks of src from start, which is 0 or a clean
// line start of an earlier parse. stop, when not nil, is called at each
// later clean line start; it returns true to end the fragment there.
// Inline content is left for Inlines, so a large document parses fast and
// only the blocks on screen pay for their inlines.
func ParseBlocks(src string, start int, options Options, stop func(offset int) bool) *Fragment {
	start = min(max(0, start), len(src))
	switch {
	case options.Source:
		return parseSourceBlocks(src, start, stop)
	case options.Typst:
		return parseTypstBlocks(src, start, stop)
	}
	p := newParser(src, options, nil)
	f := &Fragment{Start: start, Clean: []int{start}, Refs: p.refs}
	f.End = p.run(start, func(offset int) bool {
		if stop != nil && stop(offset) {
			return true
		}
		f.Clean = append(f.Clean, offset)
		return false
	})
	f.Blocks = slices.Clone(p.doc.Children)
	p.doc.Walk(func(n *Node) bool {
		n.state = nil
		return true
	})
	for _, b := range f.Blocks {
		b.Parent = nil
	}
	return f
}

// Inlines parses the inline content of the paragraphs, headings and table
// cells under n, which ParseBlocks returned. refs resolves reference links;
// it is usually every definition of the document. A block parsed before
// keeps its inline content.
func Inlines(src string, n *Node, options Options, refs Refs) {
	if n.parsed {
		return
	}
	if refs == nil {
		refs = Refs{}
	}
	p := &parser{src: src, options: options, refs: refs}
	n.Walk(func(n *Node) bool {
		if n.parsed {
			return false
		}
		n.parsed = true
		switch n.Kind {
		case Paragraph, Heading, TableCell:
			if options.Typst {
				p.typstInlines(n)
				return false
			}
			p.parseInlines(n)
			return false
		}
		return true
	})
}

// Shift moves every span under n by delta bytes, after an edit before it.
func (n *Node) Shift(delta int) {
	if delta == 0 {
		return
	}
	move := func(s *Span) {
		if s.Start != 0 || s.End != 0 {
			s.Start += delta
			s.End += delta
		}
	}
	n.Walk(func(n *Node) bool {
		n.Start += delta
		n.End += delta
		move(&n.Content)
		move(&n.Marker)
		move(&n.Closer)
		move(&n.Info)
		move(&n.TaskBox)
		for i := range n.Lines {
			n.Lines[i].Start += delta
			n.Lines[i].End += delta
		}
		if n.Link != nil {
			move(&n.Link.Dest)
			move(&n.Link.Title)
			move(&n.Link.Label)
		}
		return true
	})
}
