package viewmodel

import (
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/workspace/terminalruntime"

	"crude/tui/screens/problems"
	"crude/tui/screens/statusoverview"
	"crude/tui/screens/termdock"
	"crude/tui/screens/workspacehub"
	"crude/tui/ui"
)

func (m *App) initWorkspacePanels() {
	if m.terminals.dock == nil {
		return
	}
	focus := func(id ui.ComponentID) {
		if m.rootHost != nil {
			m.rootHost.Focus(id)
		}
	}
	notices := statusoverview.NewDocked(m.Theme, m.statusPanelProjection(statusoverview.ViewNotifications))
	notices.SetFocusHandler(focus)
	m.terminals.dock.SetPanel(termdock.PanelNotices, notices)
	m.hub.screen = m.newWorkspaceHub()
	m.terminals.dock.SetPanel(termdock.PanelWorkspace, m.hub.screen)
	m.problems.screen = problems.New(m.Theme)
	m.problems.presented = false
	m.problems.screen.SetFocusHandler(focus)
	m.terminals.dock.SetPanel(termdock.PanelProblems, m.problems.screen)
}

func (m *App) statusPanelProjection(view statusoverview.ViewID) statusoverview.Projection {
	projection := statusoverview.Projection{Views: make(map[statusoverview.ViewID][]statusoverview.Item), Active: view}
	switch view {
	case statusoverview.ViewNotifications:
		projection.Views[view] = m.statusNotificationItems()
	default:
		projection.Views[statusoverview.ViewTabs] = m.statusTabItems()
	}
	return projection
}

type workspacePanelVisibility struct{ workspace, notices, problems bool }

func (m *App) syncWorkspacePanels() {
	if m.terminals.dock == nil {
		return
	}
	visible := workspacePanelVisibility{
		workspace: m.panelShown(termdock.PanelWorkspace),
		notices:   m.panelShown(termdock.PanelNotices),
		problems:  m.panelShown(termdock.PanelProblems),
	}
	version := m.ws.LSPMgr().Version()
	if m.ws.Status() != nil {
		version += m.ws.Status().Version()
	}
	second := time.Now().Unix()
	if version == m.hub.lastVersion && second == m.hub.lastSecond && visible == m.hub.visible {
		return
	}
	if !visible.problems && m.hub.visible.problems {
		m.problems.reset() // only the list projection, never the counts
	}
	m.hub.lastVersion, m.hub.lastSecond, m.hub.visible = version, second, visible
	if visible.workspace {
		m.refreshWorkspaceSessions(false)
		m.syncHubPages()
	}
	if visible.notices {
		m.refreshWorkspaceSessions(false)
		m.syncStatusPanel(termdock.PanelNotices, statusoverview.ViewNotifications)
	}
	if visible.problems {
		m.syncProblemsPanel()
	}
}

func (m *App) syncStatusPanel(id string, view statusoverview.ViewID) {
	if screen, ok := m.terminals.dock.Panel(id).(*statusoverview.Surface); ok {
		screen.SetProjection(m.statusPanelProjection(view))
	}
}

func (m *App) toggleWorkspacePanel(panelID string) {
	if m.terminals.dock == nil {
		return
	}
	if panelID == termdock.PanelWorkspace && m.hub.screen != nil {
		m.hub.screen.SetActive(workspacehub.DefaultTab)
		m.forceFrame()
	}
	if m.revealPlacedPanel(panelID) {
		m.preparePlacedPanel(panelID)
		return
	}
	if panelID == termdock.PanelWorkspace {
		m.refreshWorkspaceSessions(true)
	}
	if panelID == termdock.PanelTerminal && m.terminals.dock.Empty() {
		if terminals := m.terminalInfos(); len(terminals) > 0 {
			m.focusTerminal(m.adoptRetainedTerminals(terminals))
		} else {
			m.runDetachedAsyncCmd(m.openNewTerminal())
		}
		return
	}
	if height := m.hub.heights[panelID]; height > 0 {
		m.terminals.dockHeight = height
	} else {
		m.terminals.dockHeight = defaultWorkspacePanelHeight(panelID)
	}
	opened := m.terminals.dock.TogglePanel(panelID)
	m.setSessionDeckFocused(false)
	m.setTermDockFocused(opened)
	if opened && panelID == termdock.PanelWorkspace {
		m.hub.lastSecond = 0
		m.syncWorkspacePanels()
		m.runDetachedAsyncCmd(m.refreshWorkspaceHub(true))
	}
	if opened {
		m.FocusStack.Clear()
		if panelID == termdock.PanelNotices && m.ws.Status() != nil {
			for _, notice := range m.ws.Status().Notifications(false) {
				if !notice.Read {
					m.ws.Status().MarkRead(notice.ID, true)
				}
			}
		}
	}
	m.hub.lastSecond = 0
	m.syncWorkspacePanels()
}

func defaultWorkspacePanelHeight(panelID string) int {
	if panelID == termdock.PanelMemory || panelID == termdock.PanelBoard || panelID == termdock.PanelWorkspace {
		return 20
	}
	if panelID == termdock.PanelPerformance {
		return 24
	}
	if panelID == termdock.PanelGit {
		return defaultGitPanelHeight
	}
	return defaultTermDockHeight
}

func (m *App) hideWorkspacePanel() {
	if m.terminals.dock != nil {
		m.terminals.dock.ClosePanel()
	}
	m.setTermDockFocused(false)
}

func (m *App) openTerminalPicker() {
	manager := m.termMgr()
	if manager == nil {
		return
	}
	items := []ui.ContextMenuItem{{Label: "New terminal", Action: func() { m.startSourceControlMutation(m.openNewTerminal()) }}}
	for _, terminal := range m.terminalInfos() {
		id := terminal.ID
		placement := "Docked"
		if m.terminals.placement(terminal.ID) == terminalruntime.Floating {
			placement = "Floating"
		} else if m.terminals.placement(terminal.ID) == terminalruntime.Tab {
			placement = "Tab"
		}
		items = append(items, ui.ContextMenuItem{Label: terminal.DisplayName(), Detail: placement, Action: func() { m.focusTerminal(id) }})
	}
	menu := &ui.ContextMenuState{Title: "Terminals", Sections: []ui.ContextMenuSection{{Items: items}}}
	// The menu opens at its button in the panel header, or at the footer's
	// Terminals item when the panel is hidden.
	if anchor, ok := m.screenRectOf(ui.NewID(termdock.HeaderID, "terminal.picker")); ok && !anchor.Empty() {
		m.openMenuFor(anchor, menu)
		return
	}
	if anchor, ok := m.footerSegmentRect("terminals"); ok {
		m.openMenuFor(anchor, menu)
		return
	}
	m.openContextMenuState(tea.Mouse{X: max(0, m.width-30), Y: max(m.shellTopRow(), m.height-m.chromeBottomRows()-len(items)-3)}, menu)
}
