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
		if m.Has(key) {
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
)

func (style RowMarkStyle) gutters(width int, marks *RowMarks, compact bool) RowGutters {
	return ResourceGutters(width, style != RowChecks, marks, compact)
}

// RowGutters is the single paint and hit geometry for checked collections.
// A dense list may already have hierarchy controls in the first column;
// expose marking through its trailing menu until selection mode starts.
type RowGutters struct{ Left, Right int }

// ResourceGutters reserves checkboxes for selection tasks, and a menu
// target only in compact presentation. A narrow desktop pane is not a phone.
func ResourceGutters(width int, dense bool, marks *RowMarks, compact bool) RowGutters {
	var g RowGutters
	if width < 8 {
		return g
	}
	if !dense || marks.Count() > 0 {
		g.Left = CheckboxWidth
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
	if t.context == "" || t.Bounds().W < 14 {
		return RowGutters{}
	}
	if t.markStyle != RowChecks {
		return t.markStyle.gutters(t.Bounds().W, &t.marks, t.compact)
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
	return l.markStyle.gutters(width, &l.marks, l.compact)
}

func (t *Table) paintMarks(buf *surface.CellBuffer, x, y int, checked, header, showMenu bool, bg cell.Color) {
	if t.actionWidth() != 0 {
		t.gutters().Paint(buf, t.tokens, x, y, t.Bounds().W, checked && len(t.rows) > 0, header, t.marks.Count() > 0, showMenu, bg)
	}
}

// Paint uses the same gutters as the collection hit test.
func (g RowGutters) Paint(buf *surface.CellBuffer, tokens *TokenSet, x, y, width int, checked, header, anyMarked, showMenu bool, bg cell.Color) {
	if tokens == nil || g.Right == 0 && g.Left == 0 {
		return
	}
	box := RowCheckbox{W: CheckboxWidth, H: 1, Checked: checked}
	box.Mixed = header && !checked && anyMarked
	role, menu := ColorMuted, ColorMuted
	if box.Checked || box.Mixed {
		role = ColorAccent
	}
	if bg.Equal(tokens.Color(ColorAccent)) {
		// The focused row uses an accent fill. Invert both affordances with its text.
		role, menu = ColorBg, ColorBg
	}
	if g.Left > 0 {
		box.Paint(buf, x, y, tokens, bg, role, StateDefault)
	}
	if !header && showMenu && g.Right > 0 {
		buf.WriteString(x+width-min(2, g.Right), y, "…", tokens.Color(menu), bg, 0)
	}
}
func (t *Table) groupEvent(ctx EventContext, evt Event) (EventResult, bool) {
	return RowGroup[TableRow]{Marks: &t.marks, Action: t.context, Width: t.Bounds().W, Gutters: t.gutters(), Header: t.showHeader, Index: t.sel.Index(), Rows: t.rows, Key: t.rowID, At: t.rowAt, Select: t.SelectIndex}.Handle(ctx, evt)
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
	Header       bool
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
		case evt.Key.Code == tea.KeyEnter && marks.Has(selected):
			result.Action = &Action{ID: g.Action, Payload: rows[index]}
		default:
			return EventResult{}, false
		}
	case EventMouseClick:
		if evt.MouseClick.Button != tea.MouseLeft {
			return EventResult{}, false
		}
		hit := g.Gutters.Left > 0 && ctx.LocalX >= 0 && ctx.LocalX < CheckboxWidth
		more := g.Gutters.Right > 0 && ctx.LocalX >= g.Width-min(3, g.Gutters.Right) && ctx.LocalX < g.Width
		if hit && g.Header && ctx.LocalY == 0 {
			if marks.Count() == len(rows) {
				marks.Clear()
			} else {
				marks.SelectAll(len(rows), key)
			}
			return result, true
		}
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
		case hit || evt.MouseClick.Mod.Contains(tea.ModCtrl):
			marks.Toggle(key(i))
		case marks.Count() > 0:
			marks.Clear()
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
	if t.markStyle != RowChecks {
		return t.marks.Menu(id, t.MarkAll)
	}
	return selectionItems(&t.marks, t.MarkAll)
}
func selectionItems(m *RowMarks, all func()) []ContextMenuItem {
	items := []ContextMenuItem{{Label: "Select all", Detail: "Ctrl+A", Action: all}}
	if m.Count() > 0 {
		items = append(items, ContextMenuItem{Label: "Clear selection", Detail: "Esc", Action: m.Clear})
	}
	return items
}

// InsetActions uses the trailing padding already painted by sidebar rows.
// This is a touch target, not a second column to deduct from the row width.
func InsetActions(compact bool) RowGutters {
	if compact {
		return RowGutters{Right: 1}
	}
	return RowGutters{}
}

// PaintInset marks an explicit selection on the row's own background. A compact
// menu uses this same cell and never displaces a badge.
func (m *RowMarks) PaintInset(buf *surface.CellBuffer, tokens *TokenSet, x, y int, id string, showMenu bool) {
	if tokens == nil || id == "" {
		return
	}
	if m.Has(id) {
		buf.WriteString(x, y, CheckIcon.ForFont(tokens.NerdFont()), tokens.Color(ColorAccent), buf.Get(x, y).BG, 0)
	} else if showMenu {
		buf.WriteString(x, y, "…", tokens.Color(ColorMuted), buf.Get(x, y).BG, 0)
	}
}

// Menu adds touch selection for dense collections without a permanent gutter.
func (m *RowMarks) Menu(id string, all func()) []ContextMenuItem {
	label := "Select"
	if m.Has(id) {
		label = "Deselect"
	}
	return append([]ContextMenuItem{{Label: label, Detail: "Space", Action: func() { m.Toggle(id) }}}, selectionItems(m, all)...)
}
