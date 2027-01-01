package gitdiff

import (
	"iter"
	"math"
	"sort"
)

// A presentation index holds one span per hunk or folded gap, not another row
// object for every source line. Install, split and fold are hunk-sized work on
// Update; paint resolves only the visible rows from immutable prepared files.
type rowSpan struct {
	start, count int
	// oldFrom and newFrom are the lines of each side above the span.
	oldFrom, newFrom int
	base             row
	lines            []line
	pairs            []pair
	gap              bool
	// tall repeats one row over count screen rows: a touch target.
	tall bool
	// ends wraps long lines: ends[i] is the number of screen rows of the
	// span's lines 0 to i. It is nil when every line takes one row. columns
	// holds the first source column of every screen row.
	ends, columns []int32
}

type rowIndex struct {
	spans []rowSpan
	count int
}

func (r *rowIndex) reset()   { clear(r.spans); r.spans = r.spans[:0]; r.count = 0 }
func (r *rowIndex) Len() int { return r.count }
func (r *rowIndex) add(span rowSpan) {
	if span.count == 0 {
		return
	}
	span.start = r.count
	r.count += span.count
	r.spans = append(r.spans, span)
}
func (r *rowIndex) single(value row) { r.add(rowSpan{count: 1, base: value}) }
func (r *rowIndex) At(index int) row {
	i := sort.Search(len(r.spans), func(i int) bool { return r.spans[i].start+r.spans[i].count > index })
	s := &r.spans[i]
	out, offset := s.base, index-s.start
	if s.tall {
		out.sub = offset
		return out
	}
	if s.ends != nil {
		line := sort.Search(len(s.ends), func(i int) bool { return int(s.ends[i]) > offset })
		out.from, out.to = int(s.columns[offset]), math.MaxInt32
		if offset+1 < int(s.ends[line]) {
			out.to = int(s.columns[offset+1])
		}
		if line > 0 {
			offset -= int(s.ends[line-1])
		}
		out.sub, offset = offset, line
	}
	switch {
	case s.lines != nil:
		l := s.lines[offset]
		out.old, out.new, out.lk = l.old, l.new, l.kind
		if l.kind == lineAdded {
			out.old = 0
		} else if l.kind == lineDeleted {
			out.new = 0
		}
	case s.pairs != nil:
		p := s.pairs[offset]
		out.old, out.new, out.lk, out.lone = p.old, p.new, lineContext, p.lone
		if p.changed {
			out.lk = lineAdded
		}
	case s.gap:
		out.old += offset
		out.new += offset
	}
	return out
}

// above is the number of lines that each side has before a row of a whole file.
func (r *rowIndex) above(index int) (before, after int) {
	i := sort.Search(len(r.spans), func(i int) bool { return r.spans[i].start+r.spans[i].count > index })
	if i == len(r.spans) {
		if i == 0 {
			return 0, 0
		}
		last := r.At(r.count - 1)
		before, after = r.above(r.count - 1)
		return before + min(last.old, 1), after + min(last.new, 1)
	}
	s, offset := &r.spans[i], index-r.spans[i].start
	if s.pairs != nil {
		return s.pairs[offset].oldAt, s.pairs[offset].newAt
	}
	return s.oldFrom + offset, s.newFrom + offset
}

// of is the row that has a line of one side of a whole file. Lines count from 0.
func (r *rowIndex) of(side, line int) int {
	from := func(before, after int) int {
		if side == sideOld {
			return before
		}
		return after
	}
	// A row without a line on this side stands before the row that has it.
	i := sort.Search(len(r.spans), func(i int) bool { return from(r.spans[i].oldFrom, r.spans[i].newFrom) > line }) - 1
	if i < 0 {
		return 0
	}
	s := &r.spans[i]
	if s.pairs == nil {
		return s.start + line - from(s.oldFrom, s.newFrom)
	}
	return s.start + sort.Search(len(s.pairs), func(i int) bool { return from(s.pairs[i].oldAt, s.pairs[i].newAt) > line }) - 1
}

// locate finds a reading position after the view changes shape. The same
// edit can have one paired row in Split and two separate rows in Unified.
// Prefer the new line, or follow the old one for a deletion.
func (r *rowIndex) locate(top row, fallback int) int {
	for i := range r.spans {
		s := &r.spans[i]
		if s.start < fallback {
			continue
		}
		if s.base.file != top.file {
			break
		}
		if s.base.kind != top.kind || s.base.block != top.block || s.base.inGap != top.inGap {
			continue
		}
		if top.kind != rowLine {
			return s.start
		}
		target := top.new
		if target == 0 {
			target = top.old
		}
		var offset int
		switch {
		case s.gap:
			offset = top.old - s.base.old
		case s.pairs != nil:
			offset = sort.Search(len(s.pairs), func(j int) bool {
				p := s.pairs[j]
				if top.new != 0 {
					return p.newAt+min(1, p.new) >= target
				}
				return p.oldAt+min(1, p.old) >= target
			})
		default:
			offset = sort.Search(len(s.lines), func(j int) bool {
				l := s.lines[j]
				if top.new != 0 {
					return l.new >= target
				}
				return l.old >= target
			})
		}
		if s.ends != nil && offset > 0 && offset <= len(s.ends) {
			offset = int(s.ends[offset-1])
		}
		if offset >= 0 && offset < s.count {
			return s.start + offset
		}
		break
	}
	return fallback
}

func (r *rowIndex) All() iter.Seq2[int, row] {
	return func(yield func(int, row) bool) {
		for i := 0; i < r.count; i++ {
			if !yield(i, r.At(i)) {
				return
			}
		}
	}
}
