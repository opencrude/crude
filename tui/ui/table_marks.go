package ui

import (
	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/surface"
)

// RowMarks keeps an explicit group separate from the browsing cursor. IDs,
// never positions, survive a sort. A filter cannot leave hidden targets.
type RowMarks struct {
	ids    map[string]bool
	anchor string
}

// Count returns the number of marked rows.
func (m *RowMarks) Count() int { return len(m.ids) }

// Has reports whether id belongs to the group.
func (m *RowMarks) Has(id string) bool { return m.ids[id] }

// Clear releases the entire group and its range anchor.
func (m *RowMarks) Clear() { *m = RowMarks{} }

// Toggle adds or removes one row.
func (m *RowMarks) Toggle(id string) {
	if id == "" {
		return
	}
	m.anchor = id
	if m.ids == nil {
		m.ids = make(map[string]bool)
	}
	if m.Has(id) {
		delete(m.ids, id)
	} else {
		m.ids[id] = true
	}
}

// Retain drops rows that disappeared from the current collection.
func (m *RowMarks) Retain(n int, id func(int) string) {
	if m.ids == nil && m.anchor == "" {
		return
	}
	var keep RowMarks
	for i := range n {
		key := id(i)
		if m.Has(key) {
			keep.Toggle(key)
		}
	}
	keep.anchor = ""
	for i := range n {
		if id(i) == m.anchor {
			keep.anchor = m.anchor
			break
		}
	}
	*m = keep
}

// Extend replaces the group with the inclusive range from the anchor.
func (m *RowMarks) Extend(n, from, to int, id func(int) string) {
	if from < 0 || to < 0 || from >= n || to >= n {
		return
	}
	for i := range n {
		if id(i) == m.anchor {
			from = i
			break
		}
	}
	m.anchor = id(from)
	m.ids = make(map[string]bool, max(from, to)-min(from, to)+1)
	for i := min(from, to); i <= max(from, to); i++ {
		m.ids[id(i)] = true
	}
}

// SelectAll marks the visible result set, not just the current viewport.
func (m *RowMarks) SelectAll(n int, id func(int) string) { m.Clear(); m.Extend(n, 0, n-1, id) }

// SetRowActions reserves a touch target for marking and one for the menu.
// A table without group operations keeps its original geometry and gestures.
func (t *Table) SetRowActions(action string) {
	t.context = action
	if action == "" {
		t.marks.Clear()
	}
	t.recomputeWidths()
}

// Marks returns the table's explicit multi-row selection.
func (t *Table) Marks() *RowMarks { return &t.marks }

// ActionRows returns the clicked row, or its marked group in display order.
func (t *Table) ActionRows(id string) []TableRow {
	var rows []TableRow
	group := t.marks.Has(id)
	for _, row := range t.rows {
		if row.ID == id || group && t.marks.Has(row.ID) {
			rows = append(rows, row)
		}
	}
	return rows
}

func (t *Table) rowID(i int) string { return t.rows[i].ID }
func (t *Table) actionWidth() int {
	if t.context != "" && t.Bounds().W >= 14 {
		return 8
	}
	return 0
}
func (t *Table) paintMarks(buf *surface.CellBuffer, x, y int, checked, header bool, state ControlState, bg cell.Color) {
	if t.actionWidth() == 0 {
		return
	}
	box := RowCheckbox{Rect: Rect{W: CheckboxWidth, H: 1}, Checked: checked && len(t.rows) > 0}
	box.Mixed = header && !box.Checked && t.marks.Count() > 0
	role, menu := ColorMuted, ColorAccent
	if box.Checked || box.Mixed {
		role = ColorAccent
	}
	if state == StateFocused {
		// The focused row uses an accent fill. Invert both affordances with its text.
		role, menu = ColorBg, ColorBg
	}
	box.Paint(buf, x, y, t.tokens, bg, role, StateDefault)
	if !header {
		buf.WriteString(x+t.Bounds().W-2, y, "…", t.color(menu), bg, cell.AttrBold)
	}
}
func (t *Table) groupEvent(ctx EventContext, evt Event) (EventResult, bool) {
	result := EventResult{Handled: true, Invalidate: InvalidateLayout | InvalidatePaint}
	index := t.sel.Index()
	if index < 0 || index >= len(t.rows) {
		return EventResult{}, false
	}
	switch evt.Kind {
	case EventKey:
		switch {
		case evt.Key.Code == tea.KeyEsc && t.marks.Count() > 0:
			t.marks.Clear()
		case evt.Key.Code == 'a' && evt.Key.Mod == tea.ModCtrl:
			t.marks.SelectAll(len(t.rows), t.rowID)
		case evt.Key.Code == tea.KeySpace:
			t.marks.Toggle(t.rowID(index))
		case evt.Key.Code == tea.KeyEnter && t.marks.Has(t.rowID(index)):
			result.Action = &Action{ID: t.context, Payload: t.rows[index]}
		default:
			return EventResult{}, false
		}
	case EventMouseClick:
		if evt.MouseClick.Button != tea.MouseLeft {
			return EventResult{}, false
		}
		hit := t.actionWidth() > 0 && ctx.LocalX >= 0 && ctx.LocalX < CheckboxWidth
		more := t.actionWidth() > 0 && ctx.LocalX >= t.Bounds().W-3
		if hit && t.showHeader && ctx.LocalY == 0 {
			if t.marks.Count() == len(t.rows) {
				t.marks.Clear()
			} else {
				t.marks.SelectAll(len(t.rows), t.rowID)
			}
			return result, true
		}
		i := t.rowAt(ctx.LocalY)
		if i < 0 {
			return EventResult{}, false
		}
		switch {
		case more:
			result.Action = &Action{ID: t.context, Payload: t.rows[i]}
			return result, true
		case evt.MouseClick.Mod.Contains(tea.ModShift):
			t.marks.Extend(len(t.rows), index, i, t.rowID)
		case hit || evt.MouseClick.Mod.Contains(tea.ModCtrl):
			t.marks.Toggle(t.rowID(i))
		case t.marks.Count() > 0:
			t.marks.Clear()
		default:
			return EventResult{}, false
		}
		t.SelectIndex(i)
	default:
		return EventResult{}, false
	}
	return result, true
}
