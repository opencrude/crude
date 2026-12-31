package ui

import (
	"iter"
	"maps"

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

// IDs visits only marked identities, in no particular order. Use MarkedRows
// for operations that require the collection's display order.
func (m *RowMarks) IDs() iter.Seq[string] { return maps.Keys(m.ids) }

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
		if m.Has(key) && !keep.Has(key) {
			keep.Toggle(key)
		}
	}
	keep.anchor = ""
	for i := range n {
		if m.anchor != "" && id(i) == m.anchor {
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
		if m.anchor != "" && id(i) == m.anchor {
			from = i
			break
		}
	}
	m.anchor = id(from)
	m.ids = make(map[string]bool, max(from, to)-min(from, to)+1)
	for i := min(from, to); i <= max(from, to); i++ {
		if key := id(i); key != "" {
			m.ids[key] = true
		}
	}
}

// SelectAll marks the visible result set, not just the current viewport.
func (m *RowMarks) SelectAll(n int, id func(int) string) { m.Clear(); m.Extend(n, 0, n-1, id) }

// SetRowActions reserves a touch target for marking and one for the menu.
// A table without group operations keeps its original geometry and gestures.
func (t *Table) SetRowActions(action string) {
	t.context = action
	t.scroll.trailingControl = action != ""
	if action == "" {
		t.marks.Clear()
	}
	t.recomputeWidths()
}

// Marks returns the table's explicit multi-row selection.
func (t *Table) Marks() *RowMarks { return &t.marks }

// ActionRows returns the clicked row, or its marked group in display order.
func (t *Table) ActionRows(id string) []TableRow {
	return actionRows(t.rows, &t.marks, id, t.rowID)
}

func (t *Table) rowID(i int) string { return t.rows[i].ID }

// RowMarkStyle separates picking items for a task from browsing a timeline.
type RowMarkStyle uint8

const (
	// RowChecks keeps checkboxes visible for explicit selection tasks.
	RowChecks RowMarkStyle = iota
	// RowChecksOnSelection shows the check column only during batch work.
	RowChecksOnSelection
	// RowChecksBesideText is RowChecksOnSelection for rows whose text starts at
	// the edge: a blank column keeps the check apart from it.
	RowChecksBesideText
)

// Gutters is the room of the controls of a row in a collection with this style.
func (style RowMarkStyle) Gutters(tokens *TokenSet, width int, marks *RowMarks, compact bool) RowGutters {
	g := ResourceGutters(tokens, width, style != RowChecks, marks, compact)
	switch {
	case style == RowChecksOnSelection:
		return g.Inside()
	case style == RowChecksBesideText && g.Left > 0 && width >= 40:
		g.Left++
	}
	return g
}

// RowGutters is the single paint and hit geometry for checked collections.
// Hierarchy controls and content start after the leading checkbox.
type RowGutters struct {
	Left, Right int
	// inset is the blank column before the checkbox.
	inset int
}

// Inside keeps a blank column before the checkbox, for rows that reach the
// edge of their panel: the checkbox stands on the column of the header, and the
// fill of the row has room for its round end.
func (g RowGutters) Inside() RowGutters {
	if g.Left > 0 {
		g.Left++
		g.inset = 1
	}
	return g
}

// ResourceGutters reserves checkboxes for selection tasks, and a menu
// target only in compact presentation. A narrow desktop pane is not a phone.
func ResourceGutters(tokens *TokenSet, width int, dense bool, marks *RowMarks, compact bool) RowGutters {
	var g RowGutters
	if width < 8 {
		return g
	}
	if !dense || marks.Count() > 0 {
		g.Left = CheckboxWidth(tokens)
	}
	if !dense && width >= 40 {
		g.Left++
	}
	if compact {
		g.Right = 1
		if width >= 40 {
			g.Right = 3
		}
	}
	return g
}

// menuRow shows one affordance for the pointer or the keyboard, never a
// column of dots. A mark is not a cursor. Hover does not move selection.
func menuRow(ctx PaintContext, cursor, hover int) int {
	if ctx.Hovered && hover >= 0 {
		return hover
	}
	if ctx.Focused {
		return cursor
	}
	return -1
}

func (t *Table) gutters() RowGutters {
	if t.context == "" || t.phone || t.Bounds().W < 14 {
		return RowGutters{}
	}
	if t.markStyle != RowChecks {
		return t.markStyle.Gutters(t.tokens, t.Bounds().W, &t.marks, t.compact)
	}
	g := RowGutters{Left: 4}
	if t.compact {
		g.Right = 4
	}
	return g
}
func (t *Table) actionWidth() int { g := t.gutters(); return g.Left + g.Right }

// RowGutters aligns an external header with this list's current content.
func (l *List) RowGutters(width int) RowGutters {
	if l.context == "" {
		return RowGutters{}
	}
	return l.markStyle.Gutters(l.tokens, width, &l.marks, l.compact)
}

// Paint uses the same gutters as the collection hit test.
func (g RowGutters) Paint(buf *surface.CellBuffer, tokens *TokenSet, x, y, width int, checked, showMenu bool, bg cell.Color) {
	if tokens == nil || g.Right == 0 && g.Left == 0 {
		return
	}
	box := RowCheckbox{W: CheckboxWidth(tokens), H: 1, Checked: checked}
	role, menu := ColorMuted, ColorMuted
	if box.Checked {
		role = ColorAccent2
	}
	if bg.Equal(tokens.TreeCursorBg()) {
		// The row that the keys act on shows both affordances as clearly as its text.
		role, menu = ColorFg, ColorFg
	}
	if g.Left > 0 {
		box.Paint(buf, x+g.inset, y, tokens, bg, role, StateDefault)
	}
	if showMenu && g.Right > 0 {
		buf.WriteString(x+width-min(2, g.Right), y, "…", tokens.Color(menu), bg, 0)
	}
}
func (t *Table) groupEvent(ctx EventContext, evt Event) (EventResult, bool) {
	if t.showHeader && !t.phone && evt.Kind == EventMouseClick && ctx.LocalY == 0 {
		if t.markStyle == RowChecks && t.gutters().Left > 0 && evt.MouseClick.Button == tea.MouseLeft && ctx.LocalX >= 0 && ctx.LocalX < CheckboxWidth(t.tokens) {
			if t.marks.Count() == len(t.rows) {
				t.marks.Clear()
			} else {
				t.MarkAll()
			}
			return EventResult{Handled: true, Invalidate: InvalidateLayout | InvalidatePaint}, true
		}
		result := t.selectionHeader().Handle(ctx, evt, t.selectionRect())
		return result, result.Handled
	}
	return RowGroup[TableRow]{Marks: &t.marks, Action: t.context, Width: t.Bounds().W, Gutters: t.gutters(), Index: t.sel.Index(), Rows: t.rows, Key: t.rowID, At: t.rowAt, Select: t.SelectIndex}.Handle(ctx, evt)
}

// SetRowActions enables the same checkboxes, menu and gestures as Table.
func (l *List) SetRowActions(action string) {
	l.context = action
	l.scroll.trailingControl = action != ""
	if action == "" {
		l.marks.Clear()
	}
}

// Marks returns the explicit selection, independent of the browsing cursor.
func (l *List) Marks() *RowMarks { return &l.marks }

// RowContentWidth excludes the check and menu gutters for wrapped row layout.
func (l *List) RowContentWidth(width int) int {
	g := l.RowGutters(width)
	return width - g.Left - g.Right
}
func (l *List) rowID(i int) string {
	item := l.items[i]
	if item.Command || !item.Selectable() {
		return ""
	}
	return item.ID
}

// ActionRows returns the addressed resource or its checked group in display order.
func (l *List) ActionRows(id string) []ListItem { return actionRows(l.items, &l.marks, id, l.rowID) }

// HasRowActions reports that the rows have checks and a menu (SetRowActions).
func (l *List) HasRowActions() bool { return l.context != "" }

// HasRowActions reports that the rows have checks and a menu (SetRowActions).
func (t *Table) HasRowActions() bool { return t.context != "" }

// MarkedRows returns just the checked resources, even when the cursor has moved.
func (l *List) MarkedRows() []ListItem { return markedRows(l.items, &l.marks, l.rowID) }

// MarkedRows returns just the checked table rows in display order.
func (t *Table) MarkedRows() []TableRow { return markedRows(t.rows, &t.marks, t.rowID) }

func markedRows[T any](rows []T, marks *RowMarks, key func(int) string) []T {
	out := make([]T, 0, marks.Count())
	for i := range rows {
		if marks.Has(key(i)) {
			out = append(out, rows[i])
		}
	}
	return out
}

func actionRows[T any](rows []T, marks *RowMarks, id string, key func(int) string) []T {
	if id == "" {
		return nil
	}
	if marks.Has(id) {
		return markedRows(rows, marks, key)
	}
	for i := range rows {
		if key(i) == id {
			return []T{rows[i]}
		}
	}
	return nil
}

// RowGroup binds a collection's own identity, cursor and hit mapping to
// the shared selection gestures. It never keeps a second copy of the rows.
type RowGroup[T any] struct {
	Marks        *RowMarks
	Rows         []T
	Key          func(int) string
	At           func(int) int
	Select       func(int) bool
	Action       string
	Width, Index int
	Gutters      RowGutters
}

// Handle returns false for ordinary navigation and activation.
func (g RowGroup[T]) Handle(ctx EventContext, evt Event) (EventResult, bool) {
	if g.Action == "" || len(g.Rows) == 0 {
		return EventResult{}, false
	}
	rows, key, index, marks := g.Rows, g.Key, g.Index, g.Marks
	result := EventResult{Handled: true, Invalidate: InvalidateLayout | InvalidatePaint}

	selected := ""
	if index >= 0 && index < len(rows) {
		selected = key(index)
	}
	switch evt.Kind {
	case EventKey:
		switch {
		case evt.Key.Code == tea.KeyEsc && marks.Count() > 0:
			marks.Clear()
		case evt.Key.Code == 'a' && evt.Key.Mod == tea.ModCtrl:
			marks.SelectAll(len(rows), key)
		case evt.Key.Code == tea.KeyF10 && evt.Key.Mod == tea.ModShift && selected != "":
			result.Action = &Action{ID: g.Action, Payload: rows[index]}
		case evt.Key.Code == tea.KeySpace && selected != "":
			marks.Toggle(selected)
		default:
			return EventResult{}, false
		}
	case EventMouseClick:
		if evt.MouseClick.Button != tea.MouseLeft {
			return EventResult{}, false
		}
		hit := g.Gutters.Left > 0 && ctx.LocalX >= 0 && ctx.LocalX < min(3, g.Gutters.Left)
		more := g.Gutters.Right > 0 && ctx.LocalX >= g.Width-min(3, g.Gutters.Right) && ctx.LocalX < g.Width
		i := g.At(ctx.LocalY)
		if i < 0 || i >= len(rows) || key(i) == "" {
			return EventResult{}, false
		}
		switch {
		case more:
			result.Action = &Action{ID: g.Action, Payload: rows[i]}
			return result, true
		case evt.MouseClick.Mod.Contains(tea.ModShift) && selected != "":
			marks.Extend(len(rows), index, i, key)
		case hit || evt.MouseClick.Mod.Contains(tea.ModCtrl) || marks.Count() > 0:
			// While a row is checked, a click anywhere on a row checks or
			// unchecks it. It never opens one: Enter does.
			marks.Toggle(key(i))
		default:
			return EventResult{}, false
		}
		g.Select(i)
	default:
		return EventResult{}, false
	}
	return result, true
}

// MarkAll checks the current result set, excluding command and detail rows.
func (l *List) MarkAll() { l.marks.SelectAll(len(l.items), l.rowID) }

// MarkAll checks the current table result set.
func (t *Table) MarkAll() { t.marks.SelectAll(len(t.rows), t.rowID) }

// SelectionItems gives touch and pointer users the same group controls as
// Ctrl+A and Escape. Use the live collection, never a saved range of indexes.
func (l *List) SelectionItems(id string) []ContextMenuItem {
	if l.markStyle != RowChecks {
		return l.marks.Menu(id, l.MarkAll)
	}
	return selectionItems(&l.marks, l.MarkAll)
}

// SelectionItems offers select-all and clear for a table's current results.
func (t *Table) SelectionItems(id string) []ContextMenuItem {
	if t.markStyle != RowChecks || t.phone {
		return t.marks.Menu(id, t.MarkAll)
	}
	return selectionItems(&t.marks, t.MarkAll)
}
func selectionItems(m *RowMarks, all func()) []ContextMenuItem {
	items := []ContextMenuItem{{ID: SelectionAll, Label: "Select all", Detail: "Ctrl+A", Action: all}}
	if m.Count() > 0 {
		items = append(items, ContextMenuItem{ID: SelectionClear, Label: "Clear selection", Detail: "Esc", Action: m.Clear})
	}
	return items
}

// Menu adds touch selection for dense collections without a permanent gutter.
func (m *RowMarks) Menu(id string, all func()) []ContextMenuItem {
	label := "Select"
	if m.Has(id) {
		label = "Deselect"
	}
	return append([]ContextMenuItem{{ID: SelectionRow, Label: label, Detail: "Space", Action: func() { m.Toggle(id) }}}, selectionItems(m, all)...)
}
