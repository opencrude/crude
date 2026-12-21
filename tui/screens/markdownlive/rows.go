package markdownlive

import (
	"slices"

	"crude/tui/bidi"
	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/ui"
)

// vcell is one painted cell of a laid-out row: a grapheme, a part of a
// picture or a decoration. src and end are the source bytes the cell shows,
// relative to the start of its block. A decoration (a bullet, a table
// border) has src < 0. A cell with src == end is a caret stop that shows no
// source byte, such as the padding after the text of a table cell.
type vcell struct {
	text     string
	width    uint8
	fg, bg   cell.Color
	attr     cell.Attrs
	src, end int32
	// link is the destination that Ctrl+click opens.
	link string
	// pic is a picture that this cell starts; the cell covers width columns
	// of its row picRow.
	pic         *ui.Picture
	picRow      int16
	offBaseline bool // part of a drawing, selectable but not a keyboard stop
	loading     bool
	image       bool // link names an image, not a formula or an enclosing link
	// task marks the box of a task list item; a click toggles it.
	task       bool
	inlineCode bool
	prefix     int8 // width of a reader gutter, negative at the right edge
}

func (c *vcell) stop() bool { return c.src >= 0 && !c.offBaseline }

// row is one screen row of a laid-out block.
type row struct {
	cells []vcell
	// start and end are the source offsets of the row's first caret stop
	// and of the stop after its last cell, relative to the block start.
	// end is a stop only on a row that ends a source line (lineEnd).
	start, end int32
	lineEnd    bool
	stops      bool // the row has caret stops
	// hit is the one-based source target for non-text rows. A diagram
	// occupies many pointer rows, but must be a single keyboard stop.
	hit int32
	// fill paints the rest of the row, as behind a code block.
	fill   cell.Color
	filled bool
	// endCol is where the caret goes at end: after the row's text.
	endCol int
	// segs give the visual order of parts of the row with right-to-left
	// text; a row without them is painted as written.
	segs []bidiSeg
	// rtl right-aligns an empty row of a right-to-left paragraph.
	rtl     bool
	heading *headingLine
}

// bidiSeg is the visual order of the columns of a row from col on.
type bidiSeg struct {
	col  int
	line *bidi.Line
}

// visualCol returns the screen column of a logical column of the row.
func (r *row) visualCol(col int) int {
	col = r.unscaledCol(col)
	if h := r.heading; h != nil && (h.pic != nil || h.size != 0) {
		return col * h.scale / 100
	}
	return col
}

func (r *row) unscaledCol(col int) int {
	for _, s := range slices.Backward(r.segs) {
		if col >= s.col && col < s.col+s.line.Span() {
			return s.col + s.line.Visual(col-s.col)
		}
	}
	return col
}

// logicalCol returns the logical column shown at a screen column.
func (r *row) logicalCol(col int) int {
	if h := r.heading; h != nil && (h.pic != nil || h.size != 0) && col >= 0 {
		col = ((col+1)*100 - 1) / h.scale
	}
	for _, s := range slices.Backward(r.segs) {
		if col >= s.col && col < s.col+s.line.Span() {
			return s.col + s.line.Logical(col-s.col)
		}
	}
	return col
}

// textCells returns cells for text in one style. Each grapheme is a stop
// at its source offset when base >= 0; tabs widen to the next tab stop.
func textCells(dst []vcell, text string, base int, st style, col int) []vcell {
	emitText(text, base, st, col, func(c vcell) { dst = append(dst, c) })
	return dst
}

// emitText sends each grapheme straight to the row or inline builder.
func emitText(text string, base int, st style, col int, emit func(vcell)) {
	off := 0
	for off < len(text) {
		cluster, w := rendering.FirstGrapheme(text[off:])
		if cluster == "" {
			break
		}
		src, end := int32(-1), int32(-1)
		if base >= 0 {
			src, end = int32(base+off), int32(base+off+len(cluster))
		}
		switch {
		case cluster == "\t":
			n := tabWidth - (col % tabWidth)
			for i := range n {
				c := vcell{text: " ", width: 1, fg: st.fg, bg: st.bg, attr: st.attr, src: -1, end: -1, link: st.link}
				if i == 0 {
					c.src, c.end = src, end
				}
				emit(c)
			}
			col += n
		case w <= 0 && base >= 0:
			emit(vcell{text: cluster, src: src, end: end})
		case w <= 0 || cluster[0] < 0x20 || cluster == "\x7f":
			// A control character shows as a visible mark.
			emit(vcell{text: "·", width: 1, fg: st.fg, bg: st.bg, attr: st.attr | cell.AttrDim, src: src, end: end, link: st.link})
			col++
		default:
			emit(vcell{text: cluster, width: uint8(w), fg: st.fg, bg: st.bg, attr: st.attr, src: src, end: end, link: st.link})
			col += w
		}
		off += len(cluster)
	}
}

// decor returns decoration cells: text that is not in the source.
func decor(dst []vcell, text string, st style) []vcell {
	return textCells(dst, text, -1, st, 0)
}

// pad returns n blank decoration cells.
func pad(dst []vcell, n int, bg cell.Color) []vcell {
	for range max(0, n) {
		dst = append(dst, vcell{text: " ", width: 1, bg: bg, src: -1, end: -1})
	}
	return dst
}

func cellsWidth(cells []vcell) int {
	w := 0
	for i := range cells {
		w += int(cells[i].width)
	}
	return w
}

const tabWidth = 4

// style is how a run of text looks.
type style struct {
	fg, bg cell.Color
	attr   cell.Attrs
	link   string
}

// finishRow sets a row's caret facts from its cells.
func finishRow(r *row) {
	r.stops = r.lineEnd
	r.start = r.end
	found := false
	col, prefix, endCol := 0, -1, -1
	for i := range r.cells {
		c := &r.cells[i]
		if c.stop() {
			if !found {
				r.start, found = c.src, true
			}
			r.stops = true
		}
		if prefix < 0 && (c.stop() || c.pic != nil) {
			prefix = col
		}
		col += int(c.width)
		if c.stop() && c.end > c.src || endCol >= 0 && c.text == " " && !c.stop() {
			endCol = col
		}
	}
	if endCol < 0 {
		if prefix < 0 {
			prefix = col
		}
		endCol = prefix
	}
	r.endCol = endCol
}
