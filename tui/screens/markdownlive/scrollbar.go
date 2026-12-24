package markdownlive

import (
	"math/bits"

	"crude/tui/surface"
	"crude/tui/ui"
)

// rowMeasures outlives the row cache. Do not lay out or render offscreen
// blocks to measure the track. Until every height is known, use a stable
// document-wide estimate, not the byte density of the visible screen.
type rowMeasures struct {
	sizes map[int]int
	sums  map[int]int // sparse Fenwick tree of display row counts
}

func (m *rowMeasures) observe(i, n int, l *blockLayout) {
	// Keep the last known size while replacement pixels are in flight.
	if l.pending {
		return
	}
	old, known := m.sizes[i]
	h := len(l.rows)
	if known && old == h {
		return
	}
	if m.sizes == nil {
		m.sizes = make(map[int]int)
		m.sums = make(map[int]int)
	}
	m.sizes[i] = h
	for j := i + 1; j <= n; j += j & -j {
		m.sums[j] += h - old
	}
}

func (m *rowMeasures) start(block int) int {
	rows := 0
	for i := block; i > 0; i -= i & -i {
		rows += m.sums[i]
	}
	return rows
}

// position maps a rendered row back to its block without laying it out.
func (m *rowMeasures) position(row, n int) viewPos {
	block := 0
	for step := 1 << (bits.Len(uint(n)) - 1); step > 0; step >>= 1 {
		next := block + step
		if next <= n && m.sums[next] <= row {
			block = next
			row -= m.sums[next]
		}
	}
	return viewPos{min(block, n-1), row}
}

func (v *View) rowsKnown() bool {
	return v.winStart == 0 && v.docLen() == int64(len(v.src)) && len(v.measure.sizes) == v.blocks()
}

func (v *View) paintScrollbar(buf *surface.CellBuffer, x, y int, end bool) {
	size := v.docLen()
	if size == 0 || v.height < 2 {
		return
	}
	end = end && v.winStart+int64(len(v.src)) == v.docLen()
	if !v.wantTop && end && v.top == (viewPos{}) && v.winStart == 0 {
		return
	}
	var total, offset int
	if v.rowsKnown() {
		total = v.measure.start(v.blocks())
		offset = v.measure.start(v.top.block) + v.top.row
	} else {
		// The byte scale also works for a paged file whose far end has never
		// been read. Interpolate within a tall picture or a single long list.
		total = max(v.height+1, int(min(int64(^uint(0)>>1), 1+(size-1)/int64(max(1, v.width)))))
		if int64(len(v.src)) == v.docLen() {
			total = max(total, v.blocks())
		}
		base := v.base(v.top.block)
		span := v.blockEnd(v.top.block) - base
		at := v.winStart + int64(base) + int64(span)*int64(v.top.row)/int64(max(1, len(v.rows(v.top.block))))
		if v.wantTop {
			at = v.requestedTop
			end = at == size
		}
		offset = int(float64(at) / float64(size) * float64(total))
	}
	if total <= v.height {
		return
	}
	if end {
		offset = total - v.height
	}
	if v.bar == nil {
		v.bar = ui.NewScrollModel()
	}
	v.bar.SetContent(total)
	v.bar.SetViewport(v.height)
	v.bar.ScrollTo(offset)
	for row := range v.height {
		c := ui.ScrollbarCellState(v.bar, v.height, row, v.tokens, v.pal.bg, v.pointer.scrollbar)
		if v.phone {
			c = ui.PhoneScrollbarCell(v.bar, v.height, row, v.tokens, v.pal.bg)
		}
		buf.Set(x, y+row, c)
	}
}
func (v *View) scrollMeasured(y int) bool {
	if !v.rowsKnown() {
		return false
	}
	n := v.blocks()
	total := v.measure.start(n)
	if total > 0 {
		row := int(int64(y) * int64(max(0, total-v.height)) / int64(max(1, v.height-1)))
		v.top = v.measure.position(row, n)
	}
	return true
}
