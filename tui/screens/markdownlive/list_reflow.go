package markdownlive

import (
	"slices"
	"sort"

	"crude/text/mdsyntax"
)

// A list is one parser block even when it has thousands of siblings. Keep
// the immutable inputs of its paragraphs so revealing a line only rewraps
// the paragraph we left and the one we entered.
type listParagraph struct {
	node        *mdsyntax.Node
	first, cont []vcell
	style       style
}

func (l *blockLayout) reflowList(c *layoutCtx, key layoutKey) bool {
	if len(l.paragraphs) == 0 || l.key.caretLo != l.key.caretHi || key.caretLo != key.caretHi {
		return false
	}
	old := l.key
	old.revealLo, old.revealHi, old.caretLo, old.caretHi = key.revealLo, key.revealHi, key.caretLo, key.caretHi
	if old != key {
		return false
	}
	last := -1
	for _, at := range []int{l.key.caretLo, key.caretLo} {
		if at < 0 {
			continue
		}
		i := sort.Search(len(l.paragraphs), func(i int) bool { return c.rel(l.paragraphs[i].node.End) >= at })
		if i == last || i == len(l.paragraphs) {
			continue
		}
		p := l.paragraphs[i]
		if c.rel(lineStart(c.src, p.node.Start)) > at {
			continue
		}
		last = i
		start, end := int32(c.rel(p.node.Start)), int32(c.rel(p.node.End))
		a := sort.Search(len(l.rows), func(i int) bool { return l.rows[i].start >= start })
		b := sort.Search(len(l.rows), func(i int) bool { return l.rows[i].start > end })
		var rows []row
		c.paragraph(p.node, p.first, p.cont, p.style, &rows)
		if a == b || !orderedStops(rows) {
			return false
		}
		l.rows = slices.Replace(l.rows, a, b, rows...)
	}
	l.key = key
	return true
}
