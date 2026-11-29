package ui

import (
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
)

// maxKeyValueRows caps the rows a grid paints before it scrolls. Header sets
// are short; the cap keeps an accidental paste of fifty rows from pushing the
// rest of the form off screen.
const maxKeyValueRows = 6

// compactKeyValueRows caps the same table for docked (compact) forms, which
// share their rows with the chat surface.
const compactKeyValueRows = 3

// keyValueGutter is the right-hand column reserved for the row-remove
// affordance. The gutter keeps a removed row from swallowing value text.
const keyValueGutter = 3

// Column captions and the add-row affordance. They are plain text labels, not
// glyphs: the app has no dedicated add icon and the shared Close glyph marks
// removal only.
const (
	keyValueNameHeader  = "Name"
	keyValueValueHeader = "Value"
	keyValueAddLabel    = "Add header"
	keyValueNameHint    = "name"
	keyValueValueHint   = "value"
	keyValueStoredHint  = "Type to replace the stored value"
)

// keyValueStoredMask paints a stored value exactly as a password field paints
// a stored credential.
const keyValueStoredMask = "••••••••"

// KeyValuePair is one editable row of a KeyValueGrid.
type KeyValuePair struct {
	Key   string
	Value string
}

// KeyValueGrid is the editable two-column table behind keyed lists such as
// request headers. Every row is one Name/value pair edited in place, so there
// is no syntax to remember.
//
// Each cell behaves like a text input. A click places the caret in the cell
// under the pointer. Tab and Shift+Tab move through the cells in reading
// order, select the cell's text, and leave the table after its last stop.
// Enter moves to the next cell. Up and Down move between rows and leave the
// table at its ends. Esc cancels the open cell edit. Without an open cell,
// typing replaces the focused cell, and Backspace or Delete removes the row.
// The add row below the last pair creates the next row, and a row left empty
// is removed when focus leaves it.
type KeyValueGrid struct {
	Base
	tokens                    *TokenSet
	label, detail             string
	addLabel                  string
	nameCaption, valueCaption string
	rows                      []KeyValuePair
	row                       int // focused row index; len(rows) is the add row
	col                       int // 0 = name column, 1 = value column
	editing                   bool
	readOnly                  bool
	// editOrigin is the cell text when the open edit began; Esc restores it.
	editOrigin string
	// hover is the row under the pointer, -1 when none.
	hover int
	// fill is the table's box fill, owned by the containing field.
	fill    cell.Color
	fillSet bool
	// stored marks a value the core keeps and never sends to the shell.
	stored   string
	nameCols int
	scroll   *ScrollModel
	keyEdit  *TextField
	valEdit  *TextField
	changed  func()
}

// NewKeyValueGrid builds an empty grid. Rows arrive through SetValue/SetRows.
func NewKeyValueGrid(id ComponentID, tokens *TokenSet) *KeyValueGrid {
	return &KeyValueGrid{Base: NewBase(id), tokens: tokens, hover: -1, scroll: NewScrollModel()}
}

// SetCaptions names the two columns ("Variable", "Value").
func (g *KeyValueGrid) SetCaptions(name, value string) {
	g.nameCaption, g.valueCaption = name, value
	g.measureColumns()
}

func (g *KeyValueGrid) captions() (string, string) {
	name, value := keyValueNameHeader, keyValueValueHeader
	if g.nameCaption != "" {
		name = g.nameCaption
	}
	if g.valueCaption != "" {
		value = g.valueCaption
	}
	return name, value
}

// SetAddLabel names the append row for what the table holds ("Add variable").
func (g *KeyValueGrid) SetAddLabel(label string) { g.addLabel = label }

// SetStoredValue names the value that stands for a secret the core keeps and
// never sends. Such a value paints masked, a new value replaces it, and
// renaming its row asks for the value again.
func (g *KeyValueGrid) SetStoredValue(marker string) { g.stored = marker }

func (g *KeyValueGrid) isStored(value string) bool { return g.stored != "" && value == g.stored }

func (g *KeyValueGrid) SetTokens(ts *TokenSet) {
	g.tokens = ts
	if g.keyEdit != nil {
		g.keyEdit.SetTokens(ts)
	}
	if g.valEdit != nil {
		g.valEdit.SetTokens(ts)
	}
}

// SetTitle carries the owning field's label and description so the grid can
// answer Semantics without the parent re-publishing them.
func (g *KeyValueGrid) SetTitle(label, detail string) { g.label, g.detail = label, detail }

// SetFill sets the table's box fill. The containing field owns the box
// states, so the table lights exactly like every other control box.
func (g *KeyValueGrid) SetFill(c cell.Color) { g.fill, g.fillSet = c, true }

// SetReadOnly renders the inherited set without editing affordances. The
// parent decides this from the field state (disabled/read-only).
func (g *KeyValueGrid) SetReadOnly(v bool) {
	if v {
		g.editing = false
	}
	g.readOnly = v
	g.row = g.clampRow(g.row)
}

func (g *KeyValueGrid) ReadOnly() bool { return g.readOnly }

// OnChanged fires after any row mutation so hosts can re-read the value.
func (g *KeyValueGrid) OnChanged(fn func()) { g.changed = fn }

// SetRows replaces the row set, keeping the focused row when it still exists.
func (g *KeyValueGrid) SetRows(rows []KeyValuePair) {
	g.rows = append([]KeyValuePair(nil), rows...)
	g.row = g.clampRow(g.row)
	if g.row >= len(g.rows) {
		g.editing = false
	}
	g.measureColumns()
	g.reveal()
}

// Rows returns a copy of the current row set in display order.
func (g *KeyValueGrid) Rows() []KeyValuePair { return append([]KeyValuePair(nil), g.rows...) }

// maxRow is the focusable row ceiling: the add row exists only when the set is
// editable, so an inherited table can never park focus on a dead affordance.
func (g *KeyValueGrid) maxRow() int {
	if g.readOnly {
		return max(0, len(g.rows)-1)
	}
	return len(g.rows)
}

// clampRow keeps a focus row inside the live rows and the add row.
func (g *KeyValueGrid) clampRow(row int) int { return min(max(row, 0), g.maxRow()) }

// Count reports the live row count (the add row is not a row).
func (g *KeyValueGrid) Count() int { return len(g.rows) }

// FocusedRow reports the focused row index; len(rows) is the add row.
func (g *KeyValueGrid) FocusedRow() int { return g.row }

// FocusedColumn reports the focused cell: 0 for the name, 1 for the value.
func (g *KeyValueGrid) FocusedColumn() int { return g.col }

// Editing reports whether a cell editor is open.
func (g *KeyValueGrid) Editing() bool { return g.editing }

// SetValue loads rows from the shared "Name: value" line protocol. A line that
// is not a pair is preserved as a row with an empty value so the mistake stays
// visible and fixable in the table instead of silently vanishing.
func (g *KeyValueGrid) SetValue(text string) { g.SetRows(ParseKeyValueLines(text)) }

// Value serializes the rows back to the "Name: value" line protocol, in the
// order the user arranged them.
func (g *KeyValueGrid) Value() string { return FormatKeyValueLines(g.rows) }

// ActiveEditor returns the cell editor currently open, or nil. The parent uses
// it for clipboard targets and cursor-frame ticking.
func (g *KeyValueGrid) ActiveEditor() *TextField {
	if !g.editing || g.row >= len(g.rows) {
		return nil
	}
	return g.editor(g.col)
}

// NeedsFrame reports cursor blink ownership while a cell editor is open.
func (g *KeyValueGrid) NeedsFrame() bool { return g.editing }

// PreferredHeight reports the grid rows for the current row set: the column
// header, the visible rows, and the add row.
func (g *KeyValueGrid) PreferredHeight() int {
	return 1 + min(len(g.rows), maxKeyValueRows) + g.addRows()
}

// addRows is 1 while the set is editable (the add row), 0 while inherited.
func (g *KeyValueGrid) addRows() int {
	if g.readOnly {
		return 0
	}
	return 1
}

func (g *KeyValueGrid) Measure(_ LayoutContext, cs Constraints) Size {
	return cs.ClampSize(Size{W: cs.MaxW, H: g.PreferredHeight()})
}

func (g *KeyValueGrid) Layout(_ LayoutContext, r Rect) {
	g.SetBounds(r)
	g.reveal()
}

// reveal keeps the focused row in the viewport and places the open cell
// editor on it. Every change of rows, focus or scroll calls it, so the editor
// is never painted at an old position.
func (g *KeyValueGrid) reveal() {
	if g.scroll == nil {
		g.scroll = NewScrollModel()
	}
	r := g.Bounds()
	g.scroll.SetContent(len(g.rows))
	if r.H > 0 {
		g.scroll.SetViewport(max(1, r.H-1-g.addRows()))
	}
	if g.row < len(g.rows) {
		g.scroll.EnsureVisible(g.row)
	}
	if !g.editing || g.row >= len(g.rows) || r.Empty() {
		return
	}
	x, w := g.cellSpan(g.col, r.W)
	g.editor(g.col).Layout(LayoutContext{}, Rect{X: x, Y: 1 + g.row - g.scroll.Offset(), W: w, H: 1})
}

// cellSpan is a cell's text start and width in grid-local columns. Column
// nameWidth-1 and column 0 are the cells' padding, where the focus edge sits.
func (g *KeyValueGrid) cellSpan(col, w int) (int, int) {
	nameW := g.nameWidth(w)
	if col == 0 {
		return 1, max(1, nameW-1)
	}
	return nameW + 1, max(1, w-nameW-keyValueGutter)
}

// measureColumns sizes the name column from the committed names, so the
// columns never move while a cell is being typed.
func (g *KeyValueGrid) measureColumns() {
	name, _ := g.captions()
	width := rendering.VisibleWidth(name)
	for _, row := range g.rows {
		width = max(width, rendering.VisibleWidth(row.Key))
	}
	g.nameCols = width + 2
}

// nameWidth resolves the name column: two fifths of the table, wider for long
// committed names, and capped at half so the value column never collapses.
func (g *KeyValueGrid) nameWidth(w int) int {
	avail := w - keyValueGutter
	width := max(g.nameCols, avail*2/5)
	if half := avail / 2; half > 0 && width > half {
		width = half
	}
	return max(2, width)
}

// contains reports whether a grid-local point is inside the table.
func (g *KeyValueGrid) contains(x, y int) bool {
	r := g.Bounds()
	return x >= 0 && y >= 0 && x < r.W && y < r.H
}

// rowAt maps a grid-local y to a row index, or -1 outside the row band.
func (g *KeyValueGrid) rowAt(localY int) int {
	r := g.Bounds()
	if localY < 1 || localY >= r.H {
		return -1
	}
	if localY == r.H-1 && !g.readOnly {
		return len(g.rows) // the add row
	}
	idx := g.scroll.Offset() + (localY - 1)
	if idx >= len(g.rows) {
		return -1
	}
	return idx
}

func (g *KeyValueGrid) color(role SemanticColor) cell.Color {
	if g.tokens == nil {
		return cell.NoColor
	}
	return g.tokens.Color(role)
}

// panelFill is the table's box: the field's fill when it set one, otherwise
// the shared box rule (raised while idle, the hover fill with focus).
func (g *KeyValueGrid) panelFill(ctx PaintContext) cell.Color {
	if g.fillSet {
		return g.fill
	}
	if (ctx.Focused || ctx.Hovered) && !g.readOnly {
		return g.color(ColorHover)
	}
	return g.color(ColorPopupSubtleBg)
}

func (g *KeyValueGrid) Paint(buf *surface.CellBuffer, originX, originY int, ctx PaintContext) {
	r := g.Bounds()
	if r.Empty() {
		return
	}
	x, y := originX+r.X, originY+r.Y
	panel := g.panelFill(ctx)
	FillRect(buf, 0, 0, Rect{X: x, Y: y, W: r.W, H: r.H}, cell.BlankCell(panel))
	g.paintHeaderRow(buf, x, y, r.W, panel)
	off, vh := g.scroll.Offset(), g.scroll.Viewport()
	for row := 0; row < vh && off+row < len(g.rows); row++ {
		g.paintRow(buf, x, y, y+1+row, r.W, off+row, panel, ctx)
	}
	if g.addRows() > 0 {
		g.paintAddRow(buf, x, y+r.H-1, r.W, panel, ctx)
	}
}

// paintHeaderRow captions the columns on the table's own box fill, so the
// whole table reads as one control rather than a header slab.
func (g *KeyValueGrid) paintHeaderRow(buf *surface.CellBuffer, x, y, w int, bg cell.Color) {
	ink := g.color(ColorMuted)
	nameCaption, valueCaption := g.captions()
	nameX, nameW := g.cellSpan(0, w)
	valueX, valueW := g.cellSpan(1, w)
	buf.WriteString(x+nameX, y, rendering.TruncateVisual(nameCaption, nameW, ""), ink, bg, cell.AttrBold)
	buf.WriteString(x+valueX, y, rendering.TruncateVisual(valueCaption, valueW, ""), ink, bg, cell.AttrBold)
}

// current reports whether row idx holds the keyboard focus of a focused table.
func (g *KeyValueGrid) current(idx int, ctx PaintContext) bool {
	return ctx.Focused && idx == g.row && idx < len(g.rows)+g.addRows()
}

// rowFill is the selection fill on the focused row, otherwise the box fill.
// Focus inside a form box never fills a row with the accent: the field's
// accent edge and label already name the focused control.
func (g *KeyValueGrid) rowFill(idx int, panel cell.Color, ctx PaintContext) cell.Color {
	if g.current(idx, ctx) {
		return g.color(ColorSelection)
	}
	return panel
}

// paintEdge marks the focused cell with the form's accent focus edge in the
// cell's left padding column.
func (g *KeyValueGrid) paintEdge(buf *surface.CellBuffer, x, y int, bg cell.Color) {
	buf.WriteString(x, y, DefaultGlyphsFromTokens(g.tokens).FocusEdge, g.color(ColorAccent), bg, 0)
}

// paintRow paints one row. gridY is the grid's own paint origin (the cell
// editor adds its own bounds to it); rowY is this row's absolute y.
func (g *KeyValueGrid) paintRow(buf *surface.CellBuffer, x, gridY, rowY, w, idx int, panel cell.Color, ctx PaintContext) {
	bg := g.rowFill(idx, panel, ctx)
	if bg != panel {
		FillRect(buf, 0, 0, Rect{X: x, Y: rowY, W: w, H: 1}, cell.BlankCell(bg))
	}
	ink, muted := g.color(ColorFg), g.color(ColorMuted)
	if g.readOnly {
		ink = muted
	}
	for col := 0; col < 2; col++ {
		g.paintCell(buf, x, gridY, rowY, w, idx, col, ink, muted, bg, ctx)
	}
	if g.current(idx, ctx) {
		cellX, _ := g.cellSpan(g.col, w)
		g.paintEdge(buf, x+cellX-1, rowY, bg)
	}
	if !g.readOnly {
		glyph := string(FirstRune(DefaultGlyphsFromTokens(g.tokens).Close, '✕'))
		removeInk := muted
		if idx == g.hover {
			removeInk = g.color(ColorError)
		}
		buf.WriteString(x+w-2, rowY, glyph, removeInk, bg, 0)
	}
}

func (g *KeyValueGrid) paintCell(buf *surface.CellBuffer, x, gridY, rowY, w, idx, col int, ink, muted, bg cell.Color, ctx PaintContext) {
	cellX, cellW := g.cellSpan(col, w)
	if g.editing && ctx.Focused && idx == g.row && g.col == col {
		// The editor carries its own grid-relative bounds: hand it the grid's
		// paint origin, never this row's y.
		ed := g.editor(col)
		ed.SetBackgroundColor(bg)
		ed.Paint(buf, x, gridY, PaintContext{Theme: ctx.Theme, Focused: true, Frame: ctx.Frame})
		return
	}
	row := g.rows[idx]
	text, hint := row.Key, keyValueNameHint
	if col == 1 {
		text, hint = row.Value, keyValueValueHint
		if g.isStored(text) {
			buf.WriteString(x+cellX, rowY, rendering.TruncateVisual(keyValueStoredMask, cellW, ""), ink, bg, 0)
			return
		}
	}
	if text == "" {
		buf.WriteString(x+cellX, rowY, rendering.TruncateVisual(hint, cellW, ""), muted, bg, cell.AttrItalic)
		return
	}
	buf.WriteString(x+cellX, rowY, rendering.TruncateVisual(text, cellW, "…"), ink, bg, 0)
}

func (g *KeyValueGrid) paintAddRow(buf *surface.CellBuffer, x, y, w int, panel cell.Color, ctx PaintContext) {
	idx := len(g.rows)
	bg := g.rowFill(idx, panel, ctx)
	if bg != panel {
		FillRect(buf, 0, 0, Rect{X: x, Y: y, W: w, H: 1}, cell.BlankCell(bg))
	}
	label := keyValueAddLabel
	if g.addLabel != "" {
		label = g.addLabel
	}
	ink := g.color(ColorMuted)
	if g.current(idx, ctx) || idx == g.hover {
		ink = g.color(ColorFg)
	}
	if g.current(idx, ctx) {
		g.paintEdge(buf, x, y, bg)
	}
	// The append row is an action: an accent "+" names it as one.
	buf.WriteString(x+1, y, "+", g.color(ColorAccent), bg, cell.AttrBold)
	buf.WriteString(x+3, y, rendering.TruncateVisual(label, max(1, w-4), ""), ink, bg, 0)
}

// editor returns the retained editor for a column, creating it on first use.
func (g *KeyValueGrid) editor(col int) *TextField {
	if col == 0 {
		if g.keyEdit == nil {
			g.keyEdit = NewTextField(NewID(g.ID(), "name"), g.tokens)
			g.keyEdit.SetPlaceholder(keyValueNameHint)
		}
		return g.keyEdit
	}
	if g.valEdit == nil {
		g.valEdit = NewTextField(NewID(g.ID(), "value"), g.tokens)
	}
	return g.valEdit
}

func (g *KeyValueGrid) Handle(ctx EventContext, evt Event) EventResult {
	if g.Bounds().Empty() {
		return EventResult{}
	}
	switch evt.Kind {
	case EventKey:
		return g.handleKey(ctx, evt)
	case EventMouseMotion, EventMouseRelease:
		// A drag that began in the open cell keeps selecting its text.
		if ed := g.ActiveEditor(); ed != nil && ed.IsSelecting() {
			return g.forwardEditor(ctx, ed, evt)
		}
		if evt.Kind == EventMouseMotion {
			return g.HoverAt(ctx.LocalX, ctx.LocalY)
		}
	case EventMouseClick:
		if evt.MouseClick.Button != tea.MouseLeft || !g.contains(ctx.LocalX, ctx.LocalY) {
			return EventResult{}
		}
		return g.handleClick(ctx, evt)
	case EventMouseWheel:
		if !g.contains(ctx.LocalX, ctx.LocalY) || g.scroll.MaxOffset() <= 0 {
			return EventResult{}
		}
		switch evt.MouseWheel.Button {
		case tea.MouseWheelUp:
			g.scroll.ScrollBy(-3)
		case tea.MouseWheelDown:
			g.scroll.ScrollBy(3)
		}
		g.placeEditorInView()
		return EventResult{Handled: true, Invalidate: InvalidatePaint}
	case EventCustom:
		if paste, ok := evt.Custom.(tea.PasteMsg); ok && !g.readOnly {
			g.paste(paste.Content)
			return EventResult{Handled: true, Invalidate: InvalidateLayout | InvalidatePaint}
		}
	}
	return EventResult{}
}

// HoverAt tracks the row under the pointer at a grid-local point.
func (g *KeyValueGrid) HoverAt(x, y int) EventResult {
	idx := -1
	if g.contains(x, y) && !g.readOnly {
		idx = g.rowAt(y)
	}
	if idx == g.hover {
		return EventResult{Handled: idx >= 0}
	}
	g.hover = idx
	return EventResult{Handled: true, Invalidate: InvalidatePaint}
}

// PointerLeft clears the hovered row when the pointer leaves the table.
func (g *KeyValueGrid) PointerLeft() { g.hover = -1 }

// placeEditorInView ends an edit whose row scrolled out of view, so a caret
// never paints over the header or the add row.
func (g *KeyValueGrid) placeEditorInView() {
	if !g.editing {
		return
	}
	if rowY := g.row - g.scroll.Offset(); rowY < 0 || rowY >= g.scroll.Viewport() {
		g.closeCell()
		return
	}
	x, w := g.cellSpan(g.col, g.Bounds().W)
	g.editor(g.col).Layout(LayoutContext{}, Rect{X: x, Y: 1 + g.row - g.scroll.Offset(), W: w, H: 1})
}

func (g *KeyValueGrid) forwardEditor(ctx EventContext, ed *TextField, evt Event) EventResult {
	res := ed.Handle(ChildEventContext(ctx, ed.Bounds()), evt)
	g.writeCell()
	res.Handled = true
	res.Invalidate |= InvalidatePaint
	return res
}

func (g *KeyValueGrid) handleKey(ctx EventContext, evt Event) EventResult {
	key := evt.Key
	switch key.Code {
	case tea.KeyUp:
		return g.moveVertical(-1)
	case tea.KeyDown:
		return g.moveVertical(1)
	}
	if g.readOnly {
		// An inherited table is a reader: only its rows move.
		return EventResult{}
	}
	if key.Code == tea.KeyTab {
		return g.tab(!key.Mod.Contains(tea.ModShift))
	}
	if g.editing {
		switch key.Code {
		case tea.KeyEnter:
			g.closeCell()
			g.advance()
			return EventResult{Handled: true, Invalidate: InvalidateLayout | InvalidatePaint}
		case tea.KeyEsc:
			g.cancelCell()
			return EventResult{Handled: true, Invalidate: InvalidateLayout | InvalidatePaint}
		}
		// Everything the cell editor owns (runes, Home/End, word and line
		// edits, clipboard chords) goes straight to it.
		return g.editKey(ctx, evt)
	}
	switch key.Code {
	case tea.KeyPgUp:
		g.pageRows(-1)
		return EventResult{Handled: true, Invalidate: InvalidateLayout | InvalidatePaint}
	case tea.KeyPgDown:
		g.pageRows(1)
		return EventResult{Handled: true, Invalidate: InvalidateLayout | InvalidatePaint}
	case tea.KeyLeft:
		g.col = 0
		return EventResult{Handled: true, Invalidate: InvalidatePaint}
	case tea.KeyRight:
		if g.row < len(g.rows) {
			g.col = 1
		}
		return EventResult{Handled: true, Invalidate: InvalidatePaint}
	case tea.KeyEnter:
		g.activate()
		return EventResult{Handled: true, Invalidate: InvalidateLayout | InvalidatePaint}
	case tea.KeyBackspace, tea.KeyDelete:
		if g.row < len(g.rows) {
			g.removeRow(g.row)
			return EventResult{Handled: true, Invalidate: InvalidateLayout | InvalidatePaint}
		}
		return EventResult{}
	}
	if key.Text == "" || key.Mod.Contains(tea.ModCtrl) || key.Mod.Contains(tea.ModAlt) {
		return EventResult{}
	}
	// Typing replaces the focused cell, like typing into a selected input.
	// On the add row it starts a new pair.
	if g.row >= len(g.rows) {
		g.appendRow()
	}
	g.startEdit(g.row, g.col, true)
	res := g.editKey(ctx, evt)
	res.Invalidate |= InvalidateLayout
	return res
}

// editKey forwards a key to the open cell editor and mirrors the result back
// into the row, so the caret keeps blinking while the user types.
func (g *KeyValueGrid) editKey(ctx EventContext, evt Event) EventResult {
	ed := g.ActiveEditor()
	if ed == nil {
		return EventResult{}
	}
	res := ed.Handle(ChildEventContext(ctx, ed.Bounds()), evt)
	g.writeCell()
	if !res.Handled {
		return res
	}
	res.Invalidate |= InvalidatePaint
	return res
}

// stop numbers the focused Tab stop. Stops run in reading order: every cell,
// then the add row.
func (g *KeyValueGrid) stop() int {
	if g.row >= len(g.rows) {
		return 2 * len(g.rows)
	}
	return 2*g.row + g.col
}

// tab moves to the next or previous cell and selects its text, the way Tab
// enters a text input. It reports unhandled at either end, so the form moves
// focus to the neighbouring field.
func (g *KeyValueGrid) tab(forward bool) EventResult {
	next := g.stop() + 1
	if !forward {
		next = g.stop() - 1
	}
	if next < 0 || next > 2*len(g.rows) {
		return EventResult{}
	}
	g.focusStop(next)
	return EventResult{Handled: true, Invalidate: InvalidateLayout | InvalidatePaint}
}

// focusStop commits the open cell and focuses one Tab stop.
func (g *KeyValueGrid) focusStop(stop int) {
	g.moveTo(stop / 2)
	col := stop % 2
	g.col = col
	if g.row < len(g.rows) {
		g.startEdit(g.row, col, false)
		g.editor(col).Edit().SelectAll()
	}
	g.reveal()
}

// moveVertical moves one row up or down, keeping the column and an open edit.
// It reports unhandled past either end, so the form moves focus.
func (g *KeyValueGrid) moveVertical(delta int) EventResult {
	next := g.row + delta
	if next < 0 || next > g.maxRow() {
		return EventResult{}
	}
	editing := g.editing
	g.moveTo(next)
	if editing && g.row < len(g.rows) {
		g.startEdit(g.row, g.col, false)
	}
	g.reveal()
	return EventResult{Handled: true, Invalidate: InvalidateLayout | InvalidatePaint}
}

// moveTo commits the open cell and moves focus to row. An empty row that loses
// focus is removed. It returns the focused row after that removal.
func (g *KeyValueGrid) moveTo(row int) int {
	g.closeCell()
	if row != g.row && g.pruneRow(g.row) && row > g.row {
		row--
	}
	g.row = g.clampRow(row)
	if g.row >= len(g.rows) {
		g.col = 0
	}
	return g.row
}

// pruneRow removes row idx when both of its cells are empty.
func (g *KeyValueGrid) pruneRow(idx int) bool {
	if g.readOnly || idx < 0 || idx >= len(g.rows) || g.rows[idx] != (KeyValuePair{}) {
		return false
	}
	g.rows = append(g.rows[:idx:idx], g.rows[idx+1:]...)
	g.measureColumns()
	g.emit()
	return true
}

// activate drives the row under focus: the add row appends a pair and opens
// its name cell; a data row opens the focused cell.
func (g *KeyValueGrid) activate() {
	if g.row >= len(g.rows) {
		g.appendRow()
		g.startEdit(g.row, 0, false)
	} else {
		g.startEdit(g.row, g.col, false)
	}
	g.reveal()
}

// appendRow adds an empty pair and focuses its name cell.
func (g *KeyValueGrid) appendRow() {
	g.closeCell()
	g.rows = append(g.rows, KeyValuePair{})
	g.row, g.col = len(g.rows)-1, 0
	g.emit()
}

func (g *KeyValueGrid) handleClick(ctx EventContext, evt Event) EventResult {
	x, w := ctx.LocalX, g.Bounds().W
	idx := g.rowAt(ctx.LocalY)
	if idx < 0 {
		// The caption row: the click only focuses the table.
		return EventResult{Handled: true, Invalidate: InvalidatePaint}
	}
	if g.readOnly {
		g.row = idx
		return EventResult{Handled: true, Invalidate: InvalidatePaint}
	}
	if idx < len(g.rows) && x >= w-keyValueGutter {
		g.closeCell()
		g.removeRow(idx)
		return EventResult{Handled: true, Invalidate: InvalidateLayout | InvalidatePaint}
	}
	if idx >= len(g.rows) {
		g.moveTo(idx)
		g.activate()
		return EventResult{Handled: true, Invalidate: InvalidateLayout | InvalidatePaint}
	}
	col := 0
	if x >= g.nameWidth(w) {
		col = 1
	}
	if !g.editing || idx != g.row || col != g.col {
		g.moveTo(idx)
		g.col = col
		g.startEdit(g.row, col, false)
		g.reveal()
	}
	// The click itself places the caret, or starts a drag selection.
	res := g.forwardEditor(ctx, g.editor(g.col), evt)
	res.Invalidate |= InvalidateLayout
	return res
}

// startEdit opens a cell, optionally clearing it so the first rune replaces
// the previous content. A stored value always opens empty: the shell never
// holds it, so any text typed replaces it.
func (g *KeyValueGrid) startEdit(row, col int, replace bool) {
	if g.readOnly || row >= len(g.rows) {
		return
	}
	g.row, g.col, g.editing = row, col, true
	ed := g.editor(col)
	text := g.rows[row].Key
	if col == 1 {
		text = g.rows[row].Value
	}
	g.editOrigin = text
	placeholder := keyValueValueHint
	if col == 1 && g.isStored(text) {
		text, placeholder = "", keyValueStoredHint
	}
	if col == 1 {
		ed.SetPlaceholder(placeholder)
	}
	if replace {
		text = ""
	}
	ed.SetValue(text)
	ed.Edit().SetCursor(ed.Edit().Len(), false)
	g.reveal()
}

// writeCell copies the open editor into its row and leaves the editor open so
// the caret survives the keystroke. An empty edit of a stored value keeps it.
// Renaming a row whose value is stored drops that value: it belongs to the
// old name and must be entered again.
func (g *KeyValueGrid) writeCell() {
	if !g.editing || g.row >= len(g.rows) {
		return
	}
	text := g.editor(g.col).Value()
	row := &g.rows[g.row]
	before := *row
	if g.col == 0 {
		row.Key = text
		if g.isStored(row.Value) && text != g.editOrigin {
			row.Value = ""
		}
	} else {
		row.Value = text
		if text == "" && g.isStored(g.editOrigin) {
			row.Value = g.editOrigin
		}
	}
	if *row != before {
		g.emit()
	}
}

// closeCell writes the open editor back and leaves edit mode.
func (g *KeyValueGrid) closeCell() {
	if !g.editing {
		return
	}
	g.writeCell()
	g.editing = false
	g.measureColumns()
}

// cancelCell restores the cell's text from before the edit and leaves edit
// mode.
func (g *KeyValueGrid) cancelCell() {
	if !g.editing || g.row >= len(g.rows) {
		g.editing = false
		return
	}
	g.editor(g.col).SetValue(g.editOrigin)
	g.writeCell()
	g.editing = false
	g.measureColumns()
}

// BlurCell ends an in-progress cell edit without losing the typed text, so a
// field that lost focus never keeps a caret or holds unwritten rows. An empty
// focused row is removed.
func (g *KeyValueGrid) BlurCell() {
	g.closeCell()
	g.pruneRow(g.row)
	g.row = g.clampRow(g.row)
	g.hover = -1
	g.reveal()
}

// Enter positions focus when the table gains it from a neighbouring field:
// forward entry starts at the first cell, backward entry at the last stop.
// Entry by Tab selects the cell's text like Tab into a text input.
func (g *KeyValueGrid) Enter(forward, tab bool) {
	g.closeCell()
	g.col = 0
	if forward {
		g.row = 0
	} else {
		g.row = g.maxRow()
	}
	if g.readOnly {
		g.reveal()
		return
	}
	if tab {
		g.focusStop(g.stop())
		return
	}
	g.reveal()
}

// advance steps to the next cell in reading order: Value on the same row, then
// the Name cell of the next row, then the add row.
func (g *KeyValueGrid) advance() {
	if g.col == 0 && g.row < len(g.rows) {
		g.startEdit(g.row, 1, false)
		return
	}
	g.moveTo(g.row + 1)
	g.col = 0
	if g.row < len(g.rows) {
		g.startEdit(g.row, 0, false)
	}
	g.reveal()
}

// pageRows moves the focus by a viewport, matching ui.Table's paging.
func (g *KeyValueGrid) pageRows(delta int) {
	step := max(1, g.scroll.Viewport()-1)
	g.moveTo(g.clampRow(g.row + delta*step))
	g.reveal()
}

// removeRow drops a row and keeps focus on a neighbour.
func (g *KeyValueGrid) removeRow(idx int) {
	if idx < 0 || idx >= len(g.rows) {
		return
	}
	if idx == g.row {
		g.editing = false
	}
	g.rows = append(g.rows[:idx:idx], g.rows[idx+1:]...)
	if idx < g.row {
		g.row--
	}
	g.row = g.clampRow(g.row)
	g.hover = -1
	g.measureColumns()
	g.reveal()
	g.emit()
}

// paste puts clipboard text into the table. Several lines become rows in the
// shared "Name: value" format. One "Name: value" line pasted into an empty
// row fills both cells. Other text goes into the focused cell.
func (g *KeyValueGrid) paste(text string) {
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	if line := strings.TrimSpace(text); !strings.Contains(line, "\n") {
		empty := g.row >= len(g.rows) || g.rows[g.row] == (KeyValuePair{})
		if name, value, ok := strings.Cut(line, ":"); ok && g.col == 0 && empty && strings.TrimSpace(name) != "" {
			g.insertRows([]KeyValuePair{{Key: strings.TrimSpace(name), Value: strings.TrimSpace(value)}})
			return
		}
		if g.row >= len(g.rows) {
			g.appendRow()
		}
		if !g.editing {
			g.startEdit(g.row, g.col, false)
		}
		g.editor(g.col).PasteText(line)
		g.writeCell()
		return
	}
	if rows := ParseKeyValueLines(text); len(rows) > 0 {
		g.insertRows(rows)
	}
}

// insertRows places pasted rows at the focused row, replacing it when it is
// empty, and focuses the last of them.
func (g *KeyValueGrid) insertRows(rows []KeyValuePair) {
	g.closeCell()
	at := min(g.row, len(g.rows))
	if at < len(g.rows) && g.rows[at] == (KeyValuePair{}) {
		g.rows = append(g.rows[:at:at], g.rows[at+1:]...)
	} else if at < len(g.rows) {
		at++
	}
	next := append(append(append([]KeyValuePair(nil), g.rows[:at]...), rows...), g.rows[at:]...)
	g.rows = next
	g.row, g.col = at+len(rows)-1, 0
	g.measureColumns()
	g.reveal()
	g.emit()
}

func (g *KeyValueGrid) emit() {
	if g.changed != nil {
		g.changed()
	}
}

func (g *KeyValueGrid) Semantics() Semantics {
	return Semantics{Role: RoleList, Label: g.label, Description: g.detail, Value: g.Value()}
}

// ParseKeyValueLines splits the "Name: value" line protocol into rows. A line
// without a colon becomes a row with an empty value so the mistake stays
// visible and fixable in the table.
func ParseKeyValueLines(text string) []KeyValuePair {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	var rows []KeyValuePair
	for line := range strings.SplitSeq(text, "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "" {
			continue
		}
		key, value, _ := strings.Cut(line, ":")
		rows = append(rows, KeyValuePair{Key: strings.TrimSpace(key), Value: strings.TrimSpace(value)})
	}
	return rows
}

// FormatKeyValueLines renders rows back to the "Name: value" line protocol.
// Fully empty rows are dropped, so an abandoned row never reaches the stored
// set. A value without a name stays as ": value", so validation can name the
// mistake instead of the value silently vanishing.
func FormatKeyValueLines(rows []KeyValuePair) string {
	if len(rows) == 0 {
		return ""
	}
	var b strings.Builder
	for _, row := range rows {
		key, value := strings.TrimSpace(row.Key), strings.TrimSpace(row.Value)
		if key == "" && value == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(key)
		if value != "" {
			b.WriteString(": ")
			b.WriteString(value)
		}
	}
	return b.String()
}
