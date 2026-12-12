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

// TableColumn is one column definition for a Table. Width sizing reuses the
// Grid track rules: GridTrackFixed, GridTrackFraction, or GridTrackAuto
// (widest cell / header label).
type TableColumn struct {
	ID    string
	Label string
	Track GridTrack
	Align TableColumnAlign
}

// TableCell is one cell value.
type TableCell struct {
	Text string
	Role SemanticColor // default ColorFg when zero
	Attr cell.Attrs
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
	cols       []TableColumn
	rows       []TableRow
	sel        *SelectionModel
	scroll     *ScrollModel
	tokens     *TokenSet
	showHeader bool
	// surface is the fill the table sits on; popups keep ColorPopupBg.
	surface    SemanticColor
	surfaceSet bool
	columnGap  int
	widths     []int
	colX       []int
	natural    []int
	headings   []int
	widthGen   uint64
	hoverIdx   int
	activate   string
	context    string
	marks      RowMarks
}

// NewTable creates a table (clamp navigation, not wrap).
func NewTable(id ComponentID, tokens *TokenSet) *Table {
	return &Table{
		Base:     NewBase(id),
		sel:      NewSelectionModel(false),
		scroll:   NewScrollModel(),
		tokens:   tokens,
		hoverIdx: -1,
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

// SetColumnGap reserves unpainted cells between columns. The default is zero;
// compact settings tables opt in so truncated names cannot touch status text.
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

// Selection returns the shared selection model.
func (t *Table) Selection() *SelectionModel { return t.sel }

// Scroll returns the shared scroll model.
func (t *Table) Scroll() *ScrollModel { return t.scroll }

func (t *Table) Measure(_ LayoutContext, cs Constraints) Size {
	return cs.ClampSize(Size{W: cs.MaxW, H: cs.MaxH})
}

func (t *Table) Layout(_ LayoutContext, r Rect) {
	t.SetBounds(r)
	vp := r.H
	if t.showHeader && vp > 0 {
		vp--
	}
	t.scroll.SetViewport(max(1, vp))
	// Layout may run during scrollbar drags and resize. Selection changes call
	// EnsureVisible at the time of the change; layout must not snap scrolling
	// back to an offscreen selected row.
	t.recomputeWidths()
}

func (t *Table) measureAutoColumns() {
	generation := rendering.WidthProfileGeneration()
	if t.natural != nil && t.widthGen == generation {
		return
	}
	t.widthGen = generation
	t.natural = make([]int, len(t.cols))
	t.headings = make([]int, len(t.cols))
	for i, col := range t.cols {
		if col.Track.Kind != GridTrackAuto {
			continue
		}
		heading := 1
		if t.showHeader {
			heading = max(heading, rendering.VisibleWidth(col.Label))
		}
		t.headings[i], t.natural[i] = heading, heading
		for _, row := range t.rows {
			if i < len(row.Cells) {
				t.natural[i] = max(t.natural[i], rendering.VisibleWidth(row.Cells[i].Text))
			}
		}
	}
}

// recomputeWidths resolves column widths from GridTrack rules and the bounds.
func (t *Table) recomputeWidths() {
	availW := t.Bounds().W
	if availW <= 0 {
		availW = 80
	}
	availW -= t.actionWidth()
	n := len(t.cols)
	gap := t.columnGap
	if n > 1 {
		gap = min(gap, max(0, (availW-n)/(n-1)))
	}
	availW = max(0, availW-gap*max(0, n-1))
	t.measureAutoColumns()
	widths := append([]int(nil), t.natural...)
	colX := make([]int, n)
	fixed, auto, autoCount, totalFrac, fracCount := 0, 0, 0, 0, 0
	for i, c := range t.cols {
		switch c.Track.Kind {
		case GridTrackFixed:
			fixed += max(1, c.Track.Size)
		case GridTrackFraction:
			totalFrac += max(1, c.Track.Size)
			fracCount++
		default:
			auto += widths[i]
			autoCount++
		}
	}
	autoBudget := max(0, availW-fixed)
	if totalFrac > 0 {
		// In a mixed table, compact columns can use their natural width
		// up to their share of the row. Long metadata cannot displace
		// every flexible column at a narrow width.
		autoBudget = autoBudget * autoCount / (autoCount + fracCount)
	}
	if auto > autoBudget {
		FitTableWidths(widths, t.headings, autoBudget)
		auto = sumInts(widths)
	}
	for i, c := range t.cols {
		if c.Track.Kind == GridTrackFixed {
			widths[i] = max(1, c.Track.Size)
		}
	}
	if totalFrac > 0 {
		remain := max(0, availW-fixed-auto)
		assigned := 0
		lastFrac := -1
		for i, col := range t.cols {
			if col.Track.Kind != GridTrackFraction {
				continue
			}
			lastFrac = i
			w := remain * max(1, col.Track.Size) / totalFrac
			widths[i] = w
			assigned += w
		}
		if lastFrac >= 0 && remain-assigned > 0 {
			widths[lastFrac] += remain - assigned
		}
	}
	x := t.actionWidth() / 2
	unspent := availW
	for i := range widths {
		colX[i] = x
		widths[i] = min(widths[i], unspent)
		unspent -= widths[i]
		x += widths[i] + gap
	}
	t.widths = widths
	t.colX = colX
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

	y := originY + r.Y
	contentY := 0
	if t.showHeader {
		t.paintHeader(buf, originX+r.X, y, bg)
		t.paintMarks(buf, originX+r.X, y, t.marks.Count() == len(t.rows), true, StateDefault, bg)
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
		}
		if !rowBG.IsDefault() {
			FillRect(buf, 0, 0, Rect{X: originX + r.X, Y: rowY, W: r.W, H: 1}, cell.BlankCell(rowBG))
		}
		attr := cell.Attrs(0)
		if idx == t.sel.Index() {
			attr = cell.AttrBold
		}
		// Shared list ink: a focused or selected row's fill carries every
		// cell in the row's own ink, so secondary columns stay readable.
		strong := st == StateFocused || st == StateSelected
		t.paintRowCells(buf, originX+r.X, rowY, fg, rowBG, attr, t.rows[idx], strong)
		t.paintMarks(buf, originX+r.X, rowY, t.marks.Has(t.rows[idx].ID), false, st, rowBG)
	}
}

// paintHeader paints the column captions on the table's own fill. A filled
// band would sit directly above the first row and, in themes whose subtle
// fill equals the selection fill, read as a second selected row.
func (t *Table) paintHeader(buf *surface.CellBuffer, x, y int, bg cell.Color) {
	headFG := t.color(ColorMuted)
	for c := range t.cols {
		col := t.cols[c]
		w := t.widths[c]
		if w < 1 {
			continue
		}
		text := rendering.TruncateLine(col.Label, w)
		t.paintCell(buf, x+t.colX[c], y, w, text, col.Align, headFG, bg, cell.AttrBold)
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
			text = row.Cells[c].Text
			if row.Cells[c].Role != ColorFg && t.tokens != nil {
				role = row.Cells[c].Role
			}
			cattr = attr | row.Cells[c].Attr
		}
		cf := fg
		if role != ColorFg && t.tokens != nil && !strong {
			cf = t.tokens.Color(role)
		}
		t.paintCell(buf, x+t.colX[c], y, w, text, t.cols[c].Align, cf, bg, cattr)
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

func (t *Table) Handle(ctx EventContext, evt Event) EventResult {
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
		case tea.KeyF10:
			if row, ok := t.Selected(); ok && t.context != "" && evt.Key.Mod == tea.ModShift {
				return EventResult{Handled: true, Action: &Action{ID: t.context, Payload: row}}
			}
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
		switch evt.MouseWheel.Button {
		case tea.MouseWheelUp:
			t.scroll.ScrollBy(-3)
		case tea.MouseWheelDown:
			t.scroll.ScrollBy(3)
		}
		return EventResult{Handled: true, Invalidate: InvalidatePaint}
	}
	return EventResult{}
}

func (t *Table) rowAt(localY int) int {
	if localY < 0 || localY >= t.Bounds().H {
		return -1
	}
	if t.showHeader {
		if localY == 0 {
			return -1
		}
		localY--
	}
	idx := t.scroll.Offset() + localY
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
