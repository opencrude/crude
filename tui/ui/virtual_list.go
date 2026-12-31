package ui

import (
	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
)

// VirtItem is a variable-height list item.
type VirtItem struct {
	ID       string
	Height   int // rows; min 1
	Label    string
	Detail   string
	Icon     string
	Command  bool // an action or disclosure, not a batch target
	Disabled bool // painted but never selected or activated
	Payload  any
	marked   bool
}

// Marked reports the explicit check on the copy passed to a RowPainter.
func (item VirtItem) Marked() bool { return item.marked }

// RowPainter paints one visible screen row of an item.
// localRow is 0-based within the item (0 = first row of the item).
// Multi-height items receive one call per visible continuation row.
type RowPainter func(buf *surface.CellBuffer, x, y, width int, item VirtItem, localRow int, state ControlState, ctx PaintContext, tokens *TokenSet)

// VirtualList is a variable-height selectable list with shared Selection + Scroll.
// Height is measured in rows; scroll offset is in rows (not item indices).
type VirtualList struct {
	Base
	compact                bool
	inset                  int // SetInset
	checksInside           bool
	items                  []VirtItem
	marks                  RowMarks
	context                string
	markable               int
	sel                    *SelectionModel
	scroll                 *ScrollModel // content = total rows
	tokens                 *TokenSet
	activate               string
	hoverIdx               int
	rowPainter             RowPainter
	ready                  func(VirtItem) bool // nil: every item has its content (SetAheadReady)
	bottomPadding          int                 // trailing blank content rows
	bottomGravity          bool
	pointerPolicy          PointerPolicy
	noTextSelection        bool
	selectionAnchorsScroll bool          // when true, selection changes reveal rows (launcher/FIF)
	revealSelection        bool          // selection made before viewport geometry was available
	opaqueRowFill          bool          // ListRowColors pre-fill; chat turns this off
	round                  SemanticColor // the surface around filled rows with round ends
	roundSet               bool
	// prefix[i] = starting row of item i; prefix[len] = total rows
	prefix            []int
	structureRevision uint64
}

// NewVirtualList creates a variable-height list.
func NewVirtualList(id ComponentID, tokens *TokenSet) *VirtualList {
	return &VirtualList{
		Base:                   NewBase(id),
		sel:                    NewSelectionModel(false),
		scroll:                 NewScrollModel(),
		tokens:                 tokens,
		activate:               "virtlist.activate",
		hoverIdx:               -1,
		selectionAnchorsScroll: true,
		opaqueRowFill:          true,
	}
}

// SetInset keeps cols columns free on both sides of the rows' content. The fill
// of a row still uses the whole width (List.SetInset).
func (v *VirtualList) SetInset(cols int) { v.inset = cols }

// SetChecksInside keeps a blank column before the row checks, for rows that
// reach the edge of their panel (RowGutters.Inside).
func (v *VirtualList) SetChecksInside(on bool) { v.checksInside = on }

// RowMark is the check that takes the place of a row's icon while rows are
// checked, so that no name moves. Without an icon font, and in a list whose rows
// do not reach the edge, the checks have a column of their own.
func (v *VirtualList) RowMark(row VirtItem) (mark string, ink SemanticColor, ok bool) {
	if !v.checksInPlace() || row.Disabled || row.Command || row.ID == "" {
		return "", ColorFg, false
	}
	if row.marked {
		return ChoiceMark(v.tokens, true, true), ColorAccent2, true
	}
	return ChoiceMark(v.tokens, true, false), ColorMuted, true
}

func (v *VirtualList) checksInPlace() bool {
	return v.checksInside && v.context != "" && v.tokens.NerdFont() && v.marks.Count() > 0
}

func (v *VirtualList) rowWidth() int { return max(0, v.Bounds().W-2*v.inset) }

// SetTokens updates theme tokens.
func (v *VirtualList) SetTokens(ts *TokenSet) { v.tokens = ts }

// SetItems replaces items and rebuilds the height index.
// When stick-to-bottom is armed, the viewport stays pinned after the rebuild.
func (v *VirtualList) SetItems(items []VirtItem) {
	v.items = items
	v.markable = -1
	v.marks.Retain(len(items), v.rowID)
	v.rebuildPrefix()
	v.sel.SetCount(len(items))
	if i := v.sel.Index(); i < 0 || i >= len(items) || items[i].Disabled {
		v.selectFrom(0, 1)
		v.revealSelection = v.selectionAnchorsScroll
	}
	v.applyScrollAfterContentChange()
}

func (v *VirtualList) UpdateItem(index int, item VirtItem) bool {
	if index < 0 || index >= len(v.items) {
		return false
	}
	oldKey := v.rowID(index)
	oldHeight := max(1, v.items[index].Height)
	v.items[index] = item
	if oldKey != v.rowID(index) {
		v.markable = -1
		v.marks.Retain(len(v.items), v.rowID)
	}
	if item.Disabled && v.sel.Index() == index {
		v.selectFrom(index, 1)
		v.revealSelection = v.selectionAnchorsScroll
	}
	if max(1, item.Height) != oldHeight {
		v.rebuildPrefix()
		v.applyScrollAfterContentChange()
	}
	return true
}

// Items returns borrowed item storage. Publish ID/height changes with SetItems
// or UpdateItem so the height index and scroll metrics remain synchronized.
func (v *VirtualList) Items() []VirtItem { return v.items }

// SetActivateAction sets the action ID emitted on activation.
func (v *VirtualList) SetActivateAction(id string) { v.activate = id }

// SetRowPainter replaces the default item label painting with a custom delegate.
// Hit testing, selection, scrolling, and empty-state handling remain shared.
// The painter is invoked once per visible row of each item (including continuation rows).
func (v *VirtualList) SetRowPainter(fn RowPainter) { v.rowPainter = fn }

// SetPointerPolicy configures Host pointer routing for paint-only lists whose
// parent owns text selection, wheel policy, or other pointer semantics.
func (v *VirtualList) SetPointerPolicy(p PointerPolicy) { v.pointerPolicy = p }

// SetSelectionAnchorsScroll controls whether explicit selection changes reveal
// the selected item. Passive content/layout refreshes preserve wheel reading.
// Paint-only consumers such as shellchat set false because the parent owns
// scroll/selection semantics.
func (v *VirtualList) SetSelectionAnchorsScroll(anchor bool) {
	v.selectionAnchorsScroll = anchor
	if anchor {
		v.ensureSelectedVisible()
	}
}

// SelectionAnchorsScroll reports whether selection anchors scroll position.
func (v *VirtualList) SelectionAnchorsScroll() bool { return v.selectionAnchorsScroll }

// EnsureSelectedVisible scrolls the viewport minimally so the selected item is
// fully visible. Non-anchoring consumers (SelectionAnchorsScroll=false) call
// this explicitly on keyboard-driven selection moves so wheel scrolling is
// never re-anchored by per-frame Layout passes.
func (v *VirtualList) EnsureSelectedVisible() { v.ensureSelectedVisible() }

// PointerPolicy implements PointerPolicyProvider.
func (v *VirtualList) PointerPolicy() PointerPolicy { return v.pointerPolicy }

// SetBottomPadding adds trailing blank content rows (item count extension).
// This is NOT chat gravity; see SetBottomGravity.
func (v *VirtualList) SetBottomPadding(n int) {
	if n < 0 {
		n = 0
	}
	v.bottomPadding = n
	v.rebuildPrefix()
}

// SetBottomGravity anchors items to the BOTTOM of the viewport when content is
// shorter than the viewport. It is off by default; consumers that opt in must
// keep any parallel pointer geometry synchronized.
func (v *VirtualList) SetBottomGravity(gravity bool) { v.bottomGravity = gravity }

// SetOpaqueRowFill controls whether each row is pre-filled with ListRowColors.
// Chat disables this so PadLR columns keep the shell background instead of
// stacking PopupBg/Selection strips beside every message.
func (v *VirtualList) SetOpaqueRowFill(fill bool) { v.opaqueRowFill = fill }

// SetRoundRows gives the filled rows round ends on a surface, where their first
// and last cells are blank.
func (v *VirtualList) SetRoundRows(surface SemanticColor) { v.round, v.roundSet = surface, true }

// BottomPadding returns trailing blank rows.
func (v *VirtualList) BottomPadding() int { return v.bottomPadding }

// StickToBottom scrolls to the end and arms auto-scroll.
func (v *VirtualList) StickToBottom() { v.scroll.StickToBottom() }

// ApplyAutoScroll pins to bottom when auto-scroll is armed / near bottom.
func (v *VirtualList) ApplyAutoScroll() { v.scroll.ApplyAutoScroll() }

// SelectIndex selects idx and ensures its rows are visible.
func (v *VirtualList) SelectIndex(idx int) bool {
	if idx < 0 || idx >= len(v.items) || v.items[idx].Disabled {
		return false
	}
	if !v.sel.SetIndex(idx) {
		return false
	}
	if v.selectionAnchorsScroll {
		v.ensureSelectedVisible()
	}
	return true
}

// SelectedIndex returns the selection.
func (v *VirtualList) SelectedIndex() int { return v.sel.Index() }

// Selected returns the selected item.
func (v *VirtualList) Selected() (VirtItem, bool) {
	i := v.sel.Index()
	if i < 0 || i >= len(v.items) {
		return VirtItem{}, false
	}
	return v.items[i], true
}

// Selection returns the selection model.
func (v *VirtualList) Selection() *SelectionModel { return v.sel }

// Scroll returns the scroll model (row-based).
func (v *VirtualList) Scroll() *ScrollModel { return v.scroll }

// selectFrom skips noninteractive rows without creating a second cursor owner.
func (v *VirtualList) selectFrom(index, direction int) {
	for i := index; i >= 0 && i < len(v.items); i += direction {
		if !v.items[i].Disabled {
			v.sel.SetIndex(i)
			return
		}
	}
	// At a boundary keep the current selectable item; otherwise find one in
	// the opposite direction (or clear a list containing only status rows).
	if i := v.sel.Index(); i >= 0 && i < len(v.items) && !v.items[i].Disabled {
		return
	}
	for i := index - direction; i >= 0 && i < len(v.items); i -= direction {
		if !v.items[i].Disabled {
			v.sel.SetIndex(i)
			return
		}
	}
	v.sel.ClearSelection()
}

func (v *VirtualList) rebuildPrefix() {
	v.structureRevision++
	if cap(v.prefix) < len(v.items)+1 {
		v.prefix = make([]int, len(v.items)+1)
	} else {
		v.prefix = v.prefix[:len(v.items)+1]
	}
	total := 0
	for i, it := range v.items {
		v.prefix[i] = total
		h := max(it.Height, 1)
		total += h
	}
	v.prefix[len(v.items)] = total
	v.scroll.SetContent(total + v.bottomPadding)
}

func (v *VirtualList) StructureRevision() uint64 { return v.structureRevision }

// ItemIndexAtRow returns the item index containing absRow, or -1 for padding/empty.
func (v *VirtualList) ItemIndexAtRow(absRow int) int {
	return v.itemAtRow(absRow)
}

// ItemStartRow returns the content-row origin used by painting and hit testing.
// Invalid indices have no content row.
func (v *VirtualList) ItemStartRow(index int) int {
	if index < 0 || index >= len(v.items) {
		return -1
	}
	return v.prefix[index]
}

func (v *VirtualList) ItemAtViewportRow(row int) (VirtItem, bool) {
	absRow, ok := v.ContentRowAt(row)
	if !ok {
		return VirtItem{}, false
	}
	idx := v.itemAtRow(absRow)
	if idx < 0 || idx >= len(v.items) {
		return VirtItem{}, false
	}
	return v.items[idx], true
}

// ContentRowAt maps a viewport row to the same content row used by Paint.
// Blank rows outside the list's items are not content.
func (v *VirtualList) ContentRowAt(row int) (int, bool) {
	abs := v.firstViewportRow() + row
	if row < 0 || row >= v.scroll.Viewport() || abs < 0 || abs >= v.scroll.Content()-v.bottomPadding {
		return -1, false
	}
	return abs, true
}

// RowAnchor is the first row of the selected item.
func (v *VirtualList) RowAnchor() (Rect, bool) {
	index := v.sel.Index()
	for row := range v.Bounds().H {
		if at, ok := v.ContentRowAt(row); ok && index >= 0 && v.itemAtRow(at) == index {
			return Rect{X: v.inset + 1, Y: row, W: 1, H: 1}, true
		}
	}
	return Rect{}, false
}

func (v *VirtualList) firstViewportRow() int {
	offset := v.scroll.Offset()
	if v.bottomGravity && offset == 0 {
		// Chat anchors short content above the composer. Documents do not.
		return min(0, v.scroll.Content()-v.scroll.Viewport())
	}
	return offset
}

func (v *VirtualList) itemAtRow(row int) int {
	// binary search prefix; rows past last item (bottom padding) return -1
	lo, hi := 0, len(v.items)-1
	for lo <= hi {
		mid := (lo + hi) / 2
		start := v.prefix[mid]
		end := v.prefix[mid+1]
		if row < start {
			hi = mid - 1
		} else if row >= end {
			lo = mid + 1
		} else {
			return mid
		}
	}
	return -1
}

func (v *VirtualList) ensureSelectedVisible() {
	if v.scroll.Viewport() == 0 {
		v.revealSelection = true
		return
	}
	v.revealSelection = false
	i := v.sel.Index()
	if i < 0 || i >= len(v.items) {
		return
	}
	start := v.prefix[i]
	end := v.prefix[i+1]
	off := v.scroll.Offset()
	vh := v.scroll.Viewport()
	if start < off {
		v.scroll.ScrollTo(start)
	} else if end > off+vh {
		v.scroll.ScrollTo(end - vh)
	}
}

func (v *VirtualList) applyScrollAfterContentChange() {
	if v.scroll.AutoScroll() {
		v.scroll.StickToBottom()
		return
	}
	if v.selectionAnchorsScroll && v.revealSelection {
		v.ensureSelectedVisible()
		return
	}
	v.scroll.Clamp()
}

func (v *VirtualList) Measure(_ LayoutContext, cs Constraints) Size {
	return cs.ClampSize(Size{W: cs.MaxW, H: cs.MaxH})
}

// Layout resizes the viewport and applies the list's scroll anchor.
func (v *VirtualList) Layout(ctx LayoutContext, r Rect) {
	// A narrow keyboard grid gets a row menu column; a finger long-presses
	// a row for its menu instead.
	v.compact = ctx.Compact && !ctx.Touch
	v.SetBounds(r)
	v.scroll.SetViewport(r.H)
	if v.selectionAnchorsScroll && v.revealSelection {
		v.ensureSelectedVisible()
	} else if v.scroll.AutoScroll() {
		v.scroll.StickToBottom()
	} else {
		v.scroll.Clamp()
	}
}

func (v *VirtualList) Paint(buf *surface.CellBuffer, originX, originY int, ctx PaintContext) {
	v.paintRows(buf, originX, originY, ctx, v.hoverIdx)
}

// PaintWithHover uses the enclosing control's hit test for multi-line rows.
func (v *VirtualList) PaintWithHover(buf *surface.CellBuffer, originX, originY int, ctx PaintContext, y int) {
	hover := -1
	if ctx.Hovered {
		if absolute, ok := v.ContentRowAt(y); ok {
			hover = v.itemAtRow(absolute)
		}
	}
	v.paintRows(buf, originX, originY, ctx, hover)
}

func (v *VirtualList) paintRows(buf *surface.CellBuffer, originX, originY int, ctx PaintContext, hover int) {
	r := v.Bounds()
	if r.Empty() || len(v.items) == 0 {
		return
	}
	if v.roundSet {
		defer roundRows(buf, Rect{X: originX + r.X, Y: originY + r.Y, W: r.W, H: r.H}, nil, v.tokens.Color(v.round), v.tokens)
	}
	if v.inset > 0 {
		defer roundRows(buf, Rect{X: originX + r.X, Y: originY + r.Y, W: r.W, H: r.H}, v.scroll, v.tokens.Color(ColorPopupBg), v.tokens)
	}
	vh := v.scroll.Viewport()
	first := v.firstViewportRow()
	for row := range vh {
		absRow := first + row
		idx := v.itemAtRow(absRow)
		y := originY + r.Y + row
		x := originX + r.X
		if idx < 0 {
			continue
		}
		itemStart := v.prefix[idx]
		localRow := absRow - itemStart
		item := v.items[idx]
		item.marked = v.marks.Has(item.ID)
		st := StateDefault
		if item.Disabled {
			st = StateDisabled
		} else if idx == v.sel.Index() {
			if ctx.Focused {
				st = StateFocused
			} else {
				st = StateSelected
			}
		} else if item.marked {
			st = StateSelected
		} else if idx == hover {
			st = StateHovered
		}
		fg, bg := cell.NoColor, cell.NoColor
		muted := cell.NoColor
		if v.tokens != nil {
			fg, bg = v.tokens.ListRowColors(st)
			fg, muted = v.tokens.MenuInk(st, fg)
		}
		if v.opaqueRowFill && !bg.IsDefault() {
			FillRect(buf, 0, 0, Rect{X: x, Y: y, W: r.W, H: 1}, cell.BlankCell(bg))
		}
		var g RowGutters
		if v.context != "" && v.rowID(idx) != "" {
			g = v.RowGutters()
		}
		x += v.inset
		rowW := v.rowWidth()
		width := rowW - g.Left - g.Right
		if v.rowPainter != nil {
			v.rowPainter(buf, x+g.Left, y, width, item, localRow, st, ctx, v.tokens)
		}
		if g.Left+g.Right > 0 {
			// A custom painter owns the fill, including hover and continuation lines.
			if v.rowPainter != nil && !v.opaqueRowFill {
				bg = buf.Get(x+g.Left, y).BG
				FillRect(buf, x, y, Rect{W: g.Left, H: 1}, cell.BlankCell(bg))
				FillRect(buf, x, y, Rect{X: rowW - g.Right, W: g.Right, H: 1}, cell.BlankCell(bg))
			}
			if localRow == 0 {
				g.Paint(buf, v.tokens, x, y, rowW, item.marked, idx == menuRow(ctx, v.sel.Index(), hover), bg)
			}
		}
		if v.rowPainter != nil {
			continue
		}
		x += g.Left
		// Default paint: label on first row only; continuation rows keep selection bg.
		if localRow != 0 {
			continue
		}
		prefix := ""
		if item.Icon != "" {
			prefix = item.Icon + iconGap(v.tokens)
		}
		attr := cell.Attrs(0)
		if idx == v.sel.Index() {
			attr = cell.AttrBold
		}
		if prefix != "" {
			buf.WriteString(x, y, prefix, fg, bg, attr)
		}
		paintMenuDetail(buf, x+rendering.VisibleWidth(prefix), y, width-rendering.VisibleWidth(prefix), item.Label, item.Detail, fg, muted, bg, attr)
	}
}

// RowGutters exposes the painter's exact insets to custom hit tests.
func (v *VirtualList) RowGutters() RowGutters {
	if v.context == "" {
		return RowGutters{}
	}
	g := ResourceGutters(v.tokens, v.rowWidth(), true, &v.marks, v.compact)
	if v.checksInPlace() {
		g.Left = 0
	}
	if v.checksInside {
		return g.Inside()
	}
	return g
}

// SetRowActions enables group operations for stable, variable-height resources.
func (v *VirtualList) SetRowActions(action string) {
	if action != v.context {
		v.marks.Clear()
		v.context = action
		v.scroll.trailingControl = action != ""
	}
}
func (v *VirtualList) rowID(i int) string {
	if v.items[i].Disabled || v.items[i].Command {
		return ""
	}
	return v.items[i].ID
}

// HasRowActions reports that the rows have checks and a menu (SetRowActions).
func (v *VirtualList) HasRowActions() bool { return v.context != "" }

// Marks returns the explicit selection, not the browsing cursor.
func (v *VirtualList) Marks() *RowMarks { return &v.marks }

// ActionRows resolves the addressed row or its exact checked group.
func (v *VirtualList) ActionRows(id string) []VirtItem {
	return actionRows(v.items, &v.marks, id, v.rowID)
}

// SelectionItems returns touch commands for the current result set.
func (v *VirtualList) SelectionItems(id string) []ContextMenuItem {
	return v.marks.Menu(id, v.MarkAll)
}

// MarkAll checks the filtered resources, skipping headings and commands.
func (v *VirtualList) MarkAll() { v.marks.SelectAll(len(v.items), v.rowID) }

// HandleGroup lets a custom navigation owner process checks before activation.
func (v *VirtualList) HandleGroup(ctx EventContext, evt Event) (EventResult, bool) {
	at := func(y int) int {
		abs, ok := v.ContentRowAt(y)
		if !ok {
			return -1
		}
		return v.itemAtRow(abs)
	}
	g := v.RowGutters()
	ctx.LocalX -= v.inset
	return RowGroup[VirtItem]{Marks: &v.marks, Rows: v.items, Key: v.rowID, At: at, Select: v.SelectIndex, Index: v.sel.Index(), Action: v.context, Width: v.rowWidth(), Gutters: g}.Handle(ctx, evt)
}

// ExtendGroup applies Shift navigation to the current resource cursor.
func (v *VirtualList) ExtendGroup(before int) {
	if v.context != "" {
		v.marks.Extend(len(v.items), before, v.sel.Index(), v.rowID)
	}
}
func (v *VirtualList) Handle(ctx EventContext, evt Event) EventResult {
	if v.context == "" {
		return v.handleRow(ctx, evt)
	}
	if result, ok := v.HandleGroup(ctx, evt); ok {
		return result
	}
	before := v.sel.Index()
	result := v.handleRow(ctx, evt)
	if evt.IsKey() && evt.Key.Mod.Contains(tea.ModShift) && before != v.sel.Index() {
		v.ExtendGroup(before)
		result.Invalidate |= InvalidateLayout
	}
	return result
}
func (v *VirtualList) handleRow(ctx EventContext, evt Event) EventResult {
	switch evt.Kind {
	case EventKey:
		switch evt.Key.Code {
		case tea.KeyUp:
			v.sel.MoveUp()
			v.selectFrom(v.sel.Index(), -1)
			v.scroll.SetAutoScroll(false)
			if v.selectionAnchorsScroll {
				v.ensureSelectedVisible()
			}
			return EventResult{Handled: true, Invalidate: InvalidatePaint}
		case tea.KeyDown:
			v.sel.MoveDown()
			v.selectFrom(v.sel.Index(), 1)
			v.scroll.SetAutoScroll(false)
			if v.selectionAnchorsScroll {
				v.ensureSelectedVisible()
			}
			return EventResult{Handled: true, Invalidate: InvalidatePaint}
		case tea.KeyPgUp:
			v.sel.PageUp(max(1, v.scroll.Viewport()/2))
			v.selectFrom(v.sel.Index(), -1)
			v.scroll.SetAutoScroll(false)
			if v.selectionAnchorsScroll {
				v.ensureSelectedVisible()
			}
			return EventResult{Handled: true, Invalidate: InvalidatePaint}
		case tea.KeyPgDown:
			v.sel.PageDown(max(1, v.scroll.Viewport()/2))
			v.selectFrom(v.sel.Index(), 1)
			v.scroll.SetAutoScroll(false)
			if v.selectionAnchorsScroll {
				v.ensureSelectedVisible()
			}
			return EventResult{Handled: true, Invalidate: InvalidatePaint}
		case tea.KeyHome:
			v.selectFrom(0, 1)
			v.scroll.SetAutoScroll(false)
			if v.selectionAnchorsScroll {
				v.ensureSelectedVisible()
			}
			return EventResult{Handled: true, Invalidate: InvalidatePaint}
		case tea.KeyEnd:
			v.selectFrom(len(v.items)-1, -1)
			v.scroll.StickToBottom()
			return EventResult{Handled: true, Invalidate: InvalidatePaint}
		case tea.KeyEnter:
			item, ok := v.Selected()
			if !ok || item.Disabled {
				return EventResult{Handled: true}
			}
			return EventResult{
				Handled:    true,
				Action:     &Action{ID: v.activate, Payload: item},
				Invalidate: InvalidatePaint,
			}
		}
	case EventMouseWheel:
		delta := evt.WheelDelta()
		v.scroll.ScrollBy(delta)
		if delta < 0 {
			v.scroll.SetAutoScroll(false)
		} else if delta > 0 {
			_ = v.scroll.ShouldAutoScroll()
		}
		return EventResult{Handled: true, Invalidate: InvalidatePaint}
	case EventMouseClick:
		if evt.MouseClick.Button != tea.MouseLeft {
			return EventResult{}
		}
		absRow := v.scroll.Offset() + ctx.LocalY
		idx := v.itemAtRow(absRow)
		if idx >= 0 {
			if v.items[idx].Disabled {
				return EventResult{Handled: true}
			}
			v.sel.SetIndex(idx)
			v.scroll.SetAutoScroll(false)
			if v.selectionAnchorsScroll {
				v.ensureSelectedVisible()
			}
			item := v.items[idx]
			return EventResult{
				Handled:    true,
				Action:     &Action{ID: v.activate, Payload: item},
				Invalidate: InvalidatePaint | InvalidateFocus,
			}
		}
	case EventMouseMotion:
		absRow := v.scroll.Offset() + ctx.LocalY
		idx := v.itemAtRow(absRow)
		if idx != v.hoverIdx {
			v.hoverIdx = idx
			return EventResult{Handled: true, Invalidate: InvalidatePaint}
		}
		return EventResult{Handled: true}
	}
	return EventResult{}
}

// SetPointerTextSelectable controls whether a drag selects painted row text.
func (v *VirtualList) SetPointerTextSelectable(selectable bool) { v.noTextSelection = !selectable }

// PointerTextSelectable lets a drag select painted rows.
func (v *VirtualList) PointerTextSelectable(int, int) bool { return !v.noTextSelection }

func (v *VirtualList) Semantics() Semantics {
	item, _ := v.Selected()
	return Semantics{Role: RoleList, Label: string(v.ID()), Value: item.Label}
}
