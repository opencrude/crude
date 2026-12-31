package ui

import (
	"strconv"

	"crude/text/textsearch"
	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
)

// ContextMenuListID is the list component id inside the context menu frame.
const ContextMenuListID = "context-menu/list"

// ContextMenuFilterID and ContextMenuScrollbarID identify the search and
// scroll controls of a searchable context menu.
const (
	ContextMenuFilterID    ComponentID = "context-menu/filter"
	ContextMenuScrollbarID ComponentID = "context-menu/scrollbar"
)

// ContextMenuActivate is the action ID emitted when a menu item is activated.
const ContextMenuActivate = "contextmenu.activate"

// ContextMenuPayload names the item of a row by the level that owns it. A
// search result found in a closed submenu therefore activates exactly like
// the same row reached by opening that submenu.
type ContextMenuPayload struct {
	Menu       *ContextMenuState // level that owns the item
	SectionIdx int
	ItemIdx    int
	FlatIdx    int // index in Menu.FlatItems; -1 for a disabled item
	// Path names the submenus between the displayed level and a search
	// result, outermost first. It is empty for the level's own rows.
	Path string
}

// Item returns the menu item that the row names.
func (p ContextMenuPayload) Item() (ContextMenuItem, bool) {
	if p.Menu == nil || p.SectionIdx < 0 || p.SectionIdx >= len(p.Menu.Sections) {
		return ContextMenuItem{}, false
	}
	items := p.Menu.Sections[p.SectionIdx].Items
	if p.ItemIdx < 0 || p.ItemIdx >= len(items) {
		return ContextMenuItem{}, false
	}
	return items[p.ItemIdx], true
}

// contextMenuPathSeparator joins submenu labels in a search result.
const contextMenuPathSeparator = " " + contextMenuChevron + " "

// BuildContextMenuFrame builds a WindowFrame + List context menu.
// Replaces PopupChromeLines for the product "context-menu" floating window.
// Title is empty (right-click menus are untitled).
func BuildContextMenuFrame(th *theme.Theme, st *ContextMenuState) *ComponentWidget {
	if th == nil {
		th = theme.DefaultDark()
	}
	if st == nil {
		st = &ContextMenuState{}
	}
	if st.FlatItems == nil {
		st.Build()
	}

	tokens := NewTokenSet(th)
	items, pinned := contextMenuListItems(st, textsearch.ListQuery{})
	list := NewList(ComponentID(ContextMenuListID), tokens)
	list.SetWrap(true)
	list.SetActivateAction(ContextMenuActivate)
	list.SetFollowPointer(true)
	// Every row starts on the text column of the window or of the sheet.
	list.flushRows = true
	if !st.Sheet {
		list.SetInset(WindowInset)
	}
	list.centredRows = st.Sheet
	setContextMenuColumns(list, st.columns())
	list.pinnedBottomRows = pinned
	list.SetRowStride(st.rowStride())
	list.SetItems(items)
	selectContextMenuCursor(list, st)

	w := contextMenuPopupWidth(st, tokens)
	h := ContextMenuPopupHeight(st)
	frame := NewWindowFrame(NewID(RootID, "context-menu"), FramePopover, tokens)
	frame.SetTitle("") // no title for context menus
	frame.SetClosable(false)
	focus := ComponentID(ContextMenuListID)
	body := newContextMenuBody(st, tokens, list)
	if st.Searchable() {
		focus = ContextMenuFilterID
	}
	frame.SetContent(body)

	cw := NewComponentWidget(th, frame, w, h)
	cw.Focus(focus)
	return cw
}

// contextMenuListItems keeps activation indices in the original menu, even
// when a search has removed rows above an item. A search in a level without
// resource sections lists matching rows of the level and of every submenu.
func contextMenuListItems(st *ContextMenuState, query textsearch.ListQuery) (items []ListItem, pinned int) {
	if !query.Empty() && !st.hasSearchableSection() {
		items = contextMenuResults(nil, st, "", 0, query)
		rankContextMenuRows(items, query)
		if len(items) == 0 {
			items = append(items, ListItem{Label: "No matches", Disabled: true})
		}
		return items, 0
	}
	flatIdx, searchEnd, matches := 0, -1, 0
	lastSearched := -1
	for si, sec := range st.Sections {
		if sec.Searchable && (!sec.SearchOnly || !query.Empty()) {
			lastSearched = si
		}
	}
	for si, sec := range st.Sections {
		if sec.SearchOnly && query.Empty() {
			for _, item := range sec.Items {
				if !item.Disabled {
					flatIdx++
				}
			}
			continue
		}
		start := len(items)
		if start > 0 && !st.Sheet {
			items = append(items, ListItem{Separator: true, Label: "─"})
		}
		if label := st.sectionLabel(si); label != "" {
			items = append(items, ListItem{Header: true, Label: label})
		}
		firstRow := len(items)
		for ii, item := range sec.Items {
			index := -1
			if !item.Disabled {
				index = flatIdx
				flatIdx++
			}
			if sec.Searchable && !item.AnyQuery && !query.Match(item.Label, item.SearchText) {
				continue
			}
			id := item.ID
			if id == "" {
				id = item.Label
			}
			items = append(items, contextMenuRow(id, item, ContextMenuPayload{Menu: st, SectionIdx: si, ItemIdx: ii, FlatIdx: index}))
		}
		if sec.Searchable {
			found := len(items) - firstRow
			matches += found
			switch {
			case found > 0 && !query.Empty():
				rankContextMenuRows(items[firstRow:], query)
			case found == 0 && (query.Empty() || matches == 0 && si == lastSearched):
				items = append(items, ListItem{Label: "No matches", Disabled: true})
			case found == 0:
				// Another section can have the match, so this one goes.
				items = items[:start]
			}
		}
		if sec.Searchable {
			searchEnd = len(items)
		}
		if start > 0 && st.Sheet && len(items) > start {
			items[start].RuleAbove = true
		}
	}
	if st.Searchable() && searchEnd >= 0 {
		pinned = len(items) - searchEnd
	}
	return items, pinned
}

// contextMenuResults walks a level and its submenus in display order. The
// row ID includes the path, so equal labels in two submenus stay distinct.
func contextMenuResults(items []ListItem, st *ContextMenuState, path string, depth int, query textsearch.ListQuery) []ListItem {
	if depth > 0 && st.Lazy && st.Prepare != nil {
		return items
	}
	st.prepare()
	flatIdx := 0
	for si, sec := range st.Sections {
		for ii, item := range sec.Items {
			index := -1
			if !item.Disabled {
				index = flatIdx
				flatIdx++
			}
			if query.Match(item.Label, item.SearchText) {
				id := path + "/" + strconv.Itoa(si) + "." + strconv.Itoa(ii)
				row := contextMenuRow(id, item, ContextMenuPayload{Menu: st, SectionIdx: si, ItemIdx: ii, FlatIdx: index, Path: path})
				row.Depth = depth
				items = append(items, row)
			}
			if item.Submenu != nil {
				next := item.Label
				if path != "" {
					next = path + contextMenuPathSeparator + item.Label
				}
				items = contextMenuResults(items, item.Submenu, next, depth+1, query)
			}
		}
	}
	return items
}

// rankContextMenuRows puts the best matches first and keeps the menu order
// among equal matches.
func rankContextMenuRows(rows []ListItem, query textsearch.ListQuery) {
	textsearch.SortTree(rows, func(i int) int { return rows[i].Depth }, func(i, j int) bool {
		a, b := rows[i], rows[j]
		return query.Rank(a.Label, a.SearchText) < query.Rank(b.Label, b.SearchText)
	})
}

func contextMenuRow(id string, item ContextMenuItem, payload ContextMenuPayload) ListItem {
	return ListItem{
		ID: id, Label: item.Label, Detail: item.Detail, SearchText: item.SearchText, Trailing: item.Trailing,
		FilePath: item.FilePath, Disabled: item.Disabled, Active: item.Active, Payload: payload, model: item.model,
	}
}

func setContextMenuColumns(list *List, columns contextMenuColumns) {
	// A section title starts where the menu starts: at the icons, or at the
	// labels when the first row has no icon.
	list.headerInset = list.itemIndent()
	if !columns.icons {
		list.headerInset += columns.markWidth
	}
	list.SetRowPainter(contextMenuRowPainter(columns, list))
}

// contextMenuRowPainter paints one level's rows on fixed columns: a choice
// mark, the label (after the submenu path of a search result), badges, the
// detail and the submenu chevron. Every row of the level reserves the same
// columns, so labels, details, checks and chevrons align.
func contextMenuRowPainter(columns contextMenuColumns, list *List) ListRowPainter {
	return func(buf *surface.CellBuffer, x, y, width int, item ListItem, st ControlState, _ PaintContext, tokens *TokenSet) {
		payload, _ := item.Payload.(ContextMenuPayload)
		menuItem, _ := payload.Item()
		fg, bg := tokens.ListRowColors(st)
		if st == StateDefault || st == StateDisabled {
			bg = tokens.Color(ColorPopupBg)
		}
		fg, muted := tokens.MenuInk(st, fg)
		attr := cell.Attrs(0)
		current := st == StateSelected || st == StateFocused
		if current {
			attr = cell.AttrBold
		}
		left := max(0, tokens.FormIndent())
		if list.flushRows {
			left = 0
		}
		detail := item.Detail
		if payload.Menu != nil && payload.Menu.Touch && IsShortcutLabel(detail) {
			detail = "" // a finger has no keyboard to press it with
		}
		// A sheet has no column for a check beside the prices of a model:
		// the accent marks the current one.
		currentModel := menuItem.Checked && item.model != nil && payload.Menu != nil && payload.Menu.Sheet
		if item.Active || currentModel {
			fg, attr = tokens.ResourceLabel(fg, false)
		}
		calm := !current && st != StateDisabled
		if menuItem.Danger && calm {
			fg = tokens.Color(ColorError)
		}
		right := width
		if columns.chevrons && right-left > contextMenuChevronW {
			right -= contextMenuChevronW
			if menuItem.Submenu != nil {
				buf.WriteString(x+right+1, y, contextMenuChevron, muted, bg, 0)
			}
		}
		glyph, mark := menuItem.Mark, muted
		if menuItem.MarkTone != ColorFg && calm {
			mark = tokens.Color(menuItem.MarkTone)
		} else if menuItem.Danger {
			mark = fg
		}
		if chosen := menuItem.Checked && !currentModel; chosen || columns.checks && item.model == nil {
			check := CheckIcon.ForFont(tokens.NerdFont())
			ink := tokens.Color(ColorAccent)
			if current {
				ink = fg
			}
			// The cell after the check belongs to the glyph, which is wider
			// than its column.
			if payload.Menu != nil && payload.Menu.Sheet && right-left > LargeIconCols+1 {
				right -= LargeIconCols
				if chosen {
					PaintIcon(buf, x+right, y, check, ink, bg, true, false)
				}
				right--
			} else if w := rendering.VisibleWidth(check) + 1; right-left > w+1 {
				right -= w
				if chosen {
					buf.WriteString(x+right, y, check, ink, bg, attr)
				}
				right--
			}
		}
		if columns.markWidth > 0 && right-left > columns.markWidth {
			if glyph == "" && item.FilePath != "" {
				ink := cell.NoColor
				if current || st == StateDisabled {
					ink = fg
				}
				tokens.PaintFileIcon(buf, x+left, y, right-left, item.FilePath, ink, bg)
			}
			if glyph != "" {
				if payload.Menu != nil && payload.Menu.Sheet {
					PaintIcon(buf, x+left, y, glyph, mark, bg, true, false)
				} else {
					buf.WriteString(x+left, y, glyph, mark, bg, attr)
				}
			}
			left += columns.markWidth
		}
		available := right - left
		if available <= 0 {
			return
		}
		if item.model != nil {
			list.modelLayout.paint(buf, x+left, y, 0, item.model, item.Label, fg, muted, bg, attr)
			return
		}
		const minLabel = 5
		if badges, badgeW := item.Trailing.Fit(available - minLabel - TableMinGap); badgeW > 0 {
			buf.WriteString(x+right-badgeW, y, badges, muted, bg, 0)
			available -= badgeW + TableMinGap
		}
		if payload.Path != "" {
			// A result keeps its own label whole; the path gives way first.
			room := available - tokens.FileIconWidth(item.FilePath) - rendering.VisibleWidth(item.Label) - TableMinGap - rendering.VisibleWidth(detail) - rendering.VisibleWidth(contextMenuPathSeparator)
			if room > 1 {
				prefix := rendering.TruncateVisual(payload.Path, room, "…") + contextMenuPathSeparator
				written := rendering.VisibleWidth(prefix)
				buf.WriteString(x+left, y, prefix, muted, bg, 0)
				left += written
				available -= written
			}
		}
		if item.FilePath != "" && (glyph != "" || columns.markWidth == 0) {
			ink := cell.NoColor
			if current || st == StateDisabled {
				ink = fg
			}
			advance := tokens.PaintFileIcon(buf, x+left, y, available, item.FilePath, ink, bg)
			left += advance
			available -= advance
		}
		paintMenuDetail(buf, x+left, y, available, item.Label, detail, fg, muted, bg, attr)
	}
}

// selectContextMenuCursor selects the level's cursor row in its own list.
func selectContextMenuCursor(list *List, st *ContextMenuState) bool {
	if st.Cursor < 0 || st.Cursor >= len(st.FlatItems) {
		return false
	}
	flat := st.FlatItems[st.Cursor]
	for i, it := range list.Items() {
		if p, ok := it.Payload.(ContextMenuPayload); ok && p.Menu == st &&
			p.SectionIdx == flat.sectionIdx && p.ItemIdx == flat.itemIdx {
			list.SelectIndex(i)
			return true
		}
	}
	return false
}

// contextMenuBody composes the list, scrollbar and optional filter. The list
// owns selection and scrolling in both plain and searchable menus.
type contextMenuBody struct {
	Base
	state     *ContextMenuState
	filter    *FilterField
	list      *List
	scrollbar *ScrollbarControl
}

func newContextMenuBody(st *ContextMenuState, tokens *TokenSet, list *List) *contextMenuBody {
	body := &contextMenuBody{Base: NewBase("context-menu/body"), state: st, list: list}
	if st.Searchable() {
		body.filter = NewFilterField(ContextMenuFilterID, tokens)
		body.filter.SetPlaceholder(st.SearchPlaceholder)
		body.filter.SetPrompt(SearchGlyphEnd(tokens))
		body.filter.SetPromptPlacement(PromptEnd)
		body.filter.SetFlat()
		body.filter.OnChanged(func(string) { body.refresh(false) })
	}
	body.scrollbar = NewScrollbarControl(ContextMenuScrollbarID, list.Scroll(), tokens)
	body.scrollbar.SetSurfaceBackground(ColorPopupBg)
	body.scrollbar.SetPointerTargetSize(1)
	return body
}

// Measure asks for the menu's rows, for a sheet as tall as its content;
// a popover takes the size the shell measured for it.
func (m *contextMenuBody) Measure(_ LayoutContext, cs Constraints) Size {
	return cs.ClampSize(Size{W: cs.MaxW, H: ContextMenuPopupHeight(m.state) - 2})
}

func (m *contextMenuBody) Children() []Component {
	if m.filter == nil {
		return []Component{m.list, m.scrollbar}
	}
	return []Component{m.filter, m.list, m.scrollbar}
}

func (m *contextMenuBody) Layout(ctx LayoutContext, r Rect) {
	m.SetBounds(r)
	listY := 0
	if m.filter != nil {
		filterH := min(r.H, 1)
		if m.state.Sheet && r.H >= m.state.searchHeight()+2*PhoneTargetRows {
			filterH = PhoneTargetRows // a search bar
		}
		// Give up the line only if a whole result would no longer fit.
		// At short heights the list already unpins its command rows.
		listY = max(filterH, min(filterH+1, r.H-m.list.stride()))
		if m.list.ModelRows() && listY > filterH && r.H > listY+m.list.stride() {
			listY++ // the captions of the columns, below the line
		}
		field := Rect{W: r.W, H: filterH}
		if !m.state.Sheet {
			field = WindowFieldRect(r.W, 0)
			field.H = filterH
		}
		m.filter.Layout(ctx, field)
	}
	listW := r.W
	modelRows := m.list.ModelRows()
	if modelRows {
		available := max(1, r.H-listY)
		if m.filter != nil && listY > m.filter.Bounds().H+1 {
			available++ // the row above the list can hold the captions
		}
		m.list.layoutModelRows(listW-2*m.list.inset, available, m.state.Touch, m.state.modelCheckWidth(m.list.tokens))
	} else {
		m.list.modelLayout = modelLayout{}
		m.list.SetRowStride(m.state.rowStride())
	}
	listH := max(0, r.H-listY)
	viewport := m.list.scrollableHeight(listH)
	gutter := 0
	if r.W > 1 && viewport > 0 && len(m.list.Items())*m.list.stride() > listH {
		gutter = m.scrollbar.Measure(ctx, Constraints{MaxW: r.W - 1, MaxH: viewport}).W
	}
	previous := m.list.Scroll().Viewport()
	m.list.Layout(ctx, Rect{Y: listY, W: listW, H: listH})
	if modelRows && previous != m.list.Scroll().Viewport() {
		m.list.ensureVisible(m.list.SelectedIndex())
	}
	m.scrollbar.Layout(ctx, Rect{X: r.W - gutter, Y: listY, W: gutter, H: viewport})
}

func (s *ContextMenuState) modelCheckWidth(tokens *TokenSet) int {
	if !s.Sheet {
		return rendering.VisibleWidth(CheckIcon.ForFont(tokens.NerdFont())) + 1
	}
	return 0
}

// WindowRules implements WindowRuler: the line below the search field and the
// lines between the sections.
func (m *contextMenuBody) WindowRules() []int {
	if m.state.Sheet {
		return nil
	}
	var rows []int
	if y := m.list.Bounds().Y; m.filter != nil && y >= 2 {
		rows = append(rows, 1)
	}
	for _, row := range m.list.separatorRows() {
		rows = append(rows, m.list.Bounds().Y+row)
	}
	return rows
}

func (m *contextMenuBody) Paint(buf *surface.CellBuffer, x, y int, _ PaintContext) {
	list := m.list.Bounds()
	if m.filter != nil && !m.state.Sheet && list.Y >= 2 {
		PaintWindowRule(buf, x+m.Bounds().X, y+m.Bounds().Y, Rect{Y: 1, W: m.Bounds().W, H: 1}, m.list.tokens)
	}
	if list.Y > 2 {
		m.list.PaintModelHeader(buf, x+m.Bounds().X+list.X, y+m.Bounds().Y+list.Y-1)
	}
}

func (m *contextMenuBody) refresh(stable bool) {
	var query textsearch.ListQuery
	if m.filter != nil {
		m.state.Query = m.filter.Value()
		query = textsearch.CompileListQuery(m.state.Query)
	}
	items, pinned := contextMenuListItems(m.state, query)
	m.list.pinnedBottomRows = pinned
	previous, selectedBefore := m.list.Selected()
	m.list.hoverIdx = -1
	if stable {
		m.list.SetItemsStable(items)
		if !selectedBefore && query.Empty() {
			// Loading or refreshing a passive level is not pointer input.
			m.list.Selection().ClearSelection()
		}
	} else {
		m.list.SetItems(items)
		m.list.Scroll().ScrollTo(0)
	}
	// Enter must not select a fixed command just because there are no
	// selectable results. Preserve an explicit command choice on refresh.
	if selected, ok := m.list.Selected(); ok && !query.Empty() && (!stable || previous.ID != selected.ID) {
		if p, ok := selected.Payload.(ContextMenuPayload); ok && p.Menu == m.state &&
			m.state.hasSearchableSection() && !m.state.Sections[p.SectionIdx].Searchable {
			m.list.Selection().ClearSelection()
		}
	}
}

// SearchableContextMenuHeight fits the displayed rows within the available
// shell body. After reserving the filter and commands, the scrolling results
// take at most half the remaining space so the shell stays visible below.
func SearchableContextMenuHeight(cw *ComponentWidget, available int) int {
	list := ContextMenuList(cw)
	if list == nil || available <= 0 {
		return 0
	}
	head := 2 // the field and its line
	if list.modelColumns() != nil {
		head++ // the captions of the columns
	}
	popoverHeight := func(rows int) int { return max(1, rows) + head + 2 }
	stride := list.stride()
	if columns := list.modelColumns(); columns != nil {
		// Before the frame is placed, use its preferred width to estimate
		// row height. Actual layout uses the space the shell gives it.
		stride = max(stride, columns.layout(max(0, cw.preferW-8), available, list.tokens.NerdFont()).height)
	}
	fixed := popoverHeight(list.pinnedBottomRows * stride)
	// At short heights prefer room for the first selectable resource (which
	// can be below both a section label and the disabled current workspace).
	budget := fixed + max(3*stride, (available-fixed)/2)
	return min(min(available, budget), popoverHeight(len(list.Items())*stride))
}

// RefreshContextMenu publishes changed source rows without
// replacing the frame, query, or the user's scroll position.
func RefreshContextMenu(cw *ComponentWidget) {
	if cw == nil || cw.Host() == nil {
		return
	}
	if body, ok := cw.Host().Component("context-menu/body").(*contextMenuBody); ok {
		body.refresh(true)
		setContextMenuColumns(body.list, body.state.columns())
		cw.preferW = contextMenuPopupWidth(body.state, cw.Host().Tokens())
		cw.preferH = ContextMenuPopupHeight(body.state)
		cw.Host().MarkLayout()
		cw.MarkContentDirty()
	}
}

// ContextMenuQuery returns the text typed in a level's search field.
func ContextMenuQuery(cw *ComponentWidget) string {
	if cw == nil || cw.Host() == nil {
		return ""
	}
	if body, ok := cw.Host().Component("context-menu/body").(*contextMenuBody); ok && body.filter != nil {
		return body.filter.Value()
	}
	return ""
}

// ContextMenuList returns the list component from a framed menu, if present.
func ContextMenuList(cw *ComponentWidget) *List {
	if cw == nil {
		return nil
	}
	return findList(cw.Root(), ComponentID(ContextMenuListID))
}

// ContextMenuRowAt returns the row under a window-local point and the
// window-local row it occupies. A row spans the frame padding on its left;
// separators, headers, gaps and the scrollbar are not rows. This passive
// read includes disabled items, which may still have a context menu.
func ContextMenuRowAt(cw *ComponentWidget, x, y int) (ContextMenuPayload, int, bool) {
	list, index, anchor, ok := contextMenuRowIndex(cw, x, y)
	if !ok {
		return ContextMenuPayload{}, 0, false
	}
	payload, ok := list.items[index].Payload.(ContextMenuPayload)
	return payload, anchor, ok
}

// ContextMenuChevronAt returns the row whose chevron is under a window-local
// point. A finger gets the width of a touch target.
func ContextMenuChevronAt(cw *ComponentWidget, x, y int) (ContextMenuPayload, bool) {
	list, index, _, ok := contextMenuRowIndex(cw, x, y)
	if !ok {
		return ContextMenuPayload{}, false
	}
	payload, ok := list.items[index].Payload.(ContextMenuPayload)
	item, known := payload.Item()
	if !ok || !known || item.Submenu == nil || item.Disabled {
		return ContextMenuPayload{}, false
	}
	width := contextMenuChevronW + 2
	if payload.Menu.Touch {
		width = PhoneIconCols + 2
	}
	r, _ := cw.Host().ScreenRect(list.ID())
	return payload, x >= r.X+r.W-width
}

// ClearContextMenuCursor opens a pointer-driven level without choosing a
// row for the user. The menu's keyboard starting point stays intact.
func ClearContextMenuCursor(cw *ComponentWidget) {
	if list := ContextMenuList(cw); list != nil && (list.SelectedIndex() >= 0 || list.hoverIdx >= 0) {
		list.Selection().ClearSelection()
		list.hoverIdx = -1
		cw.Host().MarkPaint()
		cw.MarkContentDirty()
	}
}

// SelectContextMenuRowAt selects the row under a window-local point, as a
// pointer does, and reports whether it is a row.
func SelectContextMenuRowAt(cw *ComponentWidget, x, y int) bool {
	list, index, _, ok := contextMenuRowIndex(cw, x, y)
	if !ok || !list.items[index].Selectable() {
		return false
	}
	if list.SelectedIndex() != index {
		list.SelectIndex(index)
		if h := cw.Host(); h != nil {
			h.MarkPaint()
		}
	}
	return true
}

func contextMenuRowIndex(cw *ComponentWidget, x, y int) (*List, int, int, bool) {
	list := ContextMenuList(cw)
	if list == nil || cw.Host() == nil {
		return nil, 0, 0, false
	}
	r, ok := cw.Host().ScreenRect(list.ID())
	if !ok || x < 0 || x >= r.X+r.W || y < r.Y || y >= r.Y+r.H {
		return nil, 0, 0, false
	}
	// The scrollbar stands in the inset of the rows.
	if bar, ok := cw.Host().ScreenRect(ContextMenuScrollbarID); ok && bar.Contains(x, y) {
		return nil, 0, 0, false
	}
	index := list.indexAtRow(y - r.Y)
	if index < 0 || index >= len(list.items) {
		return nil, 0, 0, false
	}
	// The anchor is the item's first line, wherever its label sits.
	y -= list.lineOf(y - r.Y)
	return list, index, y, true
}

// ContextMenuSelection returns the selected row and the window-local row it
// occupies. A selected row scrolled out of view reports no row.
func ContextMenuSelection(cw *ComponentWidget) (ContextMenuPayload, int, bool) {
	list := ContextMenuList(cw)
	if list == nil || cw.Host() == nil {
		return ContextMenuPayload{}, 0, false
	}
	item, ok := list.Selected()
	if !ok || !item.Selectable() {
		return ContextMenuPayload{}, 0, false
	}
	payload, ok := item.Payload.(ContextMenuPayload)
	if !ok {
		return ContextMenuPayload{}, 0, false
	}
	r, mounted := cw.Host().ScreenRect(list.ID())
	if !mounted {
		return payload, 0, false
	}
	for row := range r.H {
		if list.indexAtRow(row) == list.SelectedIndex() {
			return payload, r.Y + row, true
		}
	}
	return payload, 0, false
}

// SyncContextMenuCursor writes the list selection back into st.Cursor (flat index).
func SyncContextMenuCursor(cw *ComponentWidget, st *ContextMenuState) {
	if st == nil {
		return
	}
	list := ContextMenuList(cw)
	if list == nil {
		return
	}
	item, ok := list.Selected()
	if !ok {
		return
	}
	p, ok := item.Payload.(ContextMenuPayload)
	if !ok || p.Menu != st || p.FlatIdx < 0 {
		return
	}
	st.Cursor = p.FlatIdx
}

// ApplyContextMenuCursor moves list selection to match st.Cursor.
func ApplyContextMenuCursor(cw *ComponentWidget, st *ContextMenuState) {
	if cw == nil || st == nil {
		return
	}
	list := ContextMenuList(cw)
	if list == nil {
		return
	}
	if selectContextMenuCursor(list, st) {
		list.hoverIdx = -1
		if h := cw.Host(); h != nil {
			h.MarkPaint()
		}
	}
}

func findList(c Component, id ComponentID) *List {
	if c == nil {
		return nil
	}
	if list, ok := c.(*List); ok && c.ID() == id {
		return list
	}
	if p, ok := c.(Parent); ok {
		for _, ch := range p.Children() {
			if found := findList(ch, id); found != nil {
				return found
			}
		}
	}
	return nil
}
