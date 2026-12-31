package ui

import (
	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
)

// TableColumnAlign selects cell text alignment within a column.
type TableColumnAlign uint8

const (
	TableAlignLeft TableColumnAlign = iota
	TableAlignCenter
	TableAlignRight
)

// TableColumn fits its heading and values. A positive Width reserves a
// specific span, for example for a control. Spare space follows the data.
type TableColumn struct {
	ID    string
	Label string
	Width int
	Align TableColumnAlign
}

// TableCell is one cell value.
type TableCell struct {
	Text  string
	Short string        // used in all rows when the texts of the table do not fit
	Role  SemanticColor // default ColorFg when zero
	Attr  cell.Attrs
	Icon  string // stands before the text; the column keeps its place in every row
}

func (c TableCell) shown(short bool) string {
	if short && c.Short != "" {
		return c.Short
	}
	return c.Text
}

// TableRow is one row of cells.
type TableRow struct {
	ID      string
	Cells   []TableCell
	Payload any
}

// Table is a columnar collection sharing Selection + Scroll models with List.
// Rows are uniform height (1); Page/Home/End and ensure-visible behavior come
// from the shared models. A sticky header row is painted above the scroll
// region when ShowHeader is enabled.
type Table struct {
	Base
	compact    bool
	cols       []TableColumn
	rows       []TableRow
	sel        *SelectionModel
	scroll     *ScrollModel
	tokens     *TokenSet
	showHeader bool
	markStyle  RowMarkStyle
	// surface is the fill the table sits on; popups keep ColorPopupBg.
	surface    SemanticColor
	surfaceSet bool
	columnGap  int
	widths     []int
	colX       []int
	natural    []int
	shortest   []int // natural, with the short texts
	short      bool  // the short texts are in use
	icons      []int // the room of the icons before the text of a column
	headings   []int
	widthGen   uint64
	hoverIdx   int
	activate   string
	context    string
	marks      RowMarks
	// phone shows the rows as a native list (table_phone.go).
	phone, phoneTwoLines bool
	wheel                WheelRest
}

// tableBleed is the part of a filled row in the padding beside the table. The
// text of the rows keeps the column of the page.
const tableBleed = 1

// NewTable creates a table (clamp navigation, not wrap).
func NewTable(id ComponentID, tokens *TokenSet) *Table {
	return &Table{
		Base:     NewBase(id),
		sel:      NewSelectionModel(false),
		scroll:   NewScrollModel(),
		tokens:   tokens,
		hoverIdx: -1, columnGap: TableMinGap,
		activate: "table.activate",
	}
}

// SetTokens updates theme tokens.
func (t *Table) SetTokens(ts *TokenSet) { t.tokens = ts }

// SetColumns replaces the column definitions.
func (t *Table) SetColumns(cols []TableColumn) {
	t.cols = append(t.cols[:0], cols...)
	t.natural = nil
	t.recomputeWidths()
}

// SetShowHeader toggles the sticky header row.
func (t *Table) SetShowHeader(show bool) {
	if t.showHeader != show {
		t.showHeader = show
		t.natural = nil
		t.recomputeWidths()
	}
}

// SetColumnGap reserves unpainted cells between columns. The default is TableMinGap.
func (t *Table) SetColumnGap(gap int) {
	t.columnGap = max(0, gap)
	t.recomputeWidths()
}

// SetRows refreshes rows without moving the reader back to an offscreen
// selection. Retain the selected identity; only a removed selection is revealed.
func (t *Table) SetRows(rows []TableRow) {
	previous, selected := t.Selected()
	t.rows = append(t.rows[:0], rows...)
	t.sel.SetCount(len(rows))
	t.marks.Retain(len(rows), t.rowID)
	t.scroll.SetContent(len(rows))
	retained := false
	if selected {
		for i, row := range t.rows {
			if row.ID == previous.ID {
				t.sel.SetIndex(i)
				retained = true
				break
			}
		}
	}
	if len(rows) > 0 && t.sel.Index() < 0 {
		t.sel.SetIndex(0)
	}
	if !retained {
		t.scroll.EnsureVisible(t.sel.Index())
	}
	t.natural = nil
	t.recomputeWidths()
}

// SelectIndex selects row idx.
func (t *Table) SelectIndex(idx int) bool {
	if !t.sel.SetIndex(idx) {
		return false
	}
	t.scroll.EnsureVisible(idx)
	return true
}

// Rows returns the rows.
func (t *Table) Rows() []TableRow { return t.rows }

// Columns returns the column definitions.
func (t *Table) Columns() []TableColumn { return t.cols }

// SelectedIndex returns the selection index.
func (t *Table) SelectedIndex() int { return t.sel.Index() }

// Selected returns the selected row and ok.
func (t *Table) Selected() (TableRow, bool) {
	i := t.sel.Index()
	if i < 0 || i >= len(t.rows) {
		return TableRow{}, false
	}
	return t.rows[i], true
}

// SetActivateAction sets the action ID emitted on activation.
func (t *Table) SetActivateAction(id string) { t.activate = id }

// SetMarkStyle sets how the collection displays an explicit selection.
func (t *Table) SetMarkStyle(style RowMarkStyle) { t.markStyle = style; t.recomputeWidths() }

// Selection returns the shared selection model.
func (t *Table) Selection() *SelectionModel { return t.sel }

// Scroll returns the shared scroll model.
func (t *Table) Scroll() *ScrollModel { return t.scroll }

// ResetResults starts a changed query at its first row. Live updates of the
// same query still use SetRows alone to retain the reader's position.
func (t *Table) ResetResults() {
	t.marks.Clear()
	t.SelectIndex(0)
	t.scroll.ScrollTo(0)
}

func (t *Table) Measure(_ LayoutContext, cs Constraints) Size {
	return cs.ClampSize(Size{W: cs.MaxW, H: cs.MaxH})
}

// Layout fits columns and sets the viewport below the optional header.
func (t *Table) Layout(ctx LayoutContext, r Rect) {
	t.compact, t.phone = ctx.Compact, ctx.Phone()
	t.SetBounds(r)
	if t.phone {
		t.layoutPhone(r)
		return
	}
	vp := r.H
	if t.showHeader && vp > 0 {
		vp--
	}
	t.scroll.SetViewport(max(1, vp))
	t.scroll.SetStep(1)
	// Layout may run during scrollbar drags and resize. Selection changes call
	// EnsureVisible at the time of the change; layout must not snap scrolling
	// back to an offscreen selected row.
	t.recomputeWidths()
}

func (t *Table) measureColumns() {
	generation := rendering.WidthProfileGeneration()
	if t.natural != nil && t.widthGen == generation {
		return
	}
	t.widthGen = generation
	t.natural = make([]int, len(t.cols))
	t.headings = make([]int, len(t.cols))
	t.icons = make([]int, len(t.cols))
	t.shortest = make([]int, len(t.cols))
	for i, col := range t.cols {
		if col.Width > 0 {
			t.natural[i], t.shortest[i], t.headings[i] = col.Width, col.Width, col.Width
			continue
		}
		heading := 1
		if t.showHeader {
			heading = max(heading, rendering.VisibleWidth(col.Label))
		}
		t.headings[i], t.natural[i] = heading, heading
		text, short := 0, 0
		for _, row := range t.rows {
			if i >= len(row.Cells) {
				continue
			}
			text = max(text, rendering.VisibleWidth(row.Cells[i].Text))
			short = max(short, rendering.VisibleWidth(row.Cells[i].shown(true)))
			if icon := row.Cells[i].Icon; icon != "" {
				t.icons[i] = max(t.icons[i], rendering.VisibleWidth(icon)+2)
			}
		}
		t.natural[i] = max(t.natural[i], t.icons[i]+text)
		t.shortest[i] = max(heading, t.icons[i]+short)
	}
}

// recomputeWidths shares one content projection between header, cells and
// hit testing. Selection and scrolling do not remeasure the rows.
func (t *Table) recomputeWidths() {
	n := len(t.cols)
	available := max(0, t.Bounds().W-t.actionWidth())
	gap := t.columnGap
	if n > 1 {
		gap = min(gap, max(0, (available-n)/(n-1)))
	}
	t.measureColumns()
	room := available - gap*max(0, n-1)
	natural := t.natural
	if t.short = sumInts(natural) > room; t.short {
		natural = t.shortest
	}
	t.widths = append(t.widths[:0], natural...)
	FitTableWidths(t.widths, t.headings, room)
	t.colX = t.colX[:0]
	x := t.gutters().Left
	for _, w := range t.widths {
		t.colX = append(t.colX, x)
		x += w + gap
	}
}

// SetSurfaceBackground selects the fill the table sits on. A table in a
// shell page uses ColorBg; the default is the popup fill.
func (t *Table) SetSurfaceBackground(role SemanticColor) { t.surface, t.surfaceSet = role, true }

func (t *Table) surfaceRole() SemanticColor {
	if t.surfaceSet {
		return t.surface
	}
	return ColorPopupBg
}

func (t *Table) Paint(buf *surface.CellBuffer, originX, originY int, ctx PaintContext) {
	r := t.Bounds()
	if r.Empty() || len(t.rows) == 0 {
		return
	}
	bg := t.color(t.surfaceRole())
	FillRect(buf, originX, originY, r, cell.BlankCell(bg))
	if t.phone {
		t.paintPhone(buf, originX, originY, bg)
		return
	}

	y := originY + r.Y
	contentY := 0
	if t.showHeader {
		t.paintHeader(buf, originX+r.X, y, bg)
		contentY = 1
	}

	off := t.scroll.Offset()
	vh := min(t.scroll.Viewport(), r.H-contentY)
	for row := range vh {
		idx := off + row
		if idx >= len(t.rows) {
			break
		}
		rowY := originY + r.Y + contentY + row
		st := StateDefault
		if idx == t.sel.Index() {
			if ctx.Focused {
				st = StateFocused
			} else {
				st = StateSelected
			}
		} else if t.marks.Has(t.rows[idx].ID) {
			st = StateSelected
		} else if idx == t.hoverIdx {
			st = StateHovered
		}
		fg, rowBG := cell.NoColor, cell.NoColor
		if t.tokens != nil {
			fg, rowBG = t.tokens.ListRowColors(st)
			if st == StateDefault {
				rowBG = bg
			}
		}
		if !rowBG.IsDefault() {
			band := Rect{X: originX + r.X, Y: rowY, W: r.W, H: 1}
			if st != StateDefault {
				band.X, band.W = band.X-tableBleed, band.W+2*tableBleed
			}
			FillRect(buf, 0, 0, band, cell.BlankCell(rowBG))
		}
		attr := cell.Attrs(0)
		if idx == t.sel.Index() && (t.tokens == nil || t.tokens.Lines()) {
			attr = cell.AttrBold // the fill says it where the terminal has colors
		}
		// Shared list ink: a focused or selected row's fill carries every
		// cell in the row's own ink, so secondary columns stay readable.
		strong := st == StateFocused || st == StateSelected
		t.paintRowCells(buf, originX+r.X, rowY, fg, rowBG, attr, t.rows[idx], strong)
		t.gutters().Paint(buf, t.tokens, originX+r.X, rowY, r.W, t.marks.Has(t.rows[idx].ID), idx == menuRow(ctx, t.sel.Index(), t.hoverIdx), rowBG)
	}
	roundRows(buf, Rect{X: originX + r.X - tableBleed, Y: originY + r.Y + contentY, W: r.W + 2*tableBleed, H: vh}, nil, bg, t.tokens)
}

func (t *Table) selectionHeader() SelectionHeader {
	if t.context == "" {
		return SelectionHeader{}
	}
	return SelectionHeader{&t.marks, len(t.rows), t.MarkAll, t.tokens}
}

// Keep the data columns at their natural widths. Use spare header space
// after the captions if the first column cannot hold both controls.
func (t *Table) selectionRect() Rect {
	if !t.showHeader || t.context == "" || t.markStyle == RowChecks || t.marks.Count() == 0 {
		return Rect{}
	}
	row := Rect{W: t.Bounds().W, H: 1}
	if len(t.cols) == 0 {
		return row
	}
	w := t.selectionHeader().width(row.W)
	first := t.colX[0] + t.widths[0]
	if len(t.cols) == 1 {
		first = row.W
	}
	label := rendering.VisibleWidth(t.cols[0].Label)
	if first >= w+1+label {
		return row
	}
	last := len(t.cols) - 1
	if end := t.colX[last] + t.widths[last]; row.W-end > w {
		return Rect{X: row.W - w, W: w, H: 1}
	}
	row.W = min(row.W, max(CheckboxWidth(t.tokens), first-label-1))
	return row
}

// paintHeader paints the column captions on the table's own fill. A filled
// band would sit directly above the first row and, in themes whose subtle
// fill equals the selection fill, read as a second selected row.
func (t *Table) paintHeader(buf *surface.CellBuffer, x, y int, bg cell.Color) {
	headFG := t.color(ColorMuted)
	header := t.selectionHeader()
	head := t.selectionRect()
	if t.markStyle == RowChecks && t.gutters().Left > 0 {
		n := t.marks.Count()
		box := RowCheckbox{W: CheckboxWidth(t.tokens), H: 1, Checked: n == len(t.rows), Mixed: n > 0 && n < len(t.rows)}
		ink := ColorMuted
		if n > 0 {
			ink = ColorAccent2
		}
		box.Paint(buf, x, y, t.tokens, bg, ink, StateDefault)
	} else {
		header.Paint(buf, x, y, head, t.tokens)
	}
	for c := range t.cols {
		col := t.cols[c]
		left, w := t.colX[c], t.widths[c]
		if c == 0 && !head.Empty() && head.X == 0 {
			left = header.width(head.W) + 1
			w = t.colX[c] + t.widths[c] - left
			if len(t.cols) == 1 {
				w = t.Bounds().W - left
			}
		}
		if w < 1 {
			continue
		}
		text := rendering.TruncateLine(col.Label, w)
		t.paintCell(buf, x+left, y, w, text, col.Align, headFG, bg, cell.AttrBold)
	}
}

func (t *Table) paintRowCells(buf *surface.CellBuffer, x, y int, fg, bg cell.Color, attr cell.Attrs, row TableRow, strong bool) {
	for c := range t.cols {
		w := t.widths[c]
		if w < 1 {
			continue
		}
		var text string
		role := ColorFg
		cattr := attr
		if c < len(row.Cells) {
			text = row.Cells[c].shown(t.short)
			if row.Cells[c].Role != ColorFg && t.tokens != nil {
				role = row.Cells[c].Role
			}
			cattr = attr | row.Cells[c].Attr
		}
		cf := fg
		if role != ColorFg && t.tokens != nil && !strong {
			cf = t.tokens.Color(role)
		}
		left := t.colX[c]
		if icon := t.icons[c]; icon > 0 && icon < w {
			if c < len(row.Cells) {
				buf.WriteString(x+left, y, row.Cells[c].Icon, cf, bg, 0)
			}
			left, w = left+icon, w-icon
		}
		t.paintCell(buf, x+left, y, w, text, t.cols[c].Align, cf, bg, cattr)
	}
}

func (t *Table) paintCell(buf *surface.CellBuffer, x, y, width int, text string, align TableColumnAlign, fg, bg cell.Color, attr cell.Attrs) {
	text = rendering.TruncateLine(text, width)
	tw := min(rendering.VisibleWidth(text), width)
	var cx int
	switch align {
	case TableAlignRight:
		cx = width - tw
	case TableAlignCenter:
		cx = (width - tw) / 2
	}
	if cx < 0 {
		cx = 0
	}
	buf.WriteString(x+cx, y, text, fg, bg, attr)
}

// Handle moves the cursor, opens and marks rows, and scrolls.
func (t *Table) Handle(ctx EventContext, evt Event) EventResult {
	if t.phone && len(t.rows) > 0 {
		if result, handled := t.handlePhone(ctx, evt); handled {
			return result
		}
	}
	if t.context != "" {
		if result, handled := t.groupEvent(ctx, evt); handled {
			return result
		}
	}
	switch evt.Kind {
	case EventKey:
		if len(t.rows) == 0 {
			return EventResult{}
		}
		before := t.sel.Index()
		switch evt.Key.Code {
		case tea.KeyUp, tea.KeyDown, tea.KeyPgUp, tea.KeyPgDown, tea.KeyHome, tea.KeyEnd:
			switch evt.Key.Code {
			case tea.KeyUp:
				t.sel.MoveUp()
			case tea.KeyDown:
				t.sel.MoveDown()
			case tea.KeyPgUp:
				t.sel.PageUp(t.scroll.Viewport())
			case tea.KeyPgDown:
				t.sel.PageDown(t.scroll.Viewport())
			case tea.KeyHome:
				t.sel.Home()
			case tea.KeyEnd:
				t.sel.End()
			}
			t.scroll.EnsureVisible(t.sel.Index())
			if t.context != "" && evt.Key.Mod.Contains(tea.ModShift) {
				t.marks.Extend(len(t.rows), before, t.sel.Index(), t.rowID)
				return EventResult{Handled: true, Invalidate: InvalidatePaint | InvalidateLayout}
			}
			return EventResult{Handled: true, Invalidate: InvalidatePaint}
		case tea.KeyEnter:
			row, ok := t.Selected()
			if !ok {
				return EventResult{Handled: true}
			}
			return EventResult{
				Handled:    true,
				Action:     &Action{ID: t.activate, Payload: row},
				Invalidate: InvalidatePaint,
			}
		}
	case EventMouseMotion:
		idx := t.rowAt(ctx.LocalY)
		if idx != t.hoverIdx {
			t.hoverIdx = idx
			return EventResult{Handled: true, Invalidate: InvalidatePaint}
		}
		return EventResult{Handled: true}
	case EventMouseClick:
		if evt.MouseClick.Button != tea.MouseLeft {
			return EventResult{}
		}
		idx := t.rowAt(ctx.LocalY)
		if idx < 0 {
			return EventResult{Handled: true}
		}
		wasSelected := t.sel.Index() == idx
		t.sel.SetIndex(idx)
		t.scroll.EnsureVisible(idx)
		row := t.rows[idx]
		if ctx.FocusedBeforePress && wasSelected {
			return EventResult{
				Handled:    true,
				Action:     &Action{ID: t.activate, Payload: row},
				Invalidate: InvalidatePaint | InvalidateFocus,
			}
		}
		return EventResult{
			Handled:    true,
			Invalidate: InvalidatePaint | InvalidateFocus,
		}
	case EventMouseWheel:
		t.scroll.ScrollBy(evt.WheelDelta())
		return EventResult{Handled: true, Invalidate: InvalidatePaint}
	}
	return EventResult{}
}

// RowAnchor is the row of the selection.
func (t *Table) RowAnchor() (Rect, bool) {
	for row := range t.Bounds().H {
		if index := t.rowAt(row); index >= 0 && index == t.sel.Index() {
			return Rect{X: 2, Y: row, W: 1, H: 1}, true
		}
	}
	return Rect{}, false
}

func (t *Table) rowAt(localY int) int {
	if localY < 0 || localY >= t.Bounds().H {
		return -1
	}
	if t.showHeader && !t.phone {
		if localY == 0 {
			return -1
		}
		localY--
	}
	idx := t.scroll.Offset() + localY/t.stride()
	if idx < 0 || idx >= len(t.rows) {
		return -1
	}
	return idx
}

// ItemAtRow finds the visible resource at a local table row, including column gaps.
func (t *Table) ItemAtRow(y int) (TableRow, bool) {
	i := t.rowAt(y)
	if i < 0 {
		return TableRow{}, false
	}
	return t.rows[i], true
}

// CellAt returns the row and column under a parent-local point. The row is
// reported even in the gaps between columns; ok is false when no column holds
// the point or the point is outside the rows.
func (t *Table) CellAt(localX, localY int) (row, col int, ok bool) {
	row = t.rowAt(localY)
	if row < 0 {
		return -1, -1, false
	}
	if t.phone {
		return row, 0, len(t.cols) > 0
	}
	for c := range t.cols {
		if t.widths[c] < 1 {
			continue
		}
		if localX >= t.colX[c] && localX < t.colX[c]+t.widths[c] {
			return row, c, true
		}
	}
	return row, -1, false
}

// CellBounds returns one visible cell's rectangle in table-local coordinates,
// whose origin is the table's own top-left corner. It reports false when the
// row is scrolled out of view, the column is empty, or the row or column does
// not exist.
func (t *Table) CellBounds(row, col int) (Rect, bool) {
	if row < 0 || row >= len(t.rows) || col < 0 || col >= len(t.cols) || t.widths[col] < 1 {
		return Rect{}, false
	}
	top := row - t.scroll.Offset()
	if top < 0 || top >= t.scroll.Viewport() {
		return Rect{}, false
	}
	if t.phone {
		return Rect{Y: top*t.stride() + 1, W: t.Bounds().W, H: 1}, true
	}
	y := top
	if t.showHeader {
		y++
	}
	return Rect{X: t.colX[col], Y: y, W: t.widths[col], H: 1}, true
}

func (t *Table) color(role SemanticColor) cell.Color {
	if t.tokens == nil {
		return cell.NoColor
	}
	return t.tokens.Color(role)
}

func (t *Table) Semantics() Semantics {
	row, _ := t.Selected()
	return Semantics{Role: RoleList, Label: string(t.ID()), Value: row.ID, Selected: t.sel.Index() >= 0}
}

// FillTableRow fills row r of a table that a screen lays out itself. The fill
// takes one column more at each side, so the text keeps the column of the page.
func FillTableRow(buf *surface.CellBuffer, r Rect, bg cell.Color) {
	FillRect(buf, 0, 0, Rect{X: r.X - tableBleed, Y: r.Y, W: r.W + 2*tableBleed, H: r.H}, cell.BlankCell(bg))
}

// RoundTableRows gives the filled rows in r the round ends of the rows of Table.
func RoundTableRows(buf *surface.CellBuffer, r Rect, behind cell.Color, tokens *TokenSet) {
	roundRows(buf, Rect{X: r.X - tableBleed, Y: r.Y, W: r.W + 2*tableBleed, H: r.H}, nil, behind, tokens)
}
