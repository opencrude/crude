package ui

import (
	"crude/text/textsearch"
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

// ContextMenuPayload carries section/item indices for activation.
type ContextMenuPayload struct {
	SectionIdx int
	ItemIdx    int
	FlatIdx    int
}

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
	list.pinnedBottomRows = pinned
	list.SetItems(items)
	// Restore cursor from state (flat index of selectable items → list index).
	if st.Cursor >= 0 && st.Cursor < len(st.FlatItems) {
		flat := st.FlatItems[st.Cursor]
		for i, it := range items {
			if p, ok := it.Payload.(ContextMenuPayload); ok &&
				p.SectionIdx == flat.sectionIdx && p.ItemIdx == flat.itemIdx {
				list.SelectIndex(i)
				break
			}
		}
	}

	w := ContextMenuPopupWidth(st)
	h := ContextMenuPopupHeight(st)
	frame := NewWindowFrame(NewID(RootID, "context-menu"), FramePopover, tokens)
	frame.SetTitle("") // no title for context menus
	frame.SetClosable(false)
	var content Component = list
	focus := ComponentID(ContextMenuListID)
	if st.SearchPlaceholder != "" {
		body := newSearchableMenu(st, tokens, list)
		content, focus = body, ContextMenuFilterID
	}
	frame.SetContent(content)

	cw := NewComponentWidget(th, frame, w, h)
	cw.Focus(focus)
	return cw
}

// contextMenuListItems keeps activation indices in the original menu, even
// when a search has removed rows above an item.
func contextMenuListItems(st *ContextMenuState, query textsearch.ListQuery) (items []ListItem, pinned int) {
	flatIdx, searchEnd := 0, -1
	for si, sec := range st.Sections {
		if si > 0 {
			items = append(items, ListItem{Separator: true, Label: "─"})
		}
		if sec.SectionLabel != "" {
			items = append(items, ListItem{Header: true, Label: sec.SectionLabel})
		}
		firstRow := len(items)
		for ii, item := range sec.Items {
			index := -1
			if !item.Disabled {
				index = flatIdx
				flatIdx++
			}
			if sec.Searchable && !query.Match(item.Label, item.SearchText) {
				continue
			}
			id := item.ID
			if id == "" {
				id = item.Label
			}
			items = append(items, ListItem{
				ID: id, Label: item.Label, Detail: item.Detail, Trailing: item.Trailing,
				Disabled: item.Disabled, Payload: ContextMenuPayload{SectionIdx: si, ItemIdx: ii, FlatIdx: index},
			})
		}
		if sec.Searchable && len(items) == firstRow {
			items = append(items, ListItem{Label: "No matches", Disabled: true})
		}
		if sec.Searchable {
			searchEnd = len(items)
		}
	}
	if st.SearchPlaceholder != "" && searchEnd >= 0 {
		pinned = len(items) - searchEnd
	}
	return items, pinned
}

// searchableMenu composes the standard filter, uniform list and scrollbar.
// The field owns the query and the list owns selection and scrolling.
type searchableMenu struct {
	Base
	state     *ContextMenuState
	filter    *FilterField
	list      *List
	scrollbar *ScrollbarControl
}

func newSearchableMenu(st *ContextMenuState, tokens *TokenSet, list *List) *searchableMenu {
	body := &searchableMenu{Base: NewBase("context-menu/body"), state: st, list: list}
	body.filter = NewFilterField(ContextMenuFilterID, tokens)
	body.filter.SetPlaceholder(st.SearchPlaceholder)
	body.filter.SetPrompt(SearchGlyphEnd(tokens))
	body.filter.SetPromptPlacement(PromptEnd)
	body.filter.OnChanged(func(string) { body.refresh(false) })
	body.scrollbar = NewScrollbarControl(ContextMenuScrollbarID, list.Scroll(), tokens)
	body.scrollbar.SetSurfaceBackground(ColorPopupBg)
	body.scrollbar.SetPointerTargetSize(1)
	list.SetFollowPointer(true)
	return body
}

func (m *searchableMenu) Children() []Component {
	return []Component{m.filter, m.list, m.scrollbar}
}

func (m *searchableMenu) Layout(ctx LayoutContext, r Rect) {
	m.SetBounds(r)
	filterH := min(r.H, 1)
	listY := filterH
	if r.H >= m.list.pinnedBottomRows+4 {
		listY++
	}
	listH := max(0, r.H-listY)
	viewport := m.list.scrollableHeight(listH)
	gutter := 0
	if r.W > 1 && viewport > 0 && len(m.list.Items()) > listH {
		gutter = m.scrollbar.Measure(ctx, Constraints{MaxW: r.W - 1, MaxH: viewport}).W
	}
	m.filter.Layout(ctx, Rect{W: r.W, H: filterH})
	m.list.Layout(ctx, Rect{Y: listY, W: r.W - gutter, H: listH})
	m.scrollbar.Layout(ctx, Rect{X: r.W - gutter, Y: listY, W: gutter, H: viewport})
}

func (m *searchableMenu) refresh(stable bool) {
	query := textsearch.CompileListQuery(m.filter.Value())
	items, pinned := contextMenuListItems(m.state, query)
	m.list.pinnedBottomRows = pinned
	previous, _ := m.list.Selected()
	if stable {
		m.list.SetItemsStable(items)
	} else {
		m.list.SetItems(items)
		m.list.Scroll().ScrollTo(0)
	}
	// Enter must not select a fixed command just because there are no
	// selectable results. Preserve an explicit command choice on refresh.
	if selected, ok := m.list.Selected(); ok && !query.Empty() && (!stable || previous.ID != selected.ID) {
		if p, ok := selected.Payload.(ContextMenuPayload); ok && !m.state.Sections[p.SectionIdx].Searchable {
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
	fixed := contextMenuHeight(list.pinnedBottomRows, true)
	// At short heights prefer room for the first selectable resource (which
	// can be below both a section label and the disabled current workspace).
	budget := fixed + max(3, (available-fixed)/2)
	return min(min(available, budget), contextMenuHeight(len(list.Items()), true))
}

// RefreshSearchableContextMenu publishes changed source rows without
// replacing the frame, query, or the user's scroll position.
func RefreshSearchableContextMenu(cw *ComponentWidget) {
	if cw == nil || cw.Host() == nil {
		return
	}
	if body, ok := cw.Host().Component("context-menu/body").(*searchableMenu); ok {
		body.refresh(true)
		cw.preferW = ContextMenuPopupWidth(body.state)
		cw.Host().MarkLayout()
		cw.MarkContentDirty()
	}
}

// ContextMenuList returns the list component from a framed menu, if present.
func ContextMenuList(cw *ComponentWidget) *List {
	if cw == nil {
		return nil
	}
	return findList(cw.Root(), ComponentID(ContextMenuListID))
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
	if !ok || p.FlatIdx < 0 {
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
	if st.Cursor < 0 || st.Cursor >= len(st.FlatItems) {
		return
	}
	flat := st.FlatItems[st.Cursor]
	for i, it := range list.Items() {
		if p, ok := it.Payload.(ContextMenuPayload); ok &&
			p.SectionIdx == flat.sectionIdx && p.ItemIdx == flat.itemIdx {
			list.SelectIndex(i)
			if h := cw.Host(); h != nil {
				h.MarkPaint()
			}
			return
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
