package markdownlive

import (
	"slices"
	"strings"

	"crude/tui/bidi"
	"crude/tui/cell"
)

// wrapSpec is how a paragraph's items become rows.
type wrapSpec struct {
	width int
	// first goes before the first row and cont before every later row: the
	// bullets, bars and indents of the containers around the paragraph.
	first, cont []vcell
	// end is the offset of the paragraph's last line end, relative.
	end int32
	// dir is the paragraph direction.
	dir bidi.Direction
	// tight leaves the alignment to the caller: a row of right-to-left text
	// takes only the width of its text, as a table cell needs.
	tight bool
	// pixels asks Crude to arrange text even on terminals that arrange cells.
	pixels    bool
	deferBidi bool
	// arena, when set, gives the rows their cells. A reader copies the
	// cells into runs, so all rows of a block can share one array.
	arena *[]vcell
}

// rowCells is empty storage for n cells. A row that grows past n gets its
// own array from append, so it never writes over the next row.
func (s wrapSpec) rowCells(n int) []vcell {
	if s.arena == nil {
		return make([]vcell, 0, n)
	}
	a := *s.arena
	if cap(a)-len(a) < n {
		a = make([]vcell, 0, max(n, 2*cap(a), 256))
	}
	*s.arena = a[:len(a)+n]
	return a[len(a) : len(a) : len(a)+n]
}

// wrap breaks items into rows of at most spec.width columns, at spaces
// where it can. Every source line ends a row where items carry a break.
func wrap(items []item, spec wrapSpec) []row {
	var rows []row
	firstRow := true
	prefix := func() []vcell {
		if firstRow {
			firstRow = false
			return spec.first
		}
		return spec.cont
	}
	emit := func(cells []item, lineEnd bool, end int32) {
		p := prefix()
		rows = buildRows(rows, p, cells, lineEnd, end, spec)
	}
	start := 0
	for i := 0; i <= len(items); i++ {
		if i < len(items) && !items[i].brk {
			continue
		}
		end := spec.end
		if i < len(items) {
			end = items[i].c.src
		}
		line := items[start:i]
		// The text owner stores a visual column. A zero-width unit and its
		// following character therefore share one legal stop, at the beginning
		// of the run. Resolve across inline boundaries before breaking the line.
		for j := range line {
			if line[j].c.width == 0 {
				line, end = foldZeroWidth(line, j, end)
				break
			}
		}
		// Wrap this source line.
		room := spec.width - cellsWidth(spec.cont)
		firstRoom := spec.width - cellsWidth(spec.first)
		if firstRow {
			room = firstRoom
		}
		room = max(1, room)
		if len(line) == 0 {
			emit(nil, true, end)
		}
		for len(line) > 0 {
			n := fit(line, room)
			emit(line[:n], n == len(line), end)
			line = line[n:]
			room = max(1, spec.width-cellsWidth(spec.cont))
		}
		start = i + 1
	}
	// Rows that wrap end where the next row starts.
	for i := range rows {
		if !rows[i].lineEnd && i+1 < len(rows) {
			rows[i].end = rows[i+1].start
		}
	}
	return rows
}

func foldZeroWidth(line []item, first int, end int32) ([]item, int32) {
	out := line[:first]
	pending := int32(-1)
	for _, it := range line[first:] {
		if it.c.width == 0 {
			if pending < 0 {
				pending = it.c.src
			}
			// Keep the unit for bidi analysis, not for paint or hit testing.
			it.c.src, it.c.end = -1, -1
			out = append(out, it)
			continue
		}
		if pending >= 0 && it.c.stop() {
			it.c.src = pending
			pending = -1
		}
		out = append(out, it)
	}
	if pending >= 0 {
		end = pending
	}
	return out, end
}

// fit returns how many items fill one row of room columns: up to the last
// space that fits, or as many as fit when a word is longer than the row.
// Spaces are source cells too; keep them inside the row.
func fit(line []item, room int) int {
	w, lastSpace := 0, -1
	content := false
	for i := range line {
		cw := int(line[i].c.width)
		space := line[i].c.text == " " && line[i].c.pic == nil
		if space && content && w+cw <= room {
			w += cw
			lastSpace = i
			continue
		}
		// Leading indentation belongs with the word, not on a blank row.
		content = content || !space
		if w+cw > room && i > 0 {
			if lastSpace >= 0 {
				return lastSpace + 1
			}
			return i
		}
		w += cw
	}
	return len(line)
}

// buildRows makes the screen rows of one wrapped line: one row, or several
// when an inline picture is taller than a row. Text then sits on the row
// of the pictures' baseline.
func buildRows(out []row, prefix []vcell, line []item, lineEnd bool, end int32, spec wrapSpec) []row {
	asc, desc := 0, 0
	for i := range line {
		if line[i].c.pic != nil {
			asc = max(asc, line[i].base)
			desc = max(desc, line[i].rows-1-line[i].base)
		}
	}
	height := asc + desc + 1
	out = slices.Grow(out, height)
	for k := range height {
		out = append(out, row{})
		r := &out[len(out)-1]
		r.cells = append(spec.rowCells(len(prefix)+len(line)), prefix...)
		if k != asc {
			// Rows above and below the baseline repeat only the prefix's
			// bars, not its bullets.
			r.cells = blankBullets(r.cells, spec.cont)
		}
		for i := range line {
			it := line[i]
			c := it.c
			if c.pic != nil {
				pr := k - (asc - it.base)
				if pr < 0 || pr >= it.rows {
					r.cells = pad(r.cells, int(c.width), c.bg)
					continue
				}
				c.picRow = int16(pr)
				// Keep the range for selection, but not a second keyboard
				// stop when a table combines these rows into its own.
				c.offBaseline = k != asc
				r.cells = append(r.cells, c)
				continue
			}
			if k != asc {
				r.cells = pad(r.cells, int(c.width), c.bg)
				continue
			}
			r.cells = append(r.cells, c)
		}
		if k == asc {
			r.lineEnd, r.end = lineEnd, end
			if !lineEnd {
				r.end = -1
			}
		} else {
			r.end = -1
		}
		finishRow(r)
		if k != asc {
			r.stops = false
		}
		if !spec.deferBidi {
			arrange(r, spec)
		}
	}
	return out
}

// blankBullets keeps the prefix's columns but shows the continuation prefix
// in them, so a bullet is drawn once.
func blankBullets(cells, cont []vcell) []vcell {
	if len(cont) == 0 {
		return cells
	}
	n := cellsWidth(cells)
	out := append(cells[:0:0], cont...)
	if w := cellsWidth(out); w < n {
		out = pad(out, n-w, cellsBg(cont))
	}
	return out
}

func cellsBg(cells []vcell) cell.Color {
	if len(cells) > 0 {
		return cells[len(cells)-1].bg
	}
	return cell.NoColor
}

// arrange sets the visual order of a row with right-to-left text.
func arrange(r *row, spec wrapSpec) {
	rtl := spec.dir == bidi.RightToLeft
	r.rtl = rtl
	if !rtl {
		need := false
		for i := range r.cells {
			if r.cells[i].text != "" && bidi.NeedsLayout(r.cells[i].text) {
				need = true
				break
			}
		}
		if !need {
			return
		}
	}
	units := make([]bidi.Unit, len(r.cells))
	for i := range r.cells {
		c := &r.cells[i]
		units[i] = bidi.Unit{Text: c.text, Width: int(c.width), Object: c.pic != nil || c.loading}
		if c.inlineCode {
			if i == 0 || !r.cells[i-1].inlineCode {
				units[i].Before = bidi.LRI
			}
			if i+1 == len(r.cells) || !r.cells[i+1].inlineCode {
				units[i].After = bidi.PDI
			}
		}
		if c.pic != nil || c.text == "" {
			units[i].Text = strings.Repeat(" ", int(c.width))
		}
	}
	dir := bidi.LeftToRight
	if rtl {
		dir = bidi.RightToLeft
	}
	var layout *bidi.Layout
	if spec.pixels {
		layout = bidi.AnalyzePixels(units, dir)
	} else {
		layout = bidi.Analyze(units, dir, false)
	}
	if layout == nil {
		return
	}
	w := cellsWidth(r.cells)
	span := max(w, spec.width)
	if spec.tight {
		span = w
	}
	if line := layout.Line(0, w, span); !line.Identity() {
		r.segs = append(r.segs[:0], bidiSeg{line: line})
	}
}
