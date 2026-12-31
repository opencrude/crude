package question

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
)

// answerList is the question's reading and choice surface. The shared
// VirtualList owns variable-height hit testing, selection and the only scroll
// model; the scrollbar manipulates that same model. Wrapped lines are derived
// only when their source or width changes, never during paint.
type answerList struct {
	*ui.VirtualList
	bar    *ui.ScrollbarControl
	tokens *ui.TokenSet
	// surface is the fill of rows that are not selected or hovered.
	surface  ui.SemanticColor
	items    []ui.ListItem
	width    int
	dirty    bool
	reset    bool
	offset   int
	hoverRow int
	phone    bool // the rows of a phone's card (phone.go)
}

type wrappedAnswer struct {
	source    ui.ListItem
	lines     []string
	labelRows int
	indent    int
	// A phone's row: top blank rows above the lines, in a box when it is a
	// touch target.
	phone, boxed bool
	top          int
	card         ui.CardRow
}

func newAnswerList(id ui.ComponentID, tokens *ui.TokenSet) *answerList {
	list := ui.NewVirtualList(id, tokens)
	list.SetSelectionAnchorsScroll(false)
	list.SetOpaqueRowFill(false)
	a := &answerList{VirtualList: list, tokens: tokens, surface: ui.ColorBg, width: -1, hoverRow: -1, dirty: true}
	list.SetRowPainter(a.paintRow)
	a.bar = ui.NewScrollbarControl(ui.NewID(id, "scrollbar"), list.Scroll(), tokens)
	a.bar.SetPointerTargetSize(1)
	return a
}

// SetSurfaceBackground selects the fill of idle rows and the scrollbar gutter.
func (a *answerList) SetSurfaceBackground(role ui.SemanticColor) {
	a.surface = role
	a.bar.SetSurfaceBackground(role)
}

func (a *answerList) SetTokens(tokens *ui.TokenSet) {
	a.tokens = tokens
	a.VirtualList.SetTokens(tokens)
	a.bar.SetTokens(tokens)
}

// setPhone wraps and paints the rows as a phone's card.
func (a *answerList) setPhone(on bool) { a.phone, a.dirty = on, true }

// gutter is the scrollbar's column. A phone scrolls without a scrollbar.
func (a *answerList) gutter() int {
	if a.phone {
		return 0
	}
	return 1
}

func (a *answerList) SetActivateAction(action string) {
	a.VirtualList.SetActivateAction(action)
}

func (a *answerList) Items() []ui.ListItem { return a.items }

func (a *answerList) SetItems(items []ui.ListItem) {
	selected, _ := a.Selected()
	if !a.dirty {
		a.offset = a.Scroll().Offset()
	}
	a.hoverRow = -1
	a.items = items
	a.dirty = true
	if a.width > 0 {
		// The list has a width: wrap now, so the rows are complete even when
		// the change arrives between layouts (an attachment that finished
		// storing). Rows installed without their lines paint blank.
		a.reflow(a.width)
		return
	}
	// Install the small source collection before geometry exists. Selection
	// intents must not force a whole long question to wrap at one column.
	projected := make([]ui.VirtItem, len(items))
	for index, item := range items {
		projected[index] = ui.VirtItem{ID: item.ID, Height: 1, Label: item.Label, Disabled: !item.Selectable(), Payload: wrappedAnswer{source: item}}
	}
	a.VirtualList.SetItems(projected)
	for index, item := range items {
		if item.ID == selected.ID && item.Selectable() {
			a.VirtualList.SelectIndex(index)
			break
		}
	}
}

func (a *answerList) Selected() (ui.ListItem, bool) {
	item, ok := a.VirtualList.Selected()
	if !ok {
		return ui.ListItem{}, false
	}
	row, ok := item.Payload.(wrappedAnswer)
	return row.source, ok
}

func (a *answerList) SelectIndex(index int) bool {
	return a.VirtualList.SelectIndex(index)
}

func (a *answerList) ResetViewport() { a.reset = true }

func (a *answerList) reflow(width int) {
	if !a.dirty && a.width == width {
		return
	}
	selected, _ := a.Selected()
	items := make([]ui.VirtItem, len(a.items))
	for index, item := range a.items {
		if a.phone {
			row, height := a.reflowPhone(index, item, width)
			items[index] = ui.VirtItem{ID: item.ID, Height: height, Label: item.Label, Disabled: !item.Selectable(), Payload: row}
			continue
		}
		indent := 0
		if item.Icon != "" {
			indent = min(max(0, width-1), rendering.VisibleWidth(ui.IconText(item.Icon, "")))
		}
		row := wrappedAnswer{source: item, indent: indent}
		if !item.Separator {
			row.lines = wrapAnswer(item.Label, max(1, width-indent))
			row.labelRows = len(row.lines)
			if item.Detail != "" {
				row.lines = append(row.lines, wrapAnswer(item.Detail, max(1, width-indent))...)
			}
		}
		items[index] = ui.VirtItem{ID: item.ID, Height: max(1, len(row.lines)), Label: item.Label, Disabled: !item.Selectable(), Payload: row}
	}
	a.VirtualList.SetItems(items)
	if a.dirty {
		a.Scroll().ScrollTo(a.offset)
	}
	for index, item := range a.items {
		if item.ID == selected.ID && item.Selectable() {
			a.VirtualList.SelectIndex(index)
			break
		}
	}
	a.width, a.dirty = width, false
}

// Split logical lines before wrapping; WordWrap measures terminal columns,
// whereas line breaks are source structure. Display sanitation never mutates
// the original question, option, or submitted answer.
func wrapAnswer(text string, width int) []string {
	text = rendering.ExpandTabs(rendering.SanitizeForTerminal(text), 4)
	var rows []string
	for line := range strings.SplitSeq(text, "\n") {
		rows = append(rows, rendering.WordWrap(line, width)...)
	}
	return rows
}

func (a *answerList) Layout(ctx ui.LayoutContext, r ui.Rect) {
	a.SetBounds(r)
	width := max(0, r.W-a.gutter())
	a.reflow(max(1, width))
	// The wrapper receives zero-origin bounds from focusGate. Both controls
	// use that same parent-local geometry and reserve a stable gutter.
	a.VirtualList.Layout(ctx, ui.Rect{W: width, H: r.H})
	a.bar.Layout(ctx, ui.Rect{X: width, W: min(a.gutter(), r.W), H: r.H})
	if a.reset {
		a.Scroll().SetAutoScroll(false)
		a.Scroll().ScrollTo(0)
		a.reset = false
	}
}

func (a *answerList) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	a.PaintWithHover(buf, ox, oy, ctx, a.hoverRow)
	a.bar.Paint(buf, ox, oy, ctx)
	if a.phone {
		a.paintMore(buf, ox, oy)
	}
}

func (a *answerList) CancelPointerCapture() { a.bar.CancelPointerCapture() }

// PointerTextSelectable selects question and choice text, never the scrollbar.
func (a *answerList) PointerTextSelectable(x, _ int) bool { return a.phone || x < a.bar.Bounds().X }

func (a *answerList) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if evt.Kind == ui.EventMouseMotion {
		a.hoverRow = ctx.LocalY
		if a.bar.Bounds().Contains(ctx.LocalX, ctx.LocalY) {
			a.hoverRow = -1
		}
	} else if evt.IsKey() || evt.Kind == ui.EventMouseWheel {
		a.hoverRow = -1
	}
	if a.bar.IsDragging() || (evt.IsMouse() && a.bar.Bounds().Contains(ctx.LocalX, ctx.LocalY)) {
		return a.bar.Handle(ui.ChildEventContext(ctx, a.bar.Bounds()), evt)
	}
	if evt.IsKey() {
		scroll := a.Scroll()
		switch evt.Key.Code {
		case tea.KeyPgUp:
			scroll.ScrollBy(-max(1, scroll.Viewport()-1))
		case tea.KeyPgDown:
			scroll.ScrollBy(max(1, scroll.Viewport()-1))
		case tea.KeyHome:
			scroll.ScrollTo(0)
		case tea.KeyEnd:
			scroll.ScrollTo(scroll.MaxOffset())
		case tea.KeySpace:
			evt = ui.KeyEvent(tea.KeyPressMsg{Code: tea.KeyEnter})
		case tea.KeyEnter:
			// Enter confirms; the screen decides whether that chooses the
			// row or, with several choices, goes to the next step.
			if row, ok := a.Selected(); ok && row.Selectable() && evt.Key.Mod == 0 {
				return ui.EventResult{Handled: true, Action: &ui.Action{ID: confirmAction, Payload: row}, Invalidate: ui.InvalidatePaint}
			}
			goto delegate
		case tea.KeyDown:
			// Follow Tab past the last row: the write-in while answering,
			// or the action bar when review hides the write-in.
			if last := a.lastSelectable(); last >= 0 && a.SelectedIndex() != last {
				goto delegate
			}
			return focusTargetResult(InputID, true)
		default:
			// Typing on a choice writes an own answer, as in the composer.
			if text := evt.Key.Text; text != "" && evt.Key.Mod&^tea.ModShift == 0 {
				return ui.EventResult{Handled: true, Action: &ui.Action{ID: writeAction, Payload: text}}
			}
			goto delegate
		}
		if evt.Key.Code != tea.KeyEnter {
			scroll.SetAutoScroll(false)
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
		}
	}
delegate:
	result := a.VirtualList.Handle(ctx, evt)
	if evt.IsKey() && (evt.Key.Code == tea.KeyUp || evt.Key.Code == tea.KeyDown) {
		a.revealSelectionStart()
	}
	if result.Action != nil {
		if item, ok := result.Action.Payload.(ui.VirtItem); ok {
			if row, ok := item.Payload.(wrappedAnswer); ok {
				result.Action.Payload = row.source
			}
		}
	}
	return result
}

func (a *answerList) lastSelectable() int {
	for index, v := range slices.Backward(a.items) {
		if v.Selectable() {
			return index
		}
	}
	return -1
}

// selectLast selects the last choice, shown from its first line.
func (a *answerList) selectLast() {
	if index := a.lastSelectable(); index >= 0 {
		a.SelectIndex(index)
		a.revealSelectionStart()
	}
}

// rowsAt returns the wrapped height of every row at the pane width the
// list will have, less its scrollbar gutter.
func (a *answerList) rowsAt(paneW int) int {
	a.reflow(max(1, paneW-a.gutter()))
	rows := 0
	for _, item := range a.VirtualList.Items() {
		rows += item.Height
	}
	return rows
}

func (a *answerList) revealSelectionStart() {
	index := a.SelectedIndex()
	if index >= 0 {
		// An option can exceed the viewport. Show its beginning, rather than
		// EnsureSelectedVisible's end alignment for a whole oversized item.
		start := a.ItemStartRow(index)
		scroll := a.Scroll()
		if start >= scroll.Offset()+scroll.Viewport() {
			// Bring the next row in at the bottom, not the top. Fit as many
			// wrapped lines as possible without hiding the start of the row.
			height := min(a.VirtualList.Items()[index].Height, scroll.Viewport())
			scroll.EnsureVisible(start + height - 1)
		} else {
			scroll.EnsureVisible(start)
		}
	}
}

func (a *answerList) paintRow(buf *surface.CellBuffer, x, y, width int, item ui.VirtItem, localRow int, state ui.ControlState, _ ui.PaintContext, tokens *ui.TokenSet) {
	row, ok := item.Payload.(wrappedAnswer)
	if !ok || tokens == nil || width <= 0 {
		return
	}
	if row.phone {
		a.paintPhoneRow(buf, x, y, width, row, item.Height, localRow, tokens)
		return
	}
	// The choice glyph records the answer. A highlight only denotes current
	// focus or a live pointer, never the old cursor behind the write-in.
	if state == ui.StateSelected {
		state = ui.StateDefault
	}
	fg, bg := tokens.Color(ui.ColorFg), tokens.Color(a.surface)
	if row.source.Selectable() && state != ui.StateDefault && state != ui.StateDisabled && (row.source.Detail == "" || localRow < row.labelRows) {
		fg, bg = tokens.ListRowColors(state)
	}
	if surface := tokens.Color(a.surface); bg.Equal(surface) {
		ui.FillRect(buf, 0, 0, ui.Rect{X: x, Y: y, W: width, H: 1}, cell.BlankCell(bg))
	} else if band := (ui.Rect{X: x - 1, Y: y, W: width + 2, H: 1}); tokens.NerdFont() && item.Height == 1 {
		// The margin beside the text has the ends of the fill, as in a table.
		ui.PaintPlace(buf, band, bg, surface, tokens)
	} else {
		ui.FillRect(buf, 0, 0, band, cell.BlankCell(bg))
	}
	if row.source.Separator {
		glyph := ui.FirstRune(tokens.Glyphs().BorderH, '─')
		buf.WriteString(x, y, strings.Repeat(string(glyph), width), tokens.Color(ui.ColorPopupDivider), bg, 0)
		return
	}
	if localRow >= len(row.lines) {
		return
	}
	attr := cell.Attrs(0)
	if row.source.Header || (localRow < row.labelRows && (row.source.Detail != "" || state == ui.StateFocused || state == ui.StateSelected)) {
		attr = cell.AttrBold
	}
	if localRow == 0 && row.indent > 0 {
		buf.WriteString(x, y, rendering.TruncateVisual(row.source.Icon, row.indent, ""), fg, bg, attr)
	}
	buf.WriteString(x+row.indent, y, rendering.TruncateVisual(row.lines[localRow], max(0, width-row.indent), ""), fg, bg, attr)
}
