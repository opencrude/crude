package ui

import (
	"strconv"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
)

// SelectionHeader projects the collection's existing marks, not the cursor.
// Total counts the same result set as Ctrl+A, including offscreen rows.
type SelectionHeader struct {
	Marks     *RowMarks
	Total     int
	SelectAll func()
}

func (h SelectionHeader) label(width int) string {
	if h.Total == 0 || h.Marks.Count() == 0 || width < CheckboxWidth {
		return ""
	}
	n := h.Marks.Count()
	mark := "[-]"
	if n == h.Total {
		mark = "[+]"
	}
	count := " " + strconv.Itoa(n)
	if rendering.VisibleWidth(mark+count+" selected") <= width {
		return mark + count + " selected"
	}
	if rendering.VisibleWidth(mark+count) <= width {
		return mark + count
	}
	return mark
}

// Split leaves a gap before the other controls on a shared header line.
func (h SelectionHeader) Split(row Rect, keep int) (Rect, Rect) {
	w := rendering.VisibleWidth(h.label(row.W - keep - 1))
	if w == 0 || row.Empty() {
		return Rect{}, row
	}
	head := Rect{X: row.X, Y: row.Y, W: w, H: 1}
	row.X += w + 1
	row.W -= w + 1
	return head, row
}

// Paint uses the enclosing surface fill, including in floating windows.
func (h SelectionHeader) Paint(buf *surface.CellBuffer, ox, oy int, r Rect, tokens *TokenSet) {
	if r.Empty() || tokens == nil {
		return
	}
	label := h.label(r.W)
	if label == "" {
		return
	}
	// Both checkbox forms are ASCII.
	x := buf.WriteString(ox+r.X, oy+r.Y, label[:CheckboxWidth], tokens.Color(ColorAccent), cell.NoColor, 0)
	buf.WriteString(x, oy+r.Y, label[CheckboxWidth:], tokens.Color(ColorMuted), cell.NoColor, 0)
}

// Handle toggles the entire filtered group from the checkbox or its label.
func (h SelectionHeader) Handle(ctx EventContext, e Event, r Rect) EventResult {
	if e.Kind != EventMouseClick || e.MouseClick.Button != tea.MouseLeft || !r.Contains(ctx.LocalX, ctx.LocalY) ||
		ctx.LocalX-r.X >= rendering.VisibleWidth(h.label(r.W)) {
		return EventResult{}
	}
	if h.Marks.Count() == h.Total {
		h.Marks.Clear()
	} else {
		h.SelectAll()
	}
	return EventResult{Handled: true, Invalidate: InvalidateLayout | InvalidatePaint}
}

// SelectionHeader binds the header to the same rows as keyboard selection.
func (l *List) SelectionHeader() SelectionHeader {
	if l.marks.Count() == 0 {
		return SelectionHeader{}
	}
	if l.markable < 0 {
		l.markable = markableCount(len(l.items), l.rowID)
	}
	return SelectionHeader{&l.marks, l.markable, l.MarkAll}
}

// SelectionHeader counts items, not the lines they occupy.
func (v *VirtualList) SelectionHeader() SelectionHeader {
	if v.marks.Count() == 0 {
		return SelectionHeader{}
	}
	if v.markable < 0 {
		v.markable = markableCount(len(v.items), v.rowID)
	}
	return SelectionHeader{&v.marks, v.markable, v.MarkAll}
}

func markableCount(n int, key func(int) string) int {
	total := 0
	for i := range n {
		if key(i) != "" {
			total++
		}
	}
	return total
}
