package launcher

import (
	"fmt"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/filetree"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
)

// searchWrapper is the search of both pages: one query that the desktop page
// and the phone page filter with, each in its own style.
type searchWrapper struct {
	ui.Base
	owner *Screen
	field *ui.FilterField
}

func (s *searchWrapper) SetTokens(tokens *ui.TokenSet) {
	s.field.SetTokens(tokens)
	s.field.SetPromptColor(tokens.Color(ui.ColorMuted))
	s.style()
}

// style gives the field the look of the page that shows it: a filled bar on
// the desktop page, and the inset of the touch rows below it on a phone.
func (s *searchWrapper) style() {
	tokens := s.owner.tokens
	if s.owner.phone {
		s.field.SetBackgroundColor(ui.FilterSurface(tokens))
		s.field.SetInset(RowInset)
		return
	}
	s.field.SetBackgroundColor(tokens.Color(ui.ColorSubPaneBg))
	s.field.SetInset(0)
}
func (s *searchWrapper) TextEditor() ui.TextClipboardTarget { return s.field.TextEditor() }
func (s *searchWrapper) Layout(ctx ui.LayoutContext, r ui.Rect) {
	s.SetBounds(r)
	s.field.Layout(ctx, ui.Rect{W: r.W, H: r.H})
}
func (s *searchWrapper) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	s.field.Paint(buf, ox+s.Bounds().X, oy+s.Bounds().Y, ctx)
}
func (s *searchWrapper) Semantics() ui.Semantics { return s.field.Semantics() }
func (s *searchWrapper) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if s.owner.phone {
		return s.handlePhone(ctx, evt)
	}
	if evt.Kind == ui.EventMouseWheel {
		return s.forwardWheel(evt.MouseWheel)
	}
	if evt.Kind == ui.EventMouseClick && evt.MouseClick.Button == tea.MouseLeft {
		s.owner.filterOn = true
		s.owner.focusID(SearchID)
		if s.owner.selected < 2 && len(s.owner.filtered) > 0 {
			s.owner.selected = s.owner.filtered[0] + 2
			s.owner.syncSelection()
		}
	}
	if evt.IsKey() {
		if evt.Key.Code == tea.KeyEsc {
			if _, selected := s.field.TextEditor().TextSelection(); selected {
				s.field.TextEditor().ClearTextSelection()
				return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
			}
		}
		switch evt.Key.Code {
		case tea.KeyUp, tea.KeyDown, tea.KeyEnter, tea.KeyEsc, tea.KeyTab:
			return s.owner.handleKey(evt.Key)
		case tea.KeyBackspace:
			if s.field.Value() == "" {
				s.owner.deactivateFilter()
				return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidateFocus}
			}
		}
	}
	before := s.field.Value()
	res := s.field.Handle(ctx, evt)
	if before != s.field.Value() {
		s.owner.filterOn = true
		s.owner.applyFilter()
		res.Invalidate |= ui.InvalidateLayout | ui.InvalidatePaint
	}
	return res
}
func (s *searchWrapper) forwardWheel(m tea.MouseWheelMsg) ui.EventResult {
	switch m.Button {
	case tea.MouseWheelUp:
		s.owner.list.list.Scroll().ScrollBy(-3)
	case tea.MouseWheelDown:
		s.owner.list.list.Scroll().ScrollBy(3)
	}
	return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
}

// handlePhone keeps the words in the field while the arrows move in the rows
// below it.
func (s *searchWrapper) handlePhone(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	page := s.owner.phonePage
	if evt.Kind == ui.EventMouseWheel {
		return page.list.rows.Handle(ui.EventContext{}, evt)
	}
	if evt.Kind == ui.EventMouseClick && evt.MouseClick.Button == tea.MouseLeft {
		page.activateFilter()
	}
	if evt.IsKey() {
		if evt.Key.Code == tea.KeyEsc {
			if _, selected := s.field.TextEditor().TextSelection(); selected {
				s.field.TextEditor().ClearTextSelection()
				return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
			}
		}
		switch evt.Key.Code {
		case tea.KeyEsc, tea.KeyTab:
			return ui.EventResult{} // the page's own keys
		case tea.KeyUp, tea.KeyDown, tea.KeyPgUp, tea.KeyPgDown:
			return page.list.rows.Handle(ctx, evt)
		case tea.KeyEnter:
			return page.activateWorkspace()
		case tea.KeyBackspace:
			if s.field.Value() == "" {
				page.deactivateFilter()
				return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidateFocus}
			}
		}
	}
	before := s.field.Value()
	res := s.field.Handle(ctx, evt)
	if before != s.field.Value() {
		page.filterOn = true
		page.applyFilter()
		res.Invalidate |= ui.InvalidateLayout | ui.InvalidatePaint
	}
	return res
}

const (
	workspaceContentHeight = 2
	workspaceRowStride     = workspaceContentHeight + 1
)

// workspaceList virtualizes name/path pairs with a quiet, non-interactive row
// between resources. Painting, scrolling and pointer targeting share the stride.
type workspaceList struct {
	ui.Base
	owner   *Screen
	list    *ui.VirtualList
	hovered int // workspace index
	hoverY  int
}

func (l *workspaceList) Layout(ctx ui.LayoutContext, r ui.Rect) {
	l.SetBounds(r)
	l.list.Layout(ctx, ui.Rect{W: r.W, H: r.H})
}
func (l *workspaceList) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	ctx.Hovered = ctx.Hovered && l.hovered >= 0 && l.indexAt(0, l.hoverY) == l.hovered
	l.list.PaintWithHover(buf, ox+l.Bounds().X, oy+l.Bounds().Y, ctx, l.hoverY)
}
func (l *workspaceList) indexAt(x, y int) int {
	b := l.Bounds()
	if x < 0 || x >= b.W || y < 0 || y >= b.H {
		return -1
	}
	absRow := l.list.Scroll().Offset() + y
	row := l.list.ItemIndexAtRow(absRow)
	if row < 0 || row >= len(l.owner.filtered) || absRow-row*workspaceRowStride >= workspaceContentHeight {
		return -1
	}
	return l.owner.filtered[row]
}
func (l *workspaceList) Handle(ctx ui.EventContext, event ui.Event) ui.EventResult {
	if event.IsKey() || event.Kind == ui.EventMouseClick && l.indexAt(ctx.LocalX, ctx.LocalY) >= 0 {
		if result, ok := l.list.HandleGroup(ctx, event); ok {
			if event.Kind == ui.EventMouseClick && result.Action == nil {
				l.owner.selectFlat(l.indexAt(ctx.LocalX, ctx.LocalY) + 2)
			}
			return result
		}
	}
	if event.IsKey() {
		l.owner.focused = WorkspaceListID
		before := l.list.SelectedIndex()
		result := l.owner.handleKey(event.Key)
		if event.Key.Mod.Contains(tea.ModShift) && event.Key.Code != tea.KeyTab && before != l.list.SelectedIndex() {
			l.list.ExtendGroup(before)
		}
		if result.Handled || !l.owner.filterOn {
			return result
		}
		l.owner.focusID(SearchID)
		ctx.Focused = true
		return l.owner.search.Handle(ctx, event)
	}
	if event.Kind == ui.EventCustom && l.owner.filterOn {
		l.owner.focusID(SearchID)
		ctx.Focused = true
		return l.owner.search.Handle(ctx, event)
	}
	switch event.Kind {
	case ui.EventMouseMotion:
		l.hoverY = ctx.LocalY
		index := l.indexAt(ctx.LocalX, ctx.LocalY)
		if l.hovered != index {
			l.hovered = index
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
		}
		return ui.EventResult{Handled: true}
	case ui.EventMouseClick:
		if event.MouseClick.Button != tea.MouseLeft {
			return ui.EventResult{}
		}
		index := l.indexAt(ctx.LocalX, ctx.LocalY)
		if index < 0 {
			return ui.EventResult{}
		}
		l.owner.selectFlat(index + 2)
		l.owner.focusID(WorkspaceListID)
		return ui.EventResult{Handled: true, Cmd: l.owner.activateSelected(), Invalidate: ui.InvalidatePaint}
	case ui.EventMouseWheel:
		return l.list.Handle(ctx, event)
	}
	return ui.EventResult{}
}
func (l *workspaceList) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleList, Label: "Recent workspaces"}
}

func (l *workspaceList) Tooltip() (string, ui.Rect, bool) {
	index := l.indexAt(0, l.hoverY)
	if index < 0 || index != l.hovered {
		return "", ui.Rect{}, false
	}
	ws := l.owner.entry(index)
	offset := l.list.Scroll().Offset()
	first := l.hoverY - (offset+l.hoverY)%workspaceRowStride
	last := min(l.Bounds().H, first+workspaceContentHeight)
	first = max(0, first)
	return WorkspaceTooltip(ws.Path, ws.activity), ui.Rect{Y: first, W: l.Bounds().W, H: last - first}, true
}

func (l *workspaceList) rowPainter(buf *surface.CellBuffer, x, y, width int, item ui.VirtItem, row int, _ ui.ControlState, ctx ui.PaintContext, tokens *ui.TokenSet) {
	index, ok := item.Payload.(int)
	if !ok {
		return
	}
	if row >= workspaceContentHeight {
		ui.FillRect(buf, 0, 0, ui.Rect{X: x, Y: y, W: width, H: 1}, cell.BlankCell(tokens.Color(ui.ColorBg)))
		return
	}
	l.paintEntry(buf, x, y, width, row, index, ctx, tokens)
}
func (l *workspaceList) paintEntry(buf *surface.CellBuffer, x, y, width, row, index int, ctx ui.PaintContext, tokens *ui.TokenSet) {
	if width <= 0 {
		return
	}
	ws := l.owner.entry(index)
	fg, meta, bg := tokens.Color(ui.ColorFg), tokens.Color(ui.ColorMuted), tokens.Color(ui.ColorBg)
	if l.owner.selected == index+2 {
		bg = tokens.Color(ui.ColorSelection)
		if ctx.Focused || l.owner.focused == SearchID {
			fg = tokens.Color(ui.ColorAccent)
		}
	} else if l.list.Marks().Has(ws.Path) {
		bg = tokens.Color(ui.ColorSelection)
	} else if ctx.Hovered && l.hovered == index {
		bg = tokens.Color(ui.ColorHover)
	}
	ui.FillRect(buf, 0, 0, ui.Rect{X: x, Y: y, W: width, H: 1}, cell.BlankCell(bg))
	icons := filetree.NewIconResolver()
	if th := tokens.Theme(); th != nil {
		icons.ApplyTheme(th)
	}
	icon := icons.ResolveIcon(ws.Name, true, false, false)
	prefix := icon.Icon + " "
	prefixW := rendering.VisibleWidth(prefix)
	if prefixW > width {
		prefix, prefixW = "", 0
	}
	if row == 1 {
		buf.WriteString(x+prefixW, y, rendering.TruncateMiddleVisual(ws.DisplayPath, width-prefixW, "…"), meta, bg, 0)
		return
	}
	available := width - prefixW
	const minName = 5
	badges := WorkspaceBadges(ws.activity, tokens.NerdFont())
	count, countW := badges.Fit(available - minName - ui.TableMinGap)
	if badges == (ui.RowBadges{}) && ws.SessionCount > 0 {
		if ws.SessionCount == 1 {
			count = "1 session"
		} else {
			count = fmt.Sprintf("%d sessions", ws.SessionCount)
		}
		countW = rendering.VisibleWidth(count)
		if rendering.VisibleWidth(ws.Name)+countW+ui.TableMinGap > available {
			count, countW = "", 0
		}
	}
	nameW := available
	if countW > 0 {
		nameW -= countW + ui.TableMinGap
	}
	ink := rendering.ThemeColorToCell(icon.Color)
	if ink.IsDefault() {
		ink = meta
	}
	buf.WriteString(x, y, prefix, ink, bg, 0)
	buf.WriteString(x+prefixW, y, rendering.TruncateVisual(ws.Name, max(0, nameW), "…"), fg, bg, cell.AttrBold)
	if countW > 0 {
		buf.WriteString(x+width-countW, y, count, meta, bg, 0)
	}
}
