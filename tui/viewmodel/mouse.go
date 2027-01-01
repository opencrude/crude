package viewmodel

import (
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/agentrail"
	"crude/tui/screens/launcher"
	"crude/tui/screens/shellterm"
	"crude/tui/ui"
	"crude/tui/wm"
)

// shellRegion classifies a screen point for VIEWMODEL POLICY only (focus
// stack updates, editor focus policy, status row, context menus). Actual
// pointer targeting happens in the root Host hit tree; these regions never
// translate coordinates. Sidebar divider drag is Host pointer capture on
// ui.SplitDivider, not a viewmodel-owned resize mode.
type shellRegion int

const (
	regionNone shellRegion = iota
	regionSidebar
	regionTabBar
	regionSessionDeck
	regionTermDock
	regionEditor
	regionInput
	regionChat
	regionLauncher
)

func (m *App) classifyShellRegion(x, y int, isWheel bool) shellRegion {
	if m.detailsAt(x, y) {
		return regionNone
	}
	if m.terminals.dockRect.Contains(x, y) {
		return regionTermDock
	}

	if x < m.sidebarHitWidth() {
		return regionSidebar
	}
	if g := m.panes.paneAt(x, y); g != nil {
		if y < g.body.Y {
			return regionTabBar
		}
		if g.deck.Contains(x, y) {
			return regionSessionDeck
		}
		if g.editor.Contains(x, y) {
			return regionEditor
		}
		if g.view != nil && g.view.markdown != nil && g.screen(g.view.markdown.PreviewRect()).Contains(x, y) {
			return regionEditor
		}
		if g.view != nil && g.view.notebook != nil && !g.view.notebookSource {
			if rect, ok := m.screenRectOf(g.view.notebook.ID()); ok && rect.Contains(x, y) {
				return regionEditor
			}
		}
		if g.input.Contains(x, y) {
			return regionInput
		}
		if g.chat.Contains(x, y) {
			return regionChat
		}
		if m.launcherHostVisible() {
			return regionLauncher
		}
		return regionNone
	}

	if !isWheel && m.tabBarVisible() {
		top := m.chromeTopRow()
		if y >= top-2 && y < top {
			return regionTabBar
		}
	}

	layout := m.computeLayout()
	if m.sessions.deckRect.Contains(x, y) {
		return regionSessionDeck
	}

	if m.isEditorActive() {
		if y >= layout.ChatAreaTop && y < layout.ChatAreaTop+m.chat.areaHeight {
			return regionEditor
		}
	}

	// Launcher screen: no agents, no editor, but a launcher is active.
	// The launcher fills the main content area (same Y range as the
	// editor/chat area). Clicks OUTSIDE this Y range (e.g. on the
	// input bar at the bottom) fall through to the input/chat
	// regions below; the launcher must NOT steal those clicks.
	// The file tree (sidebar) is already handled above (regionSidebar
	// check), so the launcher never interferes with it.
	if m.AgentView.VisibleCount() == 0 && m.EditorState.ActiveView == "" && m.launcher.screen != nil {
		if y >= layout.ChatAreaTop && y < layout.ChatAreaTop+m.chat.areaHeight {
			return regionLauncher
		}
		// Fall through: clicks below the chat area go to the input
		// region (so the user can still type / to filter).
	}

	if m.AgentView.VisibleCount() == 0 && m.EditorState.ActiveView == "" {
		return regionInput
	}

	if m.OverlayState.IsChat() {
		if !m.composer.rect.Empty() && y >= m.composer.rect.Y {
			return regionInput
		}
		inputStartLine := m.chat.areaHeight + m.chromeTopRow() + m.sessions.deckRect.H
		if y >= inputStartLine {
			return regionInput
		}
	}

	return regionChat
}

// handleShellPointer routes one pointer message through the root Host.
// The host hit-tests the shell tree, computes local coordinates from the
// layout geometry, and manages capture for drags.
func (m *App) handleShellPointer(msg tea.Msg) tea.Cmd {
	if m.rootHost == nil {
		return nil
	}
	res := m.rootHost.Handle(msg)
	return tea.Batch(res.Cmd, m.applyHostPointerActions(res))
}

// applyHostPointerActions routes a host action and returns its command.
// Dropping the command here silently broke mouse-activated sidebar items
// (their state changed but the follow-up command never ran).
func (m *App) applyHostPointerActions(res ui.EventResult) tea.Cmd {
	if res.Action == nil {
		return nil
	}
	return m.handleHostAction(res.Action)
}

// minSidebarWidth holds an icon and a word that a person can still read. The key
// of the sidebar hides it.
const minSidebarWidth = 20

func (m *App) setSidebarWidth(w int) {
	if m.Tree == nil {
		return
	}
	w = max(w, minSidebarWidth)
	maxW := max(m.width/2, minSidebarWidth)
	if w > maxW {
		w = maxW
	}
	if m.Tree.Width == w {
		return
	}
	m.setTreeWidth(w)
}

func (m *App) routeInputMouse(msg tea.Msg) []tea.Cmd {
	var cmds []tea.Cmd
	canType := false
	if n := m.AgentView.ActiveNode(); n != nil && n.State != nil {
		canType = !n.State.Completed && n.State.IsActive()
	}
	updated, cmd, evt := m.composer.input.Update(m.inputLocalMouse(msg), canType && !m.OverlayState.IsBlocking(), m.OverlayState.IsBlocking())
	m.composer.input = updated
	if cmd != nil {
		cmds = append(cmds, cmd)
	}
	cmds = append(cmds, m.handleInputEvent(evt)...)
	return cmds
}

// inputLocalMouse converts a screen-absolute mouse message to shellinput-local
// coordinates using the input screen's rect from the root Host hit tree (one
// geometry source). The input model maps the local Y to a text position.
func (m *App) inputLocalMouse(msg tea.Msg) tea.Msg {
	if m.rootHost == nil {
		return msg
	}
	r, ok := m.screenRectOf(m.composer.screen.ID())
	if !ok || r.Empty() {
		return msg
	}
	return translateMouseDelta(msg, -r.X, -r.Y)
}

// translateMouseDelta shifts a mouse message's coordinates by (dx, dy).
func translateMouseDelta(msg tea.Msg, dx, dy int) tea.Msg {
	switch mm := msg.(type) {
	case tea.MouseClickMsg:
		mouse := mm.Mouse()
		return tea.MouseClickMsg{X: mouse.X + dx, Y: mouse.Y + dy, Button: mm.Button, Mod: mm.Mod}
	case tea.MouseMotionMsg:
		mouse := mm.Mouse()
		return tea.MouseMotionMsg{X: mouse.X + dx, Y: mouse.Y + dy, Button: mm.Button, Mod: mm.Mod}
	case tea.MouseReleaseMsg:
		mouse := mm.Mouse()
		return tea.MouseReleaseMsg{X: mouse.X + dx, Y: mouse.Y + dy, Button: mm.Button, Mod: mm.Mod}
	case tea.MouseWheelMsg:
		return tea.MouseWheelMsg{X: mm.X + dx, Y: mm.Y + dy, Button: mm.Button, Mod: mm.Mod}
	}
	return msg
}

func (m *App) dispatchMouseClick(msg tea.MouseClickMsg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd
	mouse := msg.Mouse()

	// Right-click is handled separately: it always shows a context
	// menu (or dismisses an existing one) and never affects the
	// focus or current selection state.
	if msg.Button == tea.MouseRight {
		return m.dispatchMouseRightClick(msg)
	}

	// A press ends a resting pointer's documentation question. Clicking the
	// card itself focuses it; a click elsewhere closes it as an outside click.
	m.lsp.retirePointerHover()

	// Click-outside handling for all popups. Check every open popup:
	// if the click missed it, act based on its click-outside behavior.
	if m.handlePopupClickOutside(msg) {
		return m, nil // modal popup: suppress the click entirely
	}

	if m.windowManager != nil {
		if hitWin := m.windowManager.HandleMouse(msg); hitWin != nil {
			if hitWin.Closable() && hitWin.IsOnCloseButton(mouse.X, mouse.Y) {
				return m, m.closePopupWindowByID(hitWin.ID)
			}
			if m.windowManager.IsDragging() {
				return m, tea.Batch(cmds...)
			}
			if group, ok := paneGroupFromOverlay(ui.OverlayID(hitWin.ID)); ok && m.Win.IsFloating(group) {
				m.activatePaneWindow(group)
			}
			if cmd := m.handlePopupContentClick(hitWin, msg); cmd != nil {
				cmds = append(cmds, cmd)
			}
			// Mark popup content dirty so the click effect is rendered.
			hitWin.MarkContentDirty()
			return m, tea.Batch(cmds...)
		}
	}
	// Header controls are app chrome, not the sidebar/chat beneath their X
	// coordinate. Inspecting the link must retain the draft's keyboard owner.
	if m.headerScreen != nil {
		if rect, ok := m.screenRectOf(m.headerScreen.ID()); ok && rect.Contains(mouse.X, mouse.Y) {
			defer m.syncRootFocus()
			return m, m.handleShellPointer(msg)
		}
	}
	if button, ok := m.rootHost.ScreenRect(agentrail.DetailsID); ok && button.Contains(mouse.X, mouse.Y) {
		defer m.syncRootFocus()
		return m, m.handleShellPointer(msg)
	}
	if m.detailsAt(mouse.X, mouse.Y) {
		return m, m.handleShellPointer(msg)
	}
	if m.detailsFocused() {
		m.leaveDetails()
	}
	previousSession := m.ActiveSession
	m.activatePaneAt(mouse.X, mouse.Y)

	region := m.classifyShellRegion(mouse.X, mouse.Y, false)

	switch region {
	case regionEditor:
		m.unfocus()
		cmd := m.handleShellPointer(msg)
		m.updateDiagHoverPopup()
		return m, cmd

	case regionSessionDeck:
		m.setTermDockFocused(false)
		m.FocusStack.Clear()
		m.setSessionDeckFocused(true)
		return m, m.handleShellPointer(msg)

	case regionTermDock:
		m.setSessionDeckFocused(false)
		m.setTermDockFocused(true)
		m.FocusStack.Clear()
		return m, m.handleShellPointer(msg)
	}

	// Focus-stack policy for interactive shell regions. Runs before the
	// root host routes the click so the stack and the host focus agree
	// by the next frame's syncRootFocus.
	switch region {
	case regionSidebar:
		m.setSessionDeckFocused(false)
		m.setTermDockFocused(false)
		m.FocusStack.Clear()
		m.FocusStack.Push(FocusTree)
	case regionTabBar:
		// A pointer selection/close commits the operation; it is not entry
		// into keyboard strip navigation. Host focuses the hit control while
		// dispatching, then the selected content takes focus back.
		m.unfocus()
		defer m.syncRootFocus()
	case regionChat:
		// Click-away dismisses the current draft's range, not a different
		// session's saved range just restored by activating its pane.
		if m.ActiveSession == previousSession {
			m.composer.input.ClearInputSelection()
		}
		m.unfocus()
	case regionInput:
		m.unfocus()
	case regionLauncher:
		m.setSessionDeckFocused(false)
		m.setTermDockFocused(false)
		// A prior sidebar click leaves FocusTree on the policy stack. The
		// root Host correctly focuses the clicked launcher search field, but
		// focusTarget would otherwise route the next key back into the file
		// filter. Clear that stale policy owner before Host pointer routing.
		m.FocusStack.Clear()
		m.LastInteractionTime = time.Now()
	}

	res := m.rootHost.Handle(msg)
	if region == regionTabBar {
		// Restore content before activation can open a decision modal and
		// capture its return focus. The Host's temporary pointer focus must
		// never become that modal's saved keyboard owner.
		m.syncRootFocus()
	}
	if cmd := m.applyHostPointerActions(res); cmd != nil {
		cmds = append(cmds, cmd)
	}
	if res.Cmd != nil {
		cmds = append(cmds, res.Cmd)
	}

	if region == regionNone && m.FocusStack.Top() == FocusTree && mouse.X >= m.sidebarHitWidth() {
		m.FocusStack.Pop()
	}

	return m, tea.Batch(cmds...)
}

func (m *App) dispatchMouseWheel(msg tea.MouseWheelMsg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd
	// The card scrolls without taking focus; any other scroll moves the
	// source under it, so a passive card and a resting question end.
	if m.windowManager == nil || !m.isSymbolHoverWindow(m.windowManager.WindowAt(msg.X, msg.Y)) {
		m.dismissPointerHover()
	}

	if m.windowManager != nil {
		if hitWin := m.windowManager.HandleMouseWheel(msg); hitWin != nil {
			m.setWheelHost(windowContentHost(hitWin))
			if cmd := m.forwardEventToWindowContent(hitWin, msg); cmd != nil {
				cmds = append(cmds, cmd)
			}
			hitWin.MarkContentDirty()
			return m, tea.Batch(cmds...)
		}
		for _, fw := range m.windowManager.Windows() {
			if fw.Visible() && fw.Modal() {
				m.setWheelHost(nil)
				return m, nil
			}
		}
	}
	m.setWheelHost(m.rootHost)
	region := m.classifyShellRegion(msg.X, msg.Y, true)
	switch region {
	case regionSidebar:
		return m, m.handleShellPointer(msg)

	case regionEditor:
		return m, m.handleShellPointer(msg)

	case regionSessionDeck:
		return m, m.handleShellPointer(msg)

	case regionLauncher:
		res := m.rootHost.Handle(msg)
		m.LastInteractionTime = time.Now()
		return m, res.Cmd

	default:
		// Chat (and anything else in the shell tree) scrolls through the
		// root host hit-test; unhandled wheel stays unhandled.
		return m, m.handleShellPointer(msg)
	}
}

func (m *App) setWheelHost(host *ui.Host) {
	if m.wheelHost == host {
		return
	}
	if m.wheelHost != nil {
		m.wheelHost.ResetWheelGesture()
	}
	if host != nil {
		host.ResetWheelGesture()
	}
	m.wheelHost = host
}

func (m *App) dispatchMouseMotion(msg tea.MouseMotionMsg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd
	mouse := msg.Mouse()
	if press := m.panes.menuPress; press != nil && (mouse.X != press.X || mouse.Y != press.Y) {
		m.panes.menuPress = nil // a drag
	}

	if m.windowManager != nil {
		m.windowManager.HandleMouseMotion(msg)
		if m.windowManager.IsDragging() {
			return m, tea.Batch(cmds...)
		}
		// Track the resize-edge hover so the frame chrome can highlight
		// exactly which border a press will drag. Clear the highlight when
		// the pointer leaves a window or its edges.
		hit := m.windowManager.WindowAt(mouse.X, mouse.Y)
		for _, fw := range m.windowManager.Windows() {
			if !fw.Visible() || !fw.Focusable() {
				continue
			}
			if fw == hit && fw.Resizable() {
				fw.SetHoverEdge(fw.HitTestEdge(mouse.X, mouse.Y))
			} else if fw.HoverEdge() != wm.EdgeNone {
				fw.SetHoverEdge(wm.EdgeNone)
			}
		}
	}
	// Root-host pointer capture: drags (chat selection, scrollbar thumbs,
	// split dividers, input selection, deck gutters) continue outside their
	// original bounds until release, using one capture service for the whole shell.
	if m.rootHost != nil && m.rootHost.HasPointerCapture() {
		m.clearPlanHover()
		m.clearConnectionHover()
		res := m.rootHost.Handle(msg)
		if cmd := m.applyHostPointerActions(res); cmd != nil {
			cmds = append(cmds, cmd)
		}
		if res.Cmd != nil {
			cmds = append(cmds, res.Cmd)
		}
		return m, tea.Batch(cmds...)
	}

	if m.routeConnectionHoverMotion(msg) {
		return m, tea.Batch(cmds...)
	}
	if m.routePlanHoverMotion(msg) {
		return m, tea.Batch(cmds...)
	}
	// A drag that began in a window (editor selection, scrollbar) follows the
	// pointer outside it until release, as root-host capture does.
	if fw := m.capturingWindow(); fw != nil {
		if cmd := m.forwardEventToWindowContent(fw, msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
		return m, tea.Batch(cmds...)
	}
	if m.windowManager != nil {
		// Hover uses the same z-order authority as click and wheel; creation
		// order can differ after a user raises an older pane window.
		if fw := m.windowManager.WindowAt(mouse.X, mouse.Y); fw != nil {
			if m.chat.screen != nil {
				m.chat.screen.ClearPaneGutterHover()
			}
			m.clearEditorPointer()
			if m.rootHost != nil && !isContextMenuWindow(fw.ID) {
				// The control below the window no longer has the pointer. The
				// control of an open menu keeps its highlight.
				m.rootHost.SetHovered(ui.RootID)
			}
			if m.isSymbolHoverWindow(fw) {
				m.symbolHoverPointerOnCard()
			} else {
				cmds = append(cmds, m.symbolHoverPointerLeft())
			}
			m.handlePopupContentHover(fw, mouse.X, mouse.Y, mouse.Button)
			return m, tea.Batch(cmds...)
		}
	}
	region := m.classifyShellRegion(mouse.X, mouse.Y, true)
	if region != regionChat && m.chat.screen != nil {
		m.chat.screen.ClearPaneGutterHover()
	}
	if region != regionEditor || !m.isEditorActive() {
		m.clearEditorPointer()
		cmds = append(cmds, m.symbolHoverPointerLeft())
	}

	// The root Host is the one hover authority for every shell region (dock,
	// header, footer and launcher included); motion is presentation-coalesced
	// by the frame gate, so routing it everywhere costs no extra frames.
	switch region {
	case regionEditor:
		if m.isEditorActive() {
			cmd := m.handleShellPointer(msg)
			hover := m.symbolHoverPointerMoved()
			m.updateDiagHoverPopup()
			return m, tea.Batch(cmd, hover)
		}
	case regionInput, regionChat:
		if m.composer.input.InputDragging() {
			return m, tea.Batch(m.routeInputMouse(msg)...)
		}
	case regionLauncher:
		m.LastInteractionTime = time.Now()
	}
	if region != regionSidebar && m.Tree.Model != nil {
		m.Tree.Model.Hover.Clear()
	}
	if region != regionTabBar {
		m.Win.Hover.Clear()
	}
	if region != regionEditor {
		m.clearDiagHoverPopup()
	}
	return m, tea.Batch(append(cmds, m.handleShellPointer(msg))...)
}

// capturingWindow is the window whose content host holds pointer capture.
func (m *App) capturingWindow() *wm.FloatingWindow {
	if m.windowManager == nil {
		return nil
	}
	windows := m.windowManager.Windows()
	for _, window := range slices.Backward(windows) {
		if host := windowContentHost(window); host != nil && host.HasPointerCapture() {
			return window
		}
	}
	return nil
}

// windowContentHost returns the component Host behind a floating window's
// content: a WindowFrame body or a ComponentWidget overlay.
func windowContentHost(fw *wm.FloatingWindow) *ui.Host {
	if fw == nil {
		return nil
	}
	switch content := fw.Content.(type) {
	case *ui.WindowFrameWidget:
		return content.Host()
	case *ui.ComponentWidget:
		return content.Host()
	}
	return nil
}

// pointerReleaseWindow returns the floating window that owns a release: the
// one whose content Host captured the pointer (passive popovers capture drags
// without ever taking focus), else the focused window.
func (m *App) pointerReleaseWindow() *wm.FloatingWindow {
	if fw := m.capturingWindow(); fw != nil {
		return fw
	}
	return m.windowManager.Focused()
}

func (m *App) dispatchMouseRelease(msg tea.MouseReleaseMsg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd
	mouse := msg.Mouse()

	if press := m.panes.menuPress; press != nil {
		m.panes.menuPress = nil
		_, released := m.dispatchMouseRelease(msg)
		if mouse.X != press.X || mouse.Y != press.Y {
			return m, released
		}
		_, menu := m.openPointerMenu(*press)
		return m, tea.Batch(released, menu)
	}

	if m.windowManager != nil {
		released := m.windowManager.HandleMouseRelease(msg)
		// If a drag or resize just ended, don't forward the release event to content.
		// The content never received the initial click (dispatchMouseClick returns
		// early when IsDragging()), so forwarding a stray release would confuse it.
		if released == nil {
			if fw := m.pointerReleaseWindow(); fw != nil {
				host := windowContentHost(fw)
				owned := host != nil && host.HasPointerCapture()
				if cmd := m.forwardEventToWindowContent(fw, msg); cmd != nil {
					cmds = append(cmds, cmd)
				}
				if owned {
					// The window owned this gesture; the shell beneath never saw
					// its press and must not receive its release.
					return m, tea.Batch(cmds...)
				}
			}
		}
	}
	// Root-host capture release: ends drags (chat selection, scrollbar,
	// split dividers, input selection, deck gutters) wherever the pointer is.
	if m.rootHost != nil && m.rootHost.HasPointerCapture() {
		res := m.rootHost.Handle(msg)
		if cmd := m.applyHostPointerActions(res); cmd != nil {
			cmds = append(cmds, cmd)
		}
		if res.Cmd != nil {
			cmds = append(cmds, res.Cmd)
		}
		return m, tea.Batch(cmds...)
	}

	region := m.classifyShellRegion(mouse.X, mouse.Y, false)

	switch region {
	case regionSessionDeck:
		return m, tea.Batch(append(cmds, m.handleShellPointer(msg))...)

	case regionEditor:
		cmd := m.handleShellPointer(msg)
		if cmd != nil {
			cmds = append(cmds, cmd)
		}
		return m, tea.Batch(cmds...)

	case regionInput:
		if m.composer.input.InputDragging() {
			cmds = append(cmds, m.routeInputMouse(msg)...)
			return m, tea.Batch(cmds...)
		}
		return m, tea.Batch(append(cmds, m.handleShellPointer(msg))...)

	case regionLauncher:
		if m.launcherHostVisible() {
			return m, tea.Batch(append(cmds, m.handleShellPointer(msg))...)
		}
		return m, tea.Batch(cmds...)

	case regionChat:
		if m.composer.input.InputDragging() {
			cmds = append(cmds, m.routeInputMouse(msg)...)
			return m, tea.Batch(cmds...)
		}
		return m, tea.Batch(append(cmds, m.handleShellPointer(msg))...)
	}

	return m, tea.Batch(cmds...)
}

// dispatchMouseRightClick shows a context menu appropriate to the
// region the user clicked. If a context menu is already open, the
// second right-click closes it (so the user can dismiss with the
// same gesture). Otherwise the menu opens at the cursor with
// region-aware items.
func (m *App) dispatchMouseRightClick(msg tea.MouseClickMsg) (tea.Model, tea.Cmd) {
	mouse := msg.Mouse()

	// If a context menu is already open, close it and return.
	if m.windowManager != nil {
		if fw := m.windowManager.Window(string(ui.OverlayContextMenu)); fw != nil {
			if m.workspaceSwitcherVisible() && fw.ContainsPoint(mouse.X, mouse.Y) {
				_, _, frame := m.contextMenuLevel(0)
				x, y := fw.Position()
				if row, _, ok := ui.ContextMenuRowAt(frame, mouse.X-x, mouse.Y-y); ok && row.SectionIdx == 0 {
					if item, valid := row.Item(); valid && item.ID != "" {
						m.closeContextMenu()
						return m, m.openContextMenuState(mouse, m.workspaceResourceMenu(launcher.WorkspaceEntry{Name: item.Label, Path: item.ID}))
					}
				}
			}
			m.closeContextMenu()
			return m, nil
		}
	}
	if (m.rootHost != nil && m.rootHost.HasPointerCapture()) || m.capturingWindow() != nil {
		return m, nil
	}

	// Tab commands are anchored to the strip under the pointer. Opening
	// their menu does not activate the tab or raise its pane window.
	if st := m.buildTabBarContextMenu(mouse); st != nil {
		if m.windowManager != nil {
			for _, fw := range m.windowManager.Windows() {
				if fw.Visible() && fw.Modal() {
					return m, nil
				}
			}
		}
		return m, m.openContextMenuState(mouse, st)
	}

	// A menu is a read of the pointer target. Do not start a window drag,
	// move the caret or raise a different reader just to read the selection.
	if m.windowManager != nil {
		if m.windowManager.IsDragging() {
			return m, nil
		}
	}
	if cmd, handled := m.sceneRightPress(msg); handled {
		m.panes.menuPress = &msg
		return m, cmd
	}
	return m.openPointerMenu(msg)
}

// openPointerMenu opens the context menu of what is at a right press.
func (m *App) openPointerMenu(msg tea.MouseClickMsg) (tea.Model, tea.Cmd) {
	mouse := msg.Mouse()
	if m.windowManager != nil {
		if hitWin := m.windowManager.WindowAt(mouse.X, mouse.Y); hitWin != nil {
			if hitWin == m.details.drawer {
				return m, m.detailsMouseMenu(mouse)
			}
			if id, ok := ui.TerminalIDFromOverlay(ui.OverlayID(hitWin.ID)); ok {
				m.openTerminalContextMenu(id, mouse)
				return m, nil
			}
			return m, m.openContextMenuState(mouse, m.windowPointerMenu(hitWin, msg))
		}
		for _, fw := range m.windowManager.Windows() {
			if fw.Visible() && fw.Modal() {
				return m, nil
			}
		}
	}
	if m.detailsAt(mouse.X, mouse.Y) {
		return m, m.detailsMouseMenu(mouse)
	}
	if m.errandRect().Contains(mouse.X, mouse.Y) {
		return m, m.openErrandMenu()
	}
	if st := m.settingsMenuAt(m.rootHost, mouse.X, mouse.Y); st != nil {
		return m, m.openContextMenuState(mouse, st)
	}
	m.activatePaneAt(mouse.X, mouse.Y)
	// A session deck panel covers the chat: a right-click inside it belongs to
	// the panel's own controls (question write-ins), never to the message rows
	// painted behind it.
	if m.sessions.deckRect.Contains(mouse.X, mouse.Y) {
		st := m.jobsRowMenuAt(mouse)
		if hit, ok := m.deckTextClipboardHit(mouse); ok {
			st = m.textClipboardMenu("", hit)
		}
		if deck := m.activeSessionDeck(); deck != nil {
			st = m.withReaderSelection(st, deck.deckHost, mouse.X-m.sessions.deckRect.X, mouse.Y-m.sessions.deckRect.Y)
		}
		return m, m.openContextMenuState(mouse, st)
	}
	if screen, ok := m.activePanelTabContent().(*shellterm.Screen); ok {
		if r, mounted := m.hostFor(screen.ID()).ScreenRect(screen.ID()); mounted && r.Contains(mouse.X, mouse.Y) {
			m.openTerminalContextMenu(screen.TermID(), mouse)
			return m, nil
		}
	}

	if view := m.activeGitReview(); view != nil {
		if rect, ok := m.screenRectOf(view.screen.DocumentID()); ok && rect.Contains(mouse.X, mouse.Y) {
			if more := view.screen.Document().ChangeMenuAt(mouse.X-rect.X, mouse.Y-rect.Y); more != nil {
				menu := m.gitMoreMenu(*more, true)
				return m, m.openContextMenuState(mouse, m.withReaderSelection(menu, m.rootHost, mouse.X, mouse.Y))
			}
		}
	}
	if st := m.panelRowMenuAt(mouse); st != nil {
		return m, m.openContextMenuState(mouse, m.withReaderSelection(st, m.rootHost, mouse.X, mouse.Y))
	}
	if large := m.activeLargeView(); large != nil {
		if r, ok := m.rootHost.ScreenRect(large.Live().ID()); ok && r.Contains(mouse.X, mouse.Y) {
			return m, m.openContextMenuState(mouse, m.withReaderSelection(nil, m.rootHost, mouse.X, mouse.Y))
		}
	}
	if st, ok := m.pdfMenuAt(m.rootHost, mouse.X, mouse.Y); ok {
		return m, m.openContextMenuState(mouse, st)
	}
	if st, ok := m.notebookMenuAt(m.rootHost, mouse.X, mouse.Y); ok {
		return m, m.openContextMenuState(mouse, m.withReaderSelection(st, m.rootHost, mouse.X, mouse.Y))
	}
	if rail, ok := m.rootHost.ScreenRect(agentrail.ScreenID); ok && m.agentRailWidth() > 0 && rail.Contains(mouse.X, mouse.Y) {
		return m, m.openContextMenuState(mouse, m.agentRailMenu(mouse.Y-rail.Y))
	}
	region := m.classifyShellRegion(mouse.X, mouse.Y, false)
	var st *ui.ContextMenuState
	if g := m.panes.paneAt(mouse.X, mouse.Y); g != nil && m.Win.GroupActiveTab(g.id) == nil && !m.launcherHostVisible() {
		return m, m.openContextMenuState(mouse, m.paneContextMenu(g.id))
	}
	switch region {
	case regionTermDock:
		if m.terminals.dock != nil && m.terminals.dock.TerminalActive() {
			m.openTerminalContextMenu(m.terminals.dock.TerminalAt(mouse.X, mouse.Y), mouse)
			return m, nil
		}
	case regionEditor:
		st = m.buildEditorContextMenu(mouse)
	case regionSidebar:
		st = m.buildActivityRegionContextMenu(mouse)
	case regionInput:
		st = m.buildInputContextMenu(mouse)
	case regionChat:
		st = m.buildChatContextMenu(mouse)
	case regionLauncher:
		st = m.buildLauncherContextMenu(mouse)
	default:
		st = nil
	}
	// Any text control under the pointer (tree filter, launcher search,
	// activity filter, question-deck write-in) offers the same whole-text
	// Copy/Cut, so inline inputs never need a bespoke menu builder.
	if hit, ok := m.shellTextClipboardHit(mouse); ok {
		if st == nil {
			st = &ui.ContextMenuState{Title: "Text"}
		}
		st.Sections = append(st.Sections, m.textClipboardMenuSection(hit))
	}
	st = m.withReaderSelection(st, m.rootHost, mouse.X, mouse.Y)
	open := m.openContextMenuState(mouse, st)
	if region == regionSidebar && m.activity.view == activityFiles && st != nil && st == m.LastContextMenu {
		if node := m.treeNodeUnderMouse(mouse); node != nil && !node.IsDir {
			return m, tea.Batch(open, m.readLFSMenu(st, node.Path))
		}
	}
	return m, open
}

// textClipboardMenu builds the popup for a text control that has no
// region-specific menu of its own (a field inside a floating window).
func (m *App) textClipboardMenu(title string, hit textClipboardHit) *ui.ContextMenuState {
	if title == "" {
		title = "Text"
	}
	st := &ui.ContextMenuState{Title: title}
	st.Sections = append(st.Sections, m.textClipboardMenuSection(hit))
	// With no selection the first item cuts the whole field. Keep Copy as
	// the safe keyboard default without changing the conventional order.
	if selected, _ := hit.target.TextSelection(); selected == "" && hit.target.TextEditable() && !hit.target.TextSecret() && hit.target.TextValue() != "" {
		st.Cursor = 1
	}
	return st
}

// openContextMenuState measures, positions, and opens a context menu popup at
// the pointer. A nil or empty state is a no-op.
func (m *App) openContextMenuState(mouse tea.Mouse, st *ui.ContextMenuState) tea.Cmd {
	cmd := m.openContextMenuPlaced(st, func(w, h int) (int, int) {
		if x, ok := m.besideRail(ui.Rect{X: mouse.X, Y: mouse.Y}, w); ok {
			return m.clampShellPopupPosition(x, mouse.Y, w, h)
		}
		return m.clampShellPopupPosition(mouse.X, mouse.Y, w, h)
	})
	if mouse.Button != tea.MouseNone && st != nil && st == m.LastContextMenu {
		_, _, frame := m.contextMenuLevel(0)
		ui.ClearContextMenuCursor(frame)
	}
	return cmd
}

// openContextMenuPlaced measures and opens a menu where place puts a menu
// of that size.
func (m *App) openContextMenuPlaced(st *ui.ContextMenuState, place func(w, h int) (int, int)) tea.Cmd {
	if st == nil {
		return nil
	}
	st.Build()
	if !st.HasRows() {
		return nil
	}

	// Position the popup near the cursor without going off-screen.
	// WindowFrame + ui.List (no PopupChrome).
	st.Touch = m.touchViewer() // finger-sized rows
	st.Sheet = m.phoneChrome() // a phone shows the menu as a bottom sheet
	frame := ui.BuildContextMenuFrame(m.Theme, st)
	w, h := frame.Measure(m.width, m.height)
	if st.Searchable() {
		_, available := m.contextMenuSize(w, m.height)
		h = ui.SearchableContextMenuHeight(frame, available)
	}
	w, h = m.contextMenuSize(w, h)
	x, y := place(w, h)

	// A new root replaces the whole cascade of the previous menu.
	m.closeContextMenuLevels(1)
	fw := newContextMenuWindow(ui.OverlayContextMenu, frame, w, h, true)
	fw.SetPosition(x, y)
	m.placeMenuSheet(st, fw, frame)
	if st.Touch {
		ui.ClearContextMenuCursor(frame) // a finger has no keyboard cursor
	}
	m.menus.active = 0
	m.overlayHost.Open(ui.OverlayContextMenu, fw, ui.PopoverPolicy(true), func() {
		m.closeContextMenuLevels(1)
		m.menus.active = 0
		m.menus.placeRoot = nil
		m.LastContextMenu = nil
		if st.OnClose != nil {
			st.OnClose()
		}
	})
	m.LastContextMenu = st
	m.menus.placeRoot = place
	// OpenedAt retained for any remaining animation consumers; WindowFrame
	// path does not animate reveal.
	m.ContextMenuOpenedAt = time.Now()
	return nil
}

// Lists scroll inside the shell; a large layout's scope menu must not extend
// offscreen or leave its final actions unreachable by pointer.
func (m *App) contextMenuSize(w, h int) (int, int) {
	insets := m.frameInsets()
	return min(w, max(1, m.width-insets.Left-insets.Right)), min(h, max(1, m.height-insets.Top-insets.Bottom))
}

// clampPopupPosition returns a (x, y) for the popup that anchors at
// the cursor but stays within the screen bounds. The popup is
// positioned so its top-left is at (mx, my); if it would extend past
// the right or bottom, it's pulled back.
func clampPopupPosition(mx, my, w, h, screenW, screenH int) (int, int) {
	x := mx
	y := my
	if x+w > screenW {
		x = screenW - w
	}
	if y+h > screenH {
		y = screenH - h
	}
	if x < 0 {
		x = 0
	}
	if y < 0 {
		y = 0
	}
	return x, y
}

// clampShellPopupPosition is clampPopupPosition with the shell frame applied:
// context menus and other anchored popups never sit on the frame cells.
func (m *App) clampShellPopupPosition(mx, my, w, h int) (int, int) {
	frame := m.frameInsets()
	bottom := m.height - frame.Bottom
	if m.framed() && frame.Bottom == 0 && h < bottom {
		bottom-- // the edge of a window needs a row of the frame below it
	}
	x, y := clampPopupPosition(mx, my, w, h, m.width-frame.Right, bottom)
	if x < frame.Left {
		x = frame.Left
	}
	if y < frame.Top {
		y = frame.Top
	}
	return x, y
}

func (m *App) panelRowMenuAt(mouse tea.Mouse) *ui.ContextMenuState {
	for _, menu := range []func(tea.Mouse) *ui.ContextMenuState{m.gitRepositoryMenuAt, m.gitChangeMenuAt, m.gitCommitMenuAt, m.gitBranchMenuAt, m.problemsMenuAt, m.statusRowMenuAt, m.memoryRowMenuAt, m.boardRowMenuAt, m.jobsRowMenuAt, m.historyRowMenuAt, m.workspaceAgentsMenuAt} {
		if state := menu(mouse); state != nil {
			return state
		}
	}
	return nil
}
