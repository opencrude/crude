package viewmodel

import (
	"context"
	"slices"
	"strings"
	"time"

	"crude/workspace/commandrun"
	"crude/workspace/terminalruntime"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/screens/shellterm"
	"crude/tui/screens/termdock"
	"crude/tui/ui"
	"crude/tui/wm"
)

const (
	defaultTermCols       = terminalruntime.DefaultCols
	defaultTermRows       = terminalruntime.DefaultRows
	defaultTermDockHeight = 12
	minTermDockHeight     = 6
	minMainAboveDock      = 8
)

// termDockTopRow is the highest row the terminal dock may occupy: the top of
// the main chrome (legacy: the sidebar's row 3).
func (m *App) termDockTopRow() int { return m.shellTopRow() }

func (m *App) termMgr() shellport.TerminalManager {
	if m == nil || m.ws == nil {
		return nil
	}
	return m.ws.TermMgr()
}

// terminalInfo applies this shell's close fence over its canonical inventory.
// Close unmounts synchronously while the core mutation and removal publication
// finish asynchronously. Neither a stale picker nor a late result may reopen it.
func (m *App) terminalInfo(id string) (terminalruntime.Info, bool) {
	if !m.terminals.closed[id] {
		if manager := m.termMgr(); manager != nil {
			return manager.Get(id)
		}
	}
	return terminalruntime.Info{}, false
}

func (m *App) terminalInfos() []terminalruntime.Info {
	if manager := m.termMgr(); manager != nil {
		return slices.DeleteFunc(manager.List(), func(info terminalruntime.Info) bool { return m.terminals.closed[info.ID] })
	}
	return nil
}

func (m *App) termDockVisible() bool {
	return m.terminals.dock != nil && m.terminals.dock.IsOpen() && m.termDockHeightClamped() > 0
}

func (m *App) termDockOwnsKeys() bool {
	return m.terminals.dockFocused && m.termDockVisible() && !m.sessionDeckCapturesInput()
}

func (m *App) terminalDockOwnsKeys() bool {
	return m.termDockOwnsKeys() && m.terminals.dock != nil && m.terminals.dock.TerminalActive()
}

func (m *App) terminalOwnsKeys() bool {
	if m.windowManager != nil {
		if fw := m.windowManager.Focused(); fw != nil {
			if ui.IsTerminalOverlay(ui.OverlayID(fw.ID)) {
				return true
			}
			if _, pane := paneGroupFromOverlay(ui.OverlayID(fw.ID)); !pane {
				return false
			}
		}
	}
	return m.terminalDockOwnsKeys() || m.mainTerminalOwnsKeys() != nil
}

func (m *App) mainTerminalOwnsKeys() *shellterm.Screen {
	if m.focusedPopup() != nil || m.termDockOwnsKeys() || m.detailsFocused() || m.focusTarget() == FocusTree || m.focusTarget() == FocusTabBar {
		return nil
	}
	screen, _ := m.activePanelTabContent().(*shellterm.Screen)
	return screen
}

func (m *App) openTerminalAsTab(id string) {
	info, ok := m.terminalInfo(id)
	if !ok || m.terminals.dock == nil {
		return
	}
	key := "terminal/" + id
	screen := m.ensureTermScreen(id, info.DisplayName())
	if m.overlayHost != nil {
		m.terminals.suppressCloseID = id
		m.overlayHost.Close(ui.TerminalOverlayID(id))
		m.terminals.suppressCloseID = ""
	}
	m.terminals.dock.Unmount(id)
	screen.SetFloating(false)
	m.terminals.dock.SetPanel(key, screen)
	m.terminals.setPlacement(id, terminalruntime.Tab)
	m.openPanelAsTab(key)
	m.runDetachedAsyncCmd(m.claimTerminalInput(id, claimMount))
}

func (m *App) termDockHeightClamped() int {
	if m.terminals.dock == nil || !m.terminals.dock.IsOpen() {
		return 0
	}
	availableH := m.height - m.chromeBottomRows() - m.termDockTopRow()
	if availableH < termdock.MinRenderableHeight {
		return 0
	}
	if m.phoneChrome() {
		// A phone panel is a whole screen of the tab bar.
		return availableH
	}
	h := m.terminals.dockHeight
	if h <= 0 {
		h = defaultTermDockHeight
	}
	maxH := m.height - m.chromeBottomRows() - minMainAboveDock
	if m.sessionDeckBlocking() {
		maxH = min(maxH, availableH-10)
		if maxH < minTermDockHeight {
			return 0
		}
	}
	if maxH < termdock.MinRenderableHeight {
		maxH = termdock.MinRenderableHeight
	}
	if maxH > availableH {
		maxH = availableH
	}
	minH := min(max(minTermDockHeight, termdock.MinRenderableHeight), maxH)
	if h < minH {
		h = minH
	}
	if h > maxH {
		h = maxH
	}
	return h
}

func (m *App) setTermDockHeight(h int) {
	m.terminals.dockHeight = max(minTermDockHeight, h)
	if m.terminals.dock != nil {
		if m.hub.heights == nil {
			m.hub.heights = make(map[string]int)
		}
		m.hub.heights[m.terminals.dock.ActivePanel()] = m.terminals.dockHeight
		m.savedViews.version++
	}
}

func (m *App) setTermDockFocused(v bool) {
	m.terminals.dockFocused = v && m.termDockVisible()
	if m.terminals.dock != nil {
		m.terminals.dock.SetFocused(m.terminals.dockFocused)
	}
}

func (m *App) ensureTermScreen(id, title string) *shellterm.Screen {
	if m.terminals.screens == nil {
		m.terminals.screens = make(map[string]*shellterm.Screen)
	}
	if s := m.terminals.screens[id]; s != nil {
		return s
	}
	if info, ok := m.terminalInfo(id); ok {
		title = info.DisplayName()
	}
	s := shellterm.New(m.Theme, id, title)
	if info, ok := m.terminalInfo(id); ok {
		s.SetInfo(info)
	}
	s.SetCommand(m.terminalCommand)
	s.SetCopy(m.clipboardCopyCommand)
	m.terminals.screens[id] = s
	return s
}

func (m *App) reportTerminalIOError(operation, id string, err error) {
	if err == nil || m.Feedback == nil {
		return
	}
	var what string
	switch operation {
	case "create":
		what = "Could not open the terminal"
	case "initialize":
		what = "Could not start the terminal"
	case "control":
		what = "Could not take control of the terminal"
	case "input":
		what = "Could not send input to the terminal"
	case "resize":
		what = "Could not resize the terminal"
	case "rename":
		what = "Could not rename the terminal"
	case "clear":
		what = "Could not clear the terminal"
	case "stream":
		what = "Could not read the terminal output"
	default:
		what = "Could not run the terminal command"
	}
	if id != "" && m.ws.Logger() != nil {
		m.ws.Logger().Error("TERMINAL", "operation_failed", "operation", operation, "id", id, "error", err.Error())
	}
	m.Feedback.NotifyFailure(what, err)
}

func (m *App) openNewTerminal() tea.Cmd {
	return m.openTerminalAt(m.ws.RootPath(), "", nil)
}

func (m *App) openTerminalAt(root, title string, validate func(context.Context) error) tea.Cmd {
	return m.openTerminalWithAccess(root, title, validate, nil)
}
func (m *App) openTerminalWithAccess(root, title string, validate func(context.Context) error, decision *commandrun.AccessDecision) tea.Cmd {
	owner := m.ws
	if !m.terminalSummonAllowed() {
		return nil
	}
	service := m.terminalService()
	if service == nil {
		if m.Feedback != nil {
			m.Feedback.NotifyError("Terminals are unavailable")
		}
		return nil
	}
	generation, controller := m.workspaces.switchGen.Load(), m.terminals.controller()
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		if validate != nil {
			if err := validate(ctx); err != nil {
				return terminalCreatedMsg{service: service, generation: generation, err: err}
			}
		}
		var info terminalruntime.Info
		var err error
		if decision != nil {
			info, err = owner.DecideShellAccess(ctx, *decision)
		} else {
			info, err = service.Create(terminalruntime.CreateOptions{CWD: root, Title: title, Cols: defaultTermCols, Rows: defaultTermRows})
		}
		if barrier, ok := service.(shellport.TerminalInventoryBarrier); err == nil && ok {
			err = barrier.AwaitInventory(ctx)
		}
		var lease terminalruntime.Lease
		if err == nil {
			lease, err = service.Acquire(info.ID, controller)
		}
		return terminalCreatedMsg{service: service, generation: generation, info: info, lease: lease, err: err}
	})
}

func (m *App) dockTerminal(id string) {
	if m.terminals.dock == nil {
		return
	}
	info, ok := m.terminalInfo(id)
	if !ok {
		return
	}
	m.dockTerminalInfo(info)
}

// Placement consumes a detached inventory value. Connected creation crosses its
// UI-applied inventory barrier before mounting; a private receipt is not a clock.
func (m *App) dockTerminalInfo(info terminalruntime.Info) {
	m.placeTerminalInDock(info, true)
}

func (m *App) placeTerminalInDock(info terminalruntime.Info, activate bool) {
	if m.terminals.dock == nil {
		return
	}
	id := info.ID
	m.releasePlacement("terminal/" + id)
	screen := m.ensureTermScreen(id, info.DisplayName())
	screen.SetInfo(info)
	screen.SetFloating(false)
	screen.SetAttention(false)
	if m.overlayHost != nil {
		m.terminals.suppressCloseID = id
		m.overlayHost.Close(ui.TerminalOverlayID(id))
		m.terminals.suppressCloseID = ""
	}
	m.terminals.setPlacement(id, terminalruntime.Docked)
	if !activate {
		m.terminals.dock.MountInactive(id, screen)
		return
	}
	m.terminals.lastUsedID = id
	m.terminals.dock.Mount(id, screen)
	m.setSessionDeckFocused(false)
	m.setTermDockFocused(true)
	m.FocusStack.Clear()
	m.runDetachedAsyncCmd(m.claimTerminalInput(id, claimMount))
}

func (m *App) promoteTerminal(id string) {
	info, ok := m.terminalInfo(id)
	if !ok {
		return
	}
	m.floatTerminalInfo(info)
}

// floatTerminalInfo opens a terminal window from an exact inventory identity.
func (m *App) floatTerminalInfo(info terminalruntime.Info) {
	id := info.ID
	m.releasePlacement("terminal/" + id)
	m.terminals.lastUsedID = id
	screen := m.ensureTermScreen(id, info.DisplayName())
	screen.SetInfo(info)
	if m.terminals.dock != nil {
		m.terminals.dock.Unmount(id)
	}
	screen.SetFloating(true)
	screen.SetAttention(false)
	m.terminals.setPlacement(id, terminalruntime.Floating)
	m.setTermDockFocused(false)
	m.openTerminalWindow(id, screen)
	m.runDetachedAsyncCmd(m.claimTerminalInput(id, claimMount))
}

func (m *App) floatingTerminalSize() (int, int) {
	w := max(48, min(m.width*70/100, 100))
	h := max(14, min(m.height*60/100, 32))
	if w > m.width-4 {
		w = max(24, m.width-4)
	}
	if h > m.height-4 {
		h = max(10, m.height-4)
	}
	return w, h
}

func (m *App) openTerminalWindow(id string, screen *shellterm.Screen) {
	if m.overlayHost == nil || screen == nil {
		return
	}
	// A floating terminal takes the keyboard. An open context menu belongs
	// to the earlier focus, so close it first; otherwise the menu stays on
	// screen and Escape reaches the terminal instead of the menu.
	if m.overlayHost.IsOpen(ui.OverlayContextMenu) {
		m.closeContextMenu()
	}
	oid := ui.TerminalOverlayID(id)
	if m.overlayHost.IsOpen(oid) {
		if fw := m.overlayHost.Window(oid); fw != nil && m.windowManager != nil {
			m.closeContextMenu() // it does not stay behind the window with the keyboard
			m.windowManager.FocusWindow(string(oid))
		}
		return
	}
	w, h := m.floatingTerminalSize()
	var body ui.Component = screen
	if view := m.commandOutputForTerminal(id); view != nil {
		body = m.commandOutputBody(view, screen)
	}
	frame := ui.NewWindowFrameWidget(
		m.Theme,
		ui.NewID(ui.RootID, string(oid)+"-frame"),
		ui.FrameWindow,
		screen.Title(),
		body,
		nil,
		true,
		w,
		h,
	)
	if frame.Frame() != nil && !screen.ReadOnly() {
		frame.Frame().KeepTab()
		frame.Frame().SetCloseGlyph(termdock.KillTerminal.ForFont(m.rootHost.Tokens().NerdFont()))
		// JetBrains-style title-bar control: dock the tool window back into
		// the panel (replaces the old in-body action bar).
		frame.Frame().SetTitleAction(termdock.DockWindow.ForFont(m.rootHost.Tokens().NerdFont()), "Dock")
		if screen.HasAttention() {
			frame.Frame().SetIcon("•")
		}
	}
	fw := wm.NewFloatingWindow(string(oid), screen.Title(), frame, w, h,
		wm.WithDecoration(true),
		wm.WithMovable(true),
		wm.WithResizable(true),
		wm.WithClosable(true),
		wm.WithFocusable(true),
		wm.WithMinSize(min(40, w), min(10, h)),
		wm.WithViewportFit(screen.ReadOnly()),
		wm.WithClickOutside(wm.ClickOutsideKeepRoute),
	)
	// The dock title action owns its title-bar cells; clicks there must not
	// start a window drag.
	if !screen.ReadOnly() {
		fw.SetTitleActionWidth(3)
	}
	m.placeWindow(fw)
	closedID := id
	m.overlayHost.Open(oid, fw, ui.DefaultOverlayPolicy(), func() {
		if m.terminals.suppressCloseID == closedID {
			return
		}
		m.closeTerminal(closedID)
	})
	if frame.Host() != nil {
		frame.Host().Focus(screen.ID())
	}
}

func (m *App) focusTerminal(id string) {
	info, ok := m.terminalInfo(id)
	if !ok {
		return
	}
	if m.terminals.placement(id) == terminalruntime.Tab && m.revealPlacedPanel("terminal/"+id) {
		return
	}
	if m.terminals.placement(info.ID) == terminalruntime.Floating {
		oid := ui.TerminalOverlayID(id)
		if !m.overlayHost.IsOpen(oid) {
			m.promoteTerminal(id)
			return
		}
		if m.windowManager != nil {
			m.windowManager.FocusWindow(string(oid))
			m.setFloatingTerminalAttention(id, false)
		}
		return
	}
	m.dockTerminal(id)
}

func (m *App) closeTerminal(id string) {
	if id == "" {
		return
	}
	m.unmountTerminal(id)
	if service := m.terminalService(); service != nil {
		m.runDetachedAsyncCmd(func() tea.Msg { service.Close(id); return nil })
	}
}

// unmountTerminal drops shell state when this view closes or the core removes
// the terminal. It never writes to the core.
func (m *App) unmountTerminal(id string) {
	m.forgetCommandOutput(id)
	if m.terminals.lastUsedID == id {
		m.terminals.lastUsedID = ""
	}
	if m.terminals.closed == nil {
		m.terminals.closed = make(map[string]bool)
	}
	m.terminals.closed[id] = true
	m.releasePlacement("terminal/" + id)
	if m.terminals.dock != nil {
		m.terminals.dock.RemovePanel("terminal/" + id)
	}
	if m.overlayHost != nil {
		m.terminals.suppressCloseID = id
		m.overlayHost.Close(ui.TerminalOverlayID(id))
		m.terminals.suppressCloseID = ""
	}
	m.terminals.dropScreen(id)
	delete(m.terminals.leases, id)
	delete(m.terminals.placements, id)
	delete(m.terminals.claims, id)
}

// tickTerminalCursors advances libghostty cursor presentation. Docked
// terminals are repainted with the root shell after every Update; retained
// floating windows need an explicit dirty mark only when their blink phase
// actually changes.
func (m *App) tickTerminalCursors(now time.Time) {
	for id, s := range m.terminals.screens {
		if s == nil {
			continue
		}
		var fw *wm.FloatingWindow
		if m.overlayHost != nil {
			fw = m.overlayHost.Window(ui.TerminalOverlayID(id))
		}
		if fw != nil && fw.Focused() && s.HasAttention() {
			m.setFloatingTerminalAttention(id, false)
		}
		if s.TickCursor(now) {
			if fw != nil {
				fw.MarkContentDirty()
			} else {
				m.hostFor(s.ID()).MarkComponentPaint(s.ID())
			}
		}
	}
}

// markTerminalBell exposes an unseen bell on the dock tab or floating frame
// of a terminal that does not currently own input.
func (m *App) markTerminalBell(id string) {
	if m.floatingTerminalOwnsInput(id) {
		return
	}
	wmFocused := m.windowManager != nil && m.windowManager.Focused() != nil
	focused := !wmFocused && m.terminalDockOwnsKeys() && m.terminals.dock.ActiveID() == id
	if screen := m.mainTerminalOwnsKeys(); screen != nil && screen.TermID() == id {
		focused = true
	}
	if focused {
		return
	}
	if m.terminals.dock != nil && m.terminals.dock.Contains(id) {
		m.terminals.dock.SetAttention(id, true)
		return
	}
	m.setFloatingTerminalAttention(id, true)
}

func (m *App) floatingTerminalOwnsInput(id string) bool {
	if m.windowManager == nil {
		return false
	}
	fw := m.windowManager.Focused()
	return fw != nil && fw.ID == string(ui.TerminalOverlayID(id))
}

func (m *App) setFloatingTerminalAttention(id string, attention bool) {
	s := m.terminals.screens[id]
	if s == nil {
		return
	}
	changed := s.SetAttention(attention)
	if m.overlayHost == nil {
		return
	}
	fw := m.overlayHost.Window(ui.TerminalOverlayID(id))
	if fw == nil {
		return
	}
	if frame, ok := fw.Content.(*ui.WindowFrameWidget); ok && frame.Frame() != nil {
		icon := ""
		if attention {
			icon = "•"
		}
		frame.Frame().SetIcon(icon)
	}
	if changed {
		fw.MarkContentDirty()
	}
}

func (m *App) handleTerminalExited(msg terminalruntime.ExitedMsg) {
	if m.handleGitCommitTestExit(msg.ID) {
		return
	}
	if msg.ID == "" || m.terminals.closed[msg.ID] {
		return
	}
	info, retained := m.terminalInfo(msg.ID)
	if !retained {
		// The core removed the terminal: a window or agent closed it, or a
		// person ended its shell. Any other exit keeps the last output.
		m.unmountTerminal(msg.ID)
		return
	}
	if info.Alive {
		return // stale exit delivered after revival
	}
	delete(m.terminals.leases, msg.ID)
	delete(m.terminals.claims, msg.ID)
	if screen := m.terminals.screens[msg.ID]; screen != nil {
		screen.SetExited(true)
		screen.SetControlled(false)
		if m.overlayHost != nil {
			if window := m.overlayHost.Window(ui.TerminalOverlayID(msg.ID)); window != nil {
				window.MarkContentDirty()
			}
		}
	}
}

func (m *App) handleTerminalAction(action ui.Action) bool {
	switch action.ID {
	case copyJobCommand:
		id, _ := action.Payload.(string)
		if view := m.commandOutputForTerminal(id); view != nil {
			m.copyToClipboard(view.command)
		}
		return true
	case shellterm.ActionPromote:
		id, _ := action.Payload.(string)
		m.promoteTerminal(id)
		return true
	case shellterm.ActionDock:
		id, _ := action.Payload.(string)
		m.dockTerminal(id)
		return true
	case shellterm.ActionClose:
		id, _ := action.Payload.(string)
		m.closeTerminal(id)
		return true
	case shellterm.ActionTakeControl:
		// Keys typed into a viewer ask for free input control and are sent
		// once it is granted; a window holding control keeps it.
		id, _ := action.Payload.(string)
		m.runDetachedAsyncCmd(m.claimTerminalInput(id, claimInput))
		return true
	}
	return false
}

// adoptRetainedTerminals docks every live terminal when this shell shows none
// yet: after reattaching, a workspace switch or another window's creation the
// user gets all retained terminals back as tabs, not only the last one. It
// returns the terminal to focus: the last one used here, else the newest.
func (m *App) adoptRetainedTerminals(list []terminalruntime.Info) string {
	target := list[len(list)-1].ID
	if _, ok := m.terminalInfo(m.terminals.lastUsedID); ok {
		target = m.terminals.lastUsedID
	}
	if len(m.terminals.placements) > 0 || m.terminals.dock == nil {
		return target
	}
	for _, info := range list {
		if info.ID != target {
			m.dockTerminalInfo(info)
		}
	}
	return target
}

func (m *App) toggleTerminalFocus() tea.Cmd {
	if !m.terminalSummonAllowed() {
		return nil
	}
	if m.terminalOwnsKeys() {
		if m.windowManager != nil {
			if fw := m.windowManager.Focused(); fw != nil && ui.IsTerminalOverlay(ui.OverlayID(fw.ID)) {
				m.windowManager.ClearFocus()
			}
		}
		m.setTermDockFocused(false)
		return nil
	}
	mgr := m.termMgr()
	if mgr == nil {
		return m.openNewTerminal()
	}
	list := m.terminalInfos()
	if len(list) == 0 {
		return m.openNewTerminal()
	}
	m.focusTerminal(m.adoptRetainedTerminals(list))
	return nil
}

func (m *App) terminalSummonAllowed() bool {
	if m.workspaces.attachPending {
		return false
	}
	if popup := m.focusedPopup(); popup != nil && !ui.IsTerminalOverlay(ui.OverlayID(popup.ID)) {
		return false
	}
	return true
}

func (m *App) applyTerminalTitle(id, title string) {
	if title == "" {
		return
	}
	if s := m.terminals.screens[id]; s != nil {
		s.SetWindowTitle(title)
	}
	if m.terminals.dock != nil {
		m.terminals.dock.SetTitle(id, title)
	}
	if tab := m.panelTab("terminal/" + id); tab != nil {
		if s := m.terminals.screens[id]; s != nil {
			title = s.TabLabel(m.rootHost.Tokens().NerdFont())
		}
		m.Win.SetTabTitleByIndex(m.Win.IndexOf(tab.ID), title)
	}
	if m.overlayHost != nil {
		if fw := m.overlayHost.Window(ui.TerminalOverlayID(id)); fw != nil {
			fw.Title = title
			if w, ok := fw.Content.(*ui.WindowFrameWidget); ok && w.Frame() != nil {
				w.Frame().SetTitle(title)
			}
			fw.MarkContentDirty()
		}
	}
}

func (m *App) discardTerminalUI() {
	m.git.testRun = nil
	m.cancelCommandOutputOpens()
	if m.ws.Terminals() != nil && m.terminals.clientID != "" {
		m.ws.Terminals().Detach(m.terminals.controller())
	}
	if m.overlayHost != nil {
		for _, e := range m.overlayHost.All() {
			if !ui.IsTerminalOverlay(e.ID) {
				continue
			}
			id, _ := ui.TerminalIDFromOverlay(e.ID)
			m.terminals.suppressCloseID = id
			m.overlayHost.Close(e.ID)
			m.terminals.suppressCloseID = ""
		}
	}
	m.terminals.discardViews()
}

func (m *App) dispatchTermDockKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if m.rootHost == nil || m.terminals.dock == nil {
		return m, nil
	}
	m.syncRootFocus()
	res := m.rootHost.Handle(msg)
	return m, tea.Batch(res.Cmd, m.handleHostAction(res.Action))
}

func (m *App) dispatchTermDockPaste(msg tea.PasteMsg) (tea.Model, tea.Cmd) {
	if m.rootHost == nil {
		return m, nil
	}
	m.syncRootFocus()
	res := m.rootHost.Handle(msg)
	return m, tea.Batch(res.Cmd, m.handleHostAction(res.Action))
}

// sessionDeck still calls this after Close of a panel; terminals no longer
// live there, so a leftover terminal/ prefix is ignored.
func (m *App) reconcileClosedTerminalPanels(before []string) {
	_ = before
}

func (m *App) deckPanelIDs() []string {
	projection := m.activeSessionDeck()
	if projection == nil || projection.deck == nil {
		return nil
	}
	panels := projection.deck.Panels()
	ids := make([]string, 0, len(panels))
	for _, p := range panels {
		ids = append(ids, p.ID)
	}
	return ids
}

func terminalIDFromPanel(panelID string) (string, bool) {
	const prefix = "terminal/"
	if !strings.HasPrefix(panelID, prefix) {
		return "", false
	}
	return strings.TrimPrefix(panelID, prefix), true
}
