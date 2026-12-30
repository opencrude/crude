package markdownlive

import (
	"strings"
	"unicode/utf8"

	"crude/tui/ui"
)

var _ ui.TextPicker = (*View)(nil)

// SourceOffsetAt maps a context click through the same painted row and
// grapheme stops as a caret press, without activating a link or a task.
func (v *View) SourceOffsetAt(x, y int) (int, bool) {
	if !v.ready() || y < 0 || y >= v.height || x < v.pad || x >= v.pad+v.width {
		return 0, false
	}
	v.prepare()
	p, ok := v.rowAt(y)
	if !ok {
		return 0, false
	}
	return v.offsetAt(p, x-v.pad), true
}

// PickText implements ui.TextPicker. A picture, a drawing and a task box are
// no words.
func (v *View) PickText(x, y int) bool {
	if !v.ready() || y < 0 || y >= v.height {
		return false
	}
	v.prepare()
	p, ok := v.rowAt(y)
	if !ok {
		return false
	}
	if c := v.cellAt(p, x-v.pad); c == nil || c.image || c.pic != nil || c.task {
		return false
	}
	lo, hi := v.pickUnit(x, y, true)
	if strings.TrimSpace(v.src[lo:hi]) == "" {
		return false
	}
	v.CancelLanding()
	v.ed.SelectOffsets(lo, hi)
	v.prepare()
	return true
}

// MovePicked implements ui.TextPicker.
func (v *View) MovePicked(x, y int, last, words bool) bool {
	if !v.ready() {
		return false
	}
	v.prepare()
	start, end := v.pickedRange()
	lo, hi := v.pickUnit(x, y, words)
	start, end, crossed := ui.MovePick(start, end, lo, hi, last, func(a, b int) bool { return a < b })
	v.ed.SelectOffsets(start, end)
	v.prepare()
	return crossed
}

func (v *View) pickedRange() (start, end int) {
	a, b := v.ed.CaretOffsets()
	return min(a, b), max(a, b)
}

// pickUnit is the source of the character at the closest cell of the text, or
// of its word. It is empty past the end of a line.
func (v *View) pickUnit(x, y int, words bool) (lo, hi int) {
	x = min(max(0, x-v.pad), max(0, v.width-1))
	p, _ := v.rowAt(max(0, min(y, v.height-1)))
	lo, hi = v.cellSpan(p, x, v.offsetAt(p, x))
	if words && hi > lo {
		return wordAt(v.src, lo)
	}
	return lo, hi
}

// PickedEnds implements ui.TextPicker.
func (v *View) PickedEnds() (ui.PickedEnds, bool) {
	if !v.ready() || v.tree == nil {
		return ui.PickedEnds{}, false
	}
	start, end := v.pickedRange()
	if start < 0 || start == end || end > len(v.src) {
		return ui.PickedEnds{}, false
	}
	_, size := utf8.DecodeLastRuneInString(v.src[:end])
	return ui.PickedEnds{First: v.pickedEnd(start, false), Last: v.pickedEnd(end-size, true)}, true
}

// pickedEnd is where the character at offset is on screen: its first column,
// or the one after it.
func (v *View) pickedEnd(offset int, after bool) ui.PickedEnd {
	target, col := v.caretPos(offset)
	p := v.top
	for y := range v.height {
		if p == target {
			r := &v.rows(p.block)[p.row]
			x := r.visualCol(col)
			if c := v.cellAt(p, x); after && c != nil {
				x = r.visualCol(col + int(c.width))
			}
			if r.heading != nil && !r.heading.lower {
				y++ // a large heading has two rows
			}
			return ui.PickedEnd{X: v.pad + x, Y: y, Shown: y < v.height}
		}
		next, ok := v.next(p)
		if !ok {
			break
		}
		p = next
	}
	return ui.PickedEnd{}
}

// PickedText implements ui.TextPicker: the source of the text.
func (v *View) PickedText() string {
	if start, end := v.pickedRange(); start >= 0 && start < end && end <= len(v.src) {
		return v.src[start:end]
	}
	return ""
}

// ClearPicked implements ui.TextPicker.
func (v *View) ClearPicked() {
	_, caret := v.ed.CaretOffsets()
	v.ed.SelectOffsets(caret, caret)
	v.prepare()
}
