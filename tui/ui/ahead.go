package ui

import (
	"cmp"
	"slices"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
)

// ahead.go paints content that is above or below the view. A touch viewer
// keeps those rows and slides them under the finger itself, so the content
// moves with the finger, not a frame after it.

// AheadPainter is a component that can paint content rows out of view. All
// rows are screen rows from the start of the content: an item that takes three
// of them counts three. Nothing here changes the component.
type AheadPainter interface {
	Component
	// AheadScroll is the scroll model of the rows, and the part of the
	// component that shows them, relative to its bounds.
	AheadScroll() (*ScrollModel, Rect)
	// AheadReady reports a row that has its final content.
	AheadReady(row int) bool
	// PaintAhead paints the content rows [first, first+rows) at the top left of
	// buf, width columns wide. Both numbers are multiples of the model's step.
	PaintAhead(buf *surface.CellBuffer, first, rows, width int, ctx PaintContext)
}

// AheadScroller is an AheadPainter that goes to a row by itself. Others get
// the wheel steps of the finger.
type AheadScroller interface {
	ScrollAhead(row int) tea.Cmd
}

// AheadMarker names the content of rows, so that a viewer can keep its rows
// when content comes in above them.
type AheadMarker interface {
	// AheadMarks appends the names of the items from a row on, and where they
	// start: first the one that the row is in, then some below it.
	AheadMarks(to []AheadMark, row int) []AheadMark
	// AheadFind is where the named content starts now.
	AheadFind(id string) (start int, ok bool)
}

// AheadMark is an item and the content row where it starts.
type AheadMark struct {
	ID    string
	Start int
}

// Ahead is a mounted AheadPainter with rows out of view.
type Ahead struct {
	Painter AheadPainter
	Scroll  *ScrollModel
	Area    Rect // on the screen of the host
}

// AheadArea is the largest part of the host whose content scrolls and can be
// painted ahead. A viewer slides one surface at a time.
func (h *Host) AheadArea() (Ahead, bool) {
	var found Ahead
	if h == nil {
		return found, false
	}
	for _, painter := range h.aheadPainters {
		scroll, part := painter.AheadScroll()
		if scroll == nil || scroll.MaxOffset() == 0 || part.Empty() {
			continue
		}
		at := h.screen[painter.ID()]
		area := intersectRect(Rect{X: at.X + part.X, Y: at.Y + part.Y, W: part.W, H: part.H}, at)
		if area.W*area.H > found.Area.W*found.Area.H {
			found = Ahead{Painter: painter, Scroll: scroll, Area: area}
		}
	}
	return found, found.Painter != nil
}

// PaintAhead paints rows of a surface that AheadArea returned as Paint would.
func (h *Host) PaintAhead(a Ahead, buf *surface.CellBuffer, first, rows int) {
	a.Painter.PaintAhead(buf, first, rows, a.Area.W, PaintContext{
		CaretHidden: true, Images: h.images, Theme: h.theme, Frame: h.frame,
		Focused: !h.inactive && h.focused == a.Painter.ID(),
	})
}

// FixedOver are the parts of an area of a component under other controls, which
// do not move with its content.
func (h *Host) FixedOver(area Rect, own ComponentID) []Rect {
	var fixed []Rect
	related := func(id, of ComponentID) bool {
		for ; id != RootID; id = h.parent[id] {
			if id == of {
				return true
			}
		}
		return id == of
	}
	for id, at := range h.screen {
		if over := intersectRect(at, area); !over.Empty() && !related(id, own) && !related(own, id) {
			fixed = append(fixed, over)
		}
	}
	slices.SortFunc(fixed, func(a, b Rect) int { return cmp.Or(a.Y-b.Y, a.X-b.X, a.H-b.H, a.W-b.W) })
	return slices.Compact(fixed)
}

// ScrolledTo is a copy of the model that shows rows screen rows from first on,
// for PaintAhead. Both are multiples of its step.
func (s *ScrollModel) ScrolledTo(first, rows int) *ScrollModel {
	at := *s
	at.offset, at.viewport = first/s.Step(), rows/s.Step()
	return &at
}

// The lists below paint from their scroll model and bounds only, so a copy
// with another model paints other rows.

// AheadScroll implements AheadPainter.
func (l *List) AheadScroll() (*ScrollModel, Rect) {
	r := l.Bounds()
	return l.scroll, Rect{W: r.W, H: l.scrollableHeight(r.H) / l.stride() * l.stride()}
}

// AheadReady implements AheadPainter.
func (l *List) AheadReady(row int) bool { return row >= 0 && row < l.scroll.Content()*l.stride() }

// PaintAhead implements AheadPainter.
func (l *List) PaintAhead(buf *surface.CellBuffer, first, rows, width int, ctx PaintContext) {
	at := *l
	at.scroll, at.pinnedBottomRows = l.scroll.ScrolledTo(first, rows), 0
	at.items = l.items[:l.scroll.Content()]
	at.SetBounds(Rect{W: width, H: rows})
	at.Paint(buf, 0, 0, ctx)
}

// AheadScroll implements AheadPainter.
func (t *Tree) AheadScroll() (*ScrollModel, Rect) {
	r, top := t.Bounds(), 0
	if t.breadcrumb != "" {
		top = 1
	}
	return t.scroll, Rect{Y: top, W: r.W, H: (r.H - top) / t.Pitch() * t.Pitch()}
}

// AheadReady implements AheadPainter.
func (t *Tree) AheadReady(row int) bool { return row >= 0 && row < t.count()*t.Pitch() }

// PaintAhead implements AheadPainter.
func (t *Tree) PaintAhead(buf *surface.CellBuffer, first, rows, width int, ctx PaintContext) {
	at := *t
	at.scroll, at.breadcrumb = t.scroll.ScrolledTo(first, rows), ""
	at.SetBounds(Rect{W: width, H: rows})
	at.Paint(buf, 0, 0, ctx)
}

// AheadScroll implements AheadPainter.
func (t *Table) AheadScroll() (*ScrollModel, Rect) {
	r, top := t.Bounds(), 0
	if t.showHeader && !t.phone {
		top = 1
	}
	step := t.scroll.Step()
	return t.scroll, Rect{Y: top, W: r.W, H: min(r.H-top, t.scroll.Viewport()*step) / step * step}
}

// AheadReady implements AheadPainter.
func (t *Table) AheadReady(row int) bool { return row >= 0 && row < len(t.rows)*t.scroll.Step() }

// PaintAhead implements AheadPainter.
func (t *Table) PaintAhead(buf *surface.CellBuffer, first, rows, width int, ctx PaintContext) {
	at := *t
	at.scroll, at.showHeader = t.scroll.ScrolledTo(first, rows), false
	at.SetBounds(Rect{W: width, H: rows})
	at.Paint(buf, 0, 0, ctx)
}

// AheadScroll implements AheadPainter.
func (v *VirtualList) AheadScroll() (*ScrollModel, Rect) {
	r := v.Bounds()
	return v.scroll, Rect{W: r.W, H: r.H}
}

// AheadReady implements AheadPainter.
func (v *VirtualList) AheadReady(row int) bool {
	if row < 0 || row >= v.scroll.Content() {
		return false
	}
	index := v.itemAtRow(row)
	return index < 0 || v.ready == nil || v.ready(v.items[index])
}

// SetAheadReady tells which items have their content. Without it all have.
func (v *VirtualList) SetAheadReady(ready func(VirtItem) bool) { v.ready = ready }

// PaintAhead implements AheadPainter.
func (v *VirtualList) PaintAhead(buf *surface.CellBuffer, first, rows, width int, ctx PaintContext) {
	at := *v
	at.scroll, at.bottomGravity = v.scroll.ScrolledTo(first, rows), false
	at.SetBounds(Rect{W: width, H: rows})
	at.paintRows(buf, 0, 0, ctx, -1)
}

// aheadMarks is how many items AheadMarks names.
const aheadMarks = 16

// AheadMarks implements AheadMarker.
func (v *VirtualList) AheadMarks(to []AheadMark, row int) []AheadMark {
	index := v.itemAtRow(row)
	if index < 0 {
		return to
	}
	for i := index; i < min(index+aheadMarks, len(v.items)); i++ {
		to = append(to, AheadMark{v.items[i].ID, v.prefix[i]})
	}
	return to
}

// AheadFind implements AheadMarker.
func (v *VirtualList) AheadFind(id string) (int, bool) {
	for i := range v.items {
		if v.items[i].ID == id {
			return v.prefix[i], true
		}
	}
	return 0, false
}
