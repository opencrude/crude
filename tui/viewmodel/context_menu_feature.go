package viewmodel

import (
	"cmp"

	tea "charm.land/bubbletea/v2"

	"crude/tui/ui"
	"crude/tui/wm"
)

// contextMenuMaxDepth bounds a cascade; every level has a registered overlay.
const contextMenuMaxDepth = 8

// contextMenuFeature holds the levels that a cascading context menu opened
// below its root (App.LastContextMenu) and the level that receives keys.
//
// Each level is its own passive popover beside the row that opened it, so
// a parent never moves or resizes. The active level owns the keyboard and
// window focus; deeper levels stay above it.
type contextMenuFeature struct {
	command   tea.Cmd                // asynchronous effect of the activated item, drained by Update
	levels    []*ui.ContextMenuState // levels[i] is depth i+1
	active    int
	placeRoot func(w, h int) (x, y int)
}

// contextMenuLevel returns an open level with its laid out widget.
func (m *App) contextMenuLevel(depth int) (*ui.ContextMenuState, *wm.FloatingWindow, *ui.ComponentWidget) {
	var st *ui.ContextMenuState
	switch {
	case depth == 0:
		st = m.LastContextMenu
	case depth-1 < len(m.menus.levels):
		st = m.menus.levels[depth-1]
	}
	if st == nil || m.overlayHost == nil {
		return nil, nil, nil
	}
	fw := m.overlayHost.Window(ui.ContextMenuLevelID(depth))
	if fw == nil {
		return nil, nil, nil
	}
	cw, ok := fw.Content.(*ui.ComponentWidget)
	if !ok || cw.Host() == nil {
		return nil, nil, nil
	}
	w, h := fw.Size()
	cw.Host().Resize(w, h)
	cw.Host().Layout()
	return st, fw, cw
}

// isContextMenuWindow reports whether a window is a level of the open menu.
func isContextMenuWindow(id string) bool {
	_, ok := ui.ContextMenuDepth(id)
	return ok
}

func (m *App) closeContextMenu() { m.closeContextMenuLevels(0) }

// closeContextMenuLevels closes depth and every deeper level, deepest first,
// so each level returns focus to the level that opened it.
func (m *App) closeContextMenuLevels(depth int) {
	if m.overlayHost == nil {
		return
	}
	for d := len(m.menus.levels); d >= max(depth, 1); d-- {
		m.overlayHost.Close(ui.ContextMenuLevelID(d))
	}
	if depth == 0 {
		m.overlayHost.Close(ui.OverlayContextMenu)
	}
}

// focusContextMenuLevel gives a level the keyboard and keeps its open
// submenus above it.
func (m *App) focusContextMenuLevel(depth int) {
	m.menus.active = depth
	if m.windowManager == nil {
		return
	}
	id := string(ui.ContextMenuLevelID(depth))
	if focused := m.windowManager.Focused(); focused == nil || focused.ID != id {
		m.windowManager.FocusWindow(id)
	}
	for d := depth + 1; d <= len(m.menus.levels); d++ {
		m.windowManager.BringToTop(string(ui.ContextMenuLevelID(d)))
	}
}

// openContextSubmenu shows st as the level after parent, beside the parent
// row at window-local rowY. It does not take the keyboard; the caller does
// that for a keyboard or click request. An open identical level stays.
func (m *App) openContextSubmenu(parent, rowY int, st *ui.ContextMenuState) {
	depth := parent + 1
	if st == nil || depth > contextMenuMaxDepth || m.overlayHost == nil {
		return
	}
	_, parentWindow, _ := m.contextMenuLevel(parent)
	if parentWindow == nil {
		return
	}
	id := ui.ContextMenuLevelID(depth)
	if depth-1 < len(m.menus.levels) && m.menus.levels[depth-1] == st && m.overlayHost.IsOpen(id) {
		m.closeContextMenuLevels(depth + 1)
		_, _, frame := m.contextMenuLevel(depth)
		if ui.ContextMenuQuery(frame) == "" {
			ui.ClearContextMenuCursor(frame)
		}
		return
	}
	m.closeContextMenuLevels(depth)
	st.Build()
	if !st.HasRows() {
		return
	}
	st.Touch = m.touchViewer()
	st.Sheet = m.phoneChrome()
	frame := ui.BuildContextMenuFrame(m.Theme, st)
	ui.ClearContextMenuCursor(frame)
	w, h := frame.Measure(m.width, m.height)
	if st.Searchable() {
		_, available := m.contextMenuSize(w, m.height)
		h = ui.SearchableContextMenuHeight(frame, available)
	}
	w, h = m.contextMenuSize(w, h)
	fw := newContextMenuWindow(id, frame, w, h, false)
	fw.SetPosition(m.submenuPosition(parentWindow, rowY, w, h, ui.ContextMenuFirstRowY(st)))
	m.placeMenuSheet(st, fw, frame) // a phone opens a submenu as a sheet over its parent's
	policy := ui.PopoverPolicy(true)
	policy.Passive = true
	m.menus.levels = append(m.menus.levels[:depth-1], st)
	m.overlayHost.Open(id, fw, policy, func() {
		for deeper := len(m.menus.levels); deeper > depth; deeper-- {
			m.overlayHost.Close(ui.ContextMenuLevelID(deeper))
		}
		if depth-1 < len(m.menus.levels) && m.menus.levels[depth-1] == st {
			m.menus.levels = m.menus.levels[:depth-1]
		}
		m.menus.active = min(m.menus.active, depth-1)
		if st.OnClose != nil {
			st.OnClose()
		}
	})
}

// newContextMenuWindow frames one level. Only the first level is modal: it
// keeps the pointer from the shell, while every level stays reachable.
func newContextMenuWindow(id ui.OverlayID, frame *ui.ComponentWidget, w, h int, modal bool) *wm.FloatingWindow {
	return wm.NewFloatingWindow(string(id), "", frame, w, h,
		wm.WithDecoration(false),
		wm.WithMovable(false),
		wm.WithResizable(false),
		wm.WithClosable(false),
		wm.WithModal(modal),
		wm.WithFocusable(true),
		wm.WithClickOutside(wm.ClickOutsideCloseRoute),
	)
}

// submenuPosition puts a level right of its parent with its first row on the
// parent row. Without room on the right it opens on the left; without room
// on either side it covers the parent from the right edge of the shell.
func (m *App) submenuPosition(parent *wm.FloatingWindow, rowY, w, h, firstRow int) (int, int) {
	insets := m.frameInsets()
	left, right := insets.Left, m.width-insets.Right
	top, bottom := insets.Top, m.height-insets.Bottom
	px, py := parent.Position()
	pw, _ := parent.Size()
	x := px + pw
	if x+w > right {
		if px-w >= left {
			x = px - w
		} else {
			x = max(left, right-w)
		}
	}
	y := max(top, min(py+rowY-firstRow, bottom-h))
	return x, y
}

// activeContextMenuDepth is the open level that receives keys.
func (m *App) activeContextMenuDepth() int {
	return min(m.menus.active, len(m.menus.levels))
}

// fitRootMenu places the open root menu again after its rows changed: a sheet
// on a phone, else at its control in the size w x h.
func (m *App) fitRootMenu(menu *ui.ContextMenuState, w, h int) {
	_, fw, frame := m.contextMenuLevel(0)
	if m.placeMenuSheet(menu, fw, frame) {
		return
	}
	w, h = m.contextMenuSize(w, h)
	fw.SetSize(w, h)
	if place := m.menus.placeRoot; place != nil {
		fw.SetPosition(place(w, h))
	}
}

// fitContextMenuResults resizes a filtered level at its original anchor. It
// keeps the same list, search field and focus, including when a pasted query
// changes after the clipboard worker completes.
func (m *App) fitContextMenuResults(depth int) {
	st, fw, cw := m.contextMenuLevel(depth)
	if st == nil || !st.Searchable() {
		return
	}
	if m.placeMenuSheet(st, fw, cw) {
		return
	}
	if depth == 0 && m.workspaceSwitcherVisible() {
		m.fitWorkspaceSwitcher()
		return
	}
	preferred, _ := cw.Measure(m.width, m.height)
	w, available := m.contextMenuSize(preferred, m.height)
	h := ui.SearchableContextMenuHeight(cw, available)
	var x, y int
	if depth == 0 {
		if m.menus.placeRoot == nil {
			return
		}
		x, y = m.menus.placeRoot(w, h)
	} else {
		_, parent, body := m.contextMenuLevel(depth - 1)
		payload, rowY, shown := ui.ContextMenuSelection(body)
		item, ok := payload.Item()
		if !shown || !ok || item.Submenu != st {
			return
		}
		x, y = m.submenuPosition(parent, rowY, w, h, ui.ContextMenuFirstRowY(st))
	}
	fw.SetSize(w, h)
	fw.SetPosition(x, y)
}

// activateContextMenuRow runs an activated list row of a level.
func (m *App) activateContextMenuRow(depth int, action *ui.Action, keyboard bool) {
	if action == nil || action.ID != ui.ContextMenuActivate {
		return
	}
	row, ok := action.Payload.(ui.ListItem)
	if !ok || !row.Selectable() {
		return
	}
	if payload, ok := row.Payload.(ui.ContextMenuPayload); ok {
		m.activateContextMenuItem(depth, payload, keyboard)
	}
}

// activateContextMenuItem runs the item named by a row of the level at
// depth. The row can belong to a deeper level when a search found it. A row
// with a submenu opens it beside the selected row and enters it.
func (m *App) activateContextMenuItem(depth int, payload ui.ContextMenuPayload, keyboard bool) {
	item, ok := payload.Item()
	if !ok || item.Disabled {
		return
	}
	if payload.FlatIdx >= 0 {
		payload.Menu.Cursor = payload.FlatIdx
	}
	if item.Submenu != nil && item.Action == nil {
		m.enterContextSubmenu(depth, item.Submenu, keyboard)
		return
	}
	m.logAction("menu", cmp.Or(item.ID, item.Label))
	if !item.KeepOpen {
		m.closeContextMenu()
	}
	if item.Action != nil {
		item.Action()
	}
}

// enterContextSubmenu opens the submenu of the selected row and gives it the
// keyboard.
func (m *App) enterContextSubmenu(depth int, menu *ui.ContextMenuState, keyboard bool) {
	_, _, cw := m.contextMenuLevel(depth)
	if cw == nil {
		return
	}
	if _, rowY, shown := ui.ContextMenuSelection(cw); shown {
		m.openContextSubmenu(depth, rowY, menu)
		if st, _, child := m.contextMenuLevel(depth + 1); st == menu {
			if keyboard && ui.ContextMenuQuery(child) == "" {
				ui.ApplyContextMenuCursor(child, st)
			}
			m.focusContextMenuLevel(depth + 1)
		}
	}
}

// openSelectedSubmenu enters the submenu of the selected row, if it has one.
func (m *App) openSelectedSubmenu(depth int, cw *ui.ComponentWidget) bool {
	payload, _, ok := ui.ContextMenuSelection(cw)
	if !ok {
		return false
	}
	item, ok := payload.Item()
	if !ok || item.Disabled || item.Submenu == nil {
		return false
	}
	if payload.FlatIdx >= 0 {
		payload.Menu.Cursor = payload.FlatIdx
	}
	m.enterContextSubmenu(depth, item.Submenu, true)
	return true
}

// handleContextMenuKey routes a key to the active level. Up and Down move,
// Enter activates, Right or Enter enters a submenu, Left or Esc returns to
// the previous level, and Esc on the first level closes the menu. A level
// with a search field first clears its text on Esc.
func (m *App) handleContextMenuKey(msg tea.KeyPressMsg) tea.Cmd {
	return m.contextMenuInput(msg)
}

// contextMenuInput sends keys and pastes to the active level.
func (m *App) contextMenuInput(msg tea.Msg) tea.Cmd {
	depth := m.activeContextMenuDepth()
	st, fw, cw := m.contextMenuLevel(depth)
	if st == nil {
		m.closeContextMenu()
		return nil
	}
	host := cw.Host()
	searchable := st.Searchable()
	beforeFocus, beforeQuery := host.Focused(), ui.ContextMenuQuery(cw)
	key, _ := msg.(tea.KeyPressMsg)
	list := ui.ContextMenuList(cw)
	if beforeQuery == "" && (list.SelectedIndex() >= 0 || key.Code != tea.KeyDown && key.Code != tea.KeyUp) {
		// The level's own rows show; its cursor is the selection.
		ui.ApplyContextMenuCursor(cw, st)
	}
	beforeSelection, _ := list.Selected()
	var result ui.EventResult
	switch input := msg.(type) {
	case tea.KeyPressMsg:
		switch input.Code {
		case tea.KeyEsc:
			if searchable {
				if result = host.Deliver(ui.ContextMenuFilterID, msg); result.Handled {
					host.Focus(ui.ContextMenuFilterID)
					break
				}
			}
			m.closeContextMenuLevels(depth)
			return nil
		case tea.KeyLeft:
			if depth > 0 && beforeQuery == "" {
				m.closeContextMenuLevels(depth)
				return nil
			}
			result = host.Handle(msg)
		case tea.KeyRight:
			if (beforeQuery == "" || host.Focused() != ui.ContextMenuFilterID) && m.openSelectedSubmenu(depth, cw) {
				return nil
			}
			result = host.Handle(msg)
		case tea.KeyUp, tea.KeyDown, tea.KeyPgUp, tea.KeyPgDown, tea.KeyEnter:
			result = host.Deliver(ui.ContextMenuListID, msg)
		case tea.KeyTab:
			if !searchable {
				return nil
			}
			if host.Focused() == ui.ContextMenuFilterID {
				host.Focus(ui.ContextMenuListID)
			} else {
				host.Focus(ui.ContextMenuFilterID)
			}
		case tea.KeyHome, tea.KeyEnd:
			result = host.Handle(msg)
		default:
			if !searchable {
				return nil
			}
			if input.Text != "" {
				host.Focus(ui.ContextMenuFilterID)
			}
			result = host.Handle(msg)
		}
	case tea.PasteMsg:
		if !searchable {
			return nil
		}
		host.Focus(ui.ContextMenuFilterID)
		result = host.Handle(msg)
	}
	ui.SyncContextMenuCursor(cw, st)
	// A submenu belongs to the row that opened it and to the old results.
	afterSelection, _ := list.Selected()
	if beforeQuery != ui.ContextMenuQuery(cw) || beforeSelection.ID != afterSelection.ID {
		m.closeContextMenuLevels(depth + 1)
	}
	if beforeQuery != ui.ContextMenuQuery(cw) {
		m.fitContextMenuResults(depth)
	}
	if result.Invalidate != 0 || beforeFocus != host.Focused() {
		fw.MarkContentDirty()
	}
	if result.Action != nil && result.Action.ID == ui.ActionTextPaste {
		target, _ := result.Action.Payload.(ui.ClipboardPasteTarget)
		deliver := nativePasteDelivery(target, func(pasted ui.EventResult) tea.Cmd {
			if current, popup, _ := m.contextMenuLevel(depth); current == st && popup == fw {
				m.fitContextMenuResults(depth)
			}
			fw.MarkContentDirty()
			return pasted.Cmd
		}, host)
		return tea.Batch(result.Cmd, m.beginNativeClipboardPaste(target, fw, deliver))
	}
	m.activateContextMenuRow(depth, result.Action, true)
	return result.Cmd
}

// clickContextMenu routes a window-local left click on a level.
func (m *App) clickContextMenu(depth, localX, localY int) tea.Cmd {
	st, fw, cw := m.contextMenuLevel(depth)
	if st == nil {
		return nil
	}
	m.focusContextMenuLevel(depth)
	if payload, ok := ui.ContextMenuChevronAt(cw, localX, localY); ok {
		ui.SelectContextMenuRowAt(cw, localX, localY)
		ui.SyncContextMenuCursor(cw, st)
		fw.MarkContentDirty()
		item, _ := payload.Item()
		m.enterContextSubmenu(depth, item.Submenu, false)
		return nil
	}
	before := ui.ContextMenuQuery(cw)
	res := cw.Host().Handle(tea.MouseClickMsg{X: localX, Y: localY, Button: tea.MouseLeft})
	if res.Invalidate != 0 {
		fw.MarkContentDirty()
	}
	if before != ui.ContextMenuQuery(cw) {
		ui.SyncContextMenuCursor(cw, st)
		m.closeContextMenuLevels(depth + 1)
		m.fitContextMenuResults(depth)
		return res.Cmd
	}
	if res.Action == nil && ui.SelectContextMenuRowAt(cw, localX, localY) {
		// The frame padding beside a row belongs to the row.
		fw.MarkContentDirty()
		if payload, _, ok := ui.ContextMenuSelection(cw); ok {
			ui.SyncContextMenuCursor(cw, st)
			m.activateContextMenuItem(depth, payload, false)
			return res.Cmd
		}
	}
	ui.SyncContextMenuCursor(cw, st)
	m.activateContextMenuRow(depth, res.Action, false)
	return res.Cmd
}

// hoverContextMenu follows the pointer over a level: the row under it is
// selected, its level gets the keyboard, and its submenu opens beside it.
// A row without a submenu closes the deeper levels.
func (m *App) hoverContextMenu(depth, localX, localY int) {
	st, fw, cw := m.contextMenuLevel(depth)
	if st == nil {
		return
	}
	host := cw.Host()
	oldHover := host.Hovered()
	result := host.Handle(tea.MouseMotionMsg{X: localX, Y: localY})
	if result.Invalidate != 0 || oldHover != host.Hovered() {
		fw.MarkContentDirty()
	}
	payload, rowY, ok := ui.ContextMenuRowAt(cw, localX, localY)
	if !ok || payload.FlatIdx < 0 {
		return
	}
	ui.SelectContextMenuRowAt(cw, localX, localY)
	fw.MarkContentDirty()
	ui.SyncContextMenuCursor(cw, st)
	if m.menus.active != depth {
		m.focusContextMenuLevel(depth)
		fw.MarkContentDirty()
	}
	if item, ok := payload.Item(); ok && item.Submenu != nil && !item.Disabled {
		m.openContextSubmenu(depth, rowY, item.Submenu)
		return
	}
	m.closeContextMenuLevels(depth + 1)
}

// registerContextMenuHandlers routes pointer input on every level.
func (m *App) registerContextMenuHandlers(oh *ui.OverlayHost) {
	for depth := 0; depth <= contextMenuMaxDepth; depth++ {
		oh.RegisterContentHandler(ui.ContextMenuLevelID(depth), func(_ *ui.OverlayHost, _ *wm.FloatingWindow, localX, localY int, _ tea.Msg) tea.Cmd {
			return m.clickContextMenu(depth, localX, localY)
		})
		oh.RegisterHoverHandler(ui.ContextMenuLevelID(depth), func(_ *ui.OverlayHost, _ *wm.FloatingWindow, localX, localY int, _ tea.MouseButton) {
			m.hoverContextMenu(depth, localX, localY)
		})
	}
}
