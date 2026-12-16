package markdownlive

import (
	"slices"
	"strings"

	"crude/text/mdsyntax"
	"crude/tui/bidi"
	"crude/tui/cell"
)

// tableCell is one cell of a table before its column width is known.
type tableCell struct {
	node  *mdsyntax.Node
	items []item
	// nat is the cell's width on one line; word is its widest word.
	nat, word int
	dir       bidi.Direction
}

// table lays out a table as a grid with box-drawing borders. Columns that
// do not fit shrink and their text wraps. The caret moves through the
// cells; the padding after a cell's text is the stop at the cell's end.
func (c *layoutCtx) table(n *mdsyntax.Node, first, cont []vcell, out *[]row) {
	pal := c.pal
	cols := len(n.Aligns)
	room := c.width - cellsWidth(cont) - (cols + 1) - 2*cols
	if cols == 0 || len(n.Children) == 0 || room < 2*cols || c.revealed(n.Marker.Start, n.Marker.End) {
		// A table too wide for even a narrow grid shows its source, and so
		// does one whose alignment row the caret is on.
		c.tableSource(n, first, cont, out)
		return
	}
	// Inside the grid only the cell with the caret shows its markup, so
	// the columns of other rows stay put.
	lo, hi := c.revealLo, c.revealHi
	c.revealLo, c.revealHi = c.caretLo, c.caretHi
	defer func() { c.revealLo, c.revealHi = lo, hi }()
	grid := make([][]tableCell, len(n.Children))
	nat := make([]int, cols)
	word := make([]int, cols)
	for i, tr := range n.Children {
		st := style{fg: pal.fg}
		if i == 0 {
			st.attr = cell.AttrBold
		}
		grid[i] = make([]tableCell, cols)
		for j := 0; j < cols && j < len(tr.Children); j++ {
			tc := tr.Children[j]
			in := inliner{c: c, lines: tc.Lines}
			in.nodes(tc.Children, st, tc.Content.Start)
			if c.revealed(tc.Start, tc.End) && len(tc.Children) > 0 {
				in.source(tc.Children[len(tc.Children)-1].End, tc.Content.End, style{fg: pal.muted})
			}
			g := tableCell{node: tc, items: in.items, dir: c.direction(tc.Lines, tc.Start, tc.End)}
			run := 0
			for _, it := range in.items {
				w := int(it.c.width)
				g.nat += w
				if it.c.text == " " && it.c.pic == nil {
					run = 0
					continue
				}
				run += w
				g.word = max(g.word, run)
			}
			grid[i][j] = g
			nat[j] = max(nat[j], g.nat)
			word[j] = max(word[j], g.word)
		}
	}
	widths := columnWidths(nat, word, room)
	// A right-to-left table puts its first column on the right.
	order := make([]int, cols)
	for j := range order {
		order[j] = j
	}
	rtl := c.tableDirection(n) == bidi.RightToLeft
	if rtl {
		slices.Reverse(order)
	}
	border := style{fg: pal.border}
	rule := func(left, mid, right string) []vcell {
		var b strings.Builder
		b.WriteString(left)
		for k, j := range order {
			if k > 0 {
				b.WriteString(mid)
			}
			b.WriteString(strings.Repeat(pal.glyphs.tableH, widths[j]+2))
		}
		b.WriteString(right)
		return decor(nil, b.String(), border)
	}
	addRule := func(prefix []vcell, cells []vcell) {
		r := row{cells: append(append([]vcell(nil), prefix...), cells...), end: -1}
		finishRow(&r)
		r.stops = false
		*out = append(*out, r)
	}
	g := pal.glyphs.corners
	addRule(first, rule(g[0], g[1], g[2]))
	for i, tr := range n.Children {
		c.tableRow(tr, grid[i], widths, order, rtl, n.Aligns, cont, out)
		if i == 0 {
			addRule(cont, rule(g[3], g[4], g[5]))
		}
	}
	addRule(cont, rule(g[6], g[7], g[8]))
}

// tableDirection is the direction of a table's columns: the first header
// cell with directional text decides; a header without one takes the
// direction of the whole table.
func (c *layoutCtx) tableDirection(n *mdsyntax.Node) bidi.Direction {
	if len(n.Children) > 0 {
		for _, tc := range n.Children[0].Children {
			if dir, words := bidi.ProseDirection(c.src[tc.Content.Start:tc.Content.End], bidi.Auto); words > 0 {
				return dir
			}
		}
	}
	return c.direction(n.Lines, n.Start, n.End)
}

// tableSource shows a table's source lines, the alignment row included.
func (c *layoutCtx) tableSource(n *mdsyntax.Node, first, cont []vcell, out *[]row) {
	c.rawSpan(n.Start, n.End, first, cont, style{fg: c.pal.fg}, false, out)
}

// columnWidths fits columns into room: each keeps its natural width when
// all fit; otherwise wide columns shrink toward their widest word, and
// then further, until the table fits.
func columnWidths(nat, word []int, room int) []int {
	cols := len(nat)
	widths := make([]int, cols)
	total := 0
	for j := range nat {
		widths[j] = max(1, nat[j])
		total += widths[j]
	}
	if total <= room {
		return widths
	}
	// The least a column takes: its widest word, but never more than a
	// fair share of the room.
	fair := max(3, room/cols)
	least := make([]int, cols)
	sum := 0
	for j := range nat {
		least[j] = max(1, min(widths[j], max(min(word[j], fair*2), min(widths[j], 3))))
		sum += least[j]
	}
	if sum > room {
		// Even the words do not fit: share the room evenly.
		for j := range widths {
			widths[j] = max(1, min(widths[j], room/cols))
		}
		return widths
	}
	// Give the rest of the room to columns in proportion to what they
	// still want.
	spare := room - sum
	want := 0
	for j := range nat {
		want += widths[j] - least[j]
	}
	given := 0
	for j := range widths {
		extra := 0
		if want > 0 {
			extra = (widths[j] - least[j]) * spare / want
		}
		widths[j] = least[j] + extra
		given += widths[j]
	}
	// Rounding leaves a few columns; give them to the widest wants.
	for j := 0; given < room && j < cols; j++ {
		if widths[j] < max(1, nat[j]) {
			widths[j]++
			given++
		}
	}
	return widths
}

// tableRow lays out one table row: each cell wraps in its column, and the
// row is as tall as its tallest cell.
func (c *layoutCtx) tableRow(tr *mdsyntax.Node, cells []tableCell, widths, order []int, rtl bool, aligns []mdsyntax.Align, prefix []vcell, out *[]row) {
	pal := c.pal
	wrapped := make([][]row, len(widths))
	height := 1
	for j, w := range widths {
		tc := cells[j]
		end := int32(c.rel(tr.End))
		if tc.node != nil {
			end = int32(c.rel(tc.node.Content.End))
		}
		wrapped[j] = wrap(tc.items, wrapSpec{width: w, end: end, dir: tc.dir, tight: true})
		height = max(height, len(wrapped[j]))
	}
	bar := style{fg: pal.border}
	for k := range height {
		r := row{cells: append([]vcell(nil), prefix...), end: int32(c.rel(tr.End)), rtl: rtl}
		for _, j := range order {
			w := widths[j]
			r.cells = decor(r.cells, pal.glyphs.tableV, bar)
			var cr *row
			if k < len(wrapped[j]) {
				cr = &wrapped[j][k]
			}
			tw := 0
			if cr != nil {
				tw = cellsWidth(cr.cells)
			}
			left := 0
			switch aligns[j] {
			case mdsyntax.AlignRight:
				left = max(0, w-tw)
			case mdsyntax.AlignCenter:
				left = max(0, (w-tw)/2)
			}
			if cr != nil && cr.rtl && aligns[j] == mdsyntax.AlignNone {
				left = max(0, w-tw)
			}
			// The stop at the end of the cell's text is after the text: on
			// its left in right-to-left text.
			endStop := cr != nil && cr.lineEnd
			rest := w - tw - left + 1
			if endStop && cr.rtl {
				r.cells = pad(r.cells, left, cell.NoColor)
				r.cells = append(r.cells, vcell{text: " ", width: 1, src: cr.end, end: cr.end})
			} else {
				r.cells = pad(r.cells, 1+left, cell.NoColor)
			}
			if cr != nil {
				at := cellsWidth(r.cells)
				r.cells = append(r.cells, cr.cells...)
				for _, s := range cr.segs {
					r.segs = append(r.segs, bidiSeg{col: at + s.col, line: s.line})
				}
			}
			if endStop && !cr.rtl {
				r.cells = append(r.cells, vcell{text: " ", width: 1, src: cr.end, end: cr.end})
				rest--
			}
			r.cells = pad(r.cells, rest, cell.NoColor)
		}
		r.cells = decor(r.cells, pal.glyphs.tableV, bar)
		finishRow(&r)
		*out = append(*out, r)
	}
}
