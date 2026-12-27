package viewmodel

import (
	"strings"
	"time"

	"crude/tui/screens/termdock"
	"crude/tui/ui"
	"crude/tui/window"
)

// panelPlacement is where a workspace surface (Git, Problems,
// Workspace, Performance) is shown. A surface is mounted in exactly one
// place; the dock is the default. A surface in a window is an ordinary tab
// whose group floats, so tabs and windows share one mechanism.
type panelPlacement uint8

const (
	placeDock panelPlacement = iota
	placeTab
)

var panelTitles = map[string]string{
	termdock.PanelWorkspace:   "Workspace",
	termdock.PanelProblems:    "Problems",
	termdock.PanelGit:         "Git",
	termdock.PanelPerformance: "Performance",
}

// movablePanel reports whether a dock surface can be shown as a tab or
// window. Terminals have their own floating windows.
func movablePanel(id string) bool {
	if terminal, ok := terminalIDFromPanel(id); ok && terminal != "" {
		return true
	}
	_, ok := panelTitles[id]
	return ok
}

func (p *panesFeature) placementOf(id string) panelPlacement {
	return p.placements[id]
}

func (p *panesFeature) setPlacement(id string, place panelPlacement) {
	if p.placements == nil {
		p.placements = make(map[string]panelPlacement)
	}
	if place == placeDock {
		delete(p.placements, id)
		return
	}
	p.placements[id] = place
}

func panelResource(id string) window.Resource {
	return window.Resource{Kind: window.ResourcePanel, ID: id}
}

// panelTab returns the tab showing the surface, if it is placed in one.
func (m *App) panelTab(id string) *window.Tab {
	if m.Win == nil {
		return nil
	}
	for _, tab := range m.Win.Tabs() {
		if tab.Resource == panelResource(id) {
			copy := tab
			return &copy
		}
	}
	return nil
}

// panelShown reports whether the surface is visible in any placement.
func (m *App) panelShown(id string) bool {
	if m.panes.placementOf(id) == placeTab {
		if tab := m.panelTab(id); tab != nil {
			for _, group := range m.Win.AllGroupIDs() {
				if active := m.Win.GroupActiveTab(group); active != nil && active.ID == tab.ID {
					return true
				}
			}
		}
		return false
	}
	return m.terminals.dock != nil && m.terminals.dock.IsOpen() && m.terminals.dock.ActivePanel() == id
}

func preferredFocus(content ui.Component) ui.ComponentID {
	if focus, ok := content.(interface{ PreferredFocus() ui.ComponentID }); ok {
		return focus.PreferredFocus()
	}
	return content.ID()
}

// revealPlacedPanel brings a surface that lives in a tab (docked or in a
// window) to the front. It reports false for a docked surface, which the
// dock toggles.
func (m *App) revealPlacedPanel(id string) bool {
	if m.panes.placementOf(id) != placeTab {
		return false
	}
	if _, terminal := terminalIDFromPanel(id); m.phoneChrome() && !terminal {
		m.releasePlacement(id) // a phone shows a panel as one screen (phonePanel)
		return false
	}
	tab := m.panelTab(id)
	if tab == nil {
		m.panes.setPlacement(id, placeDock)
		return false
	}
	m.Win.SwitchTo(m.Win.IndexOf(tab.ID))
	m.handleTabSwitch()
	m.focusPanelContent(id)
	m.syncPaneWindowFocus()
	return true
}

func (m *App) focusPanelContent(id string) {
	content := m.terminals.dock.Panel(id)
	if content == nil || m.rootHost == nil {
		return
	}
	m.FocusStack.Clear()
	m.setTermDockFocused(false)
	m.setSessionDeckFocused(false)
	m.syncPaneWindows()
	m.hostFor(preferredFocus(content)).Focus(preferredFocus(content))
}

// releasePlacement takes the surface out of its current place without
// showing it anywhere else.
func (m *App) releasePlacement(id string) {
	switch m.panes.placementOf(id) {
	case placeTab:
		m.panes.setPlacement(id, placeDock)
		if tab := m.panelTab(id); tab != nil {
			m.Win.CloseTabByID(tab.ID)
			m.handleTabSwitch()
		}
	default:
		if m.terminals.dock != nil && m.terminals.dock.IsOpen() && m.terminals.dock.ActivePanel() == id {
			m.terminals.dock.ClosePanel()
			m.setTermDockFocused(false)
		}
	}
	if inset, ok := m.terminals.dock.Panel(id).(interface{ SetDockHeaderInset(int) }); ok {
		inset.SetDockHeaderInset(0)
	}
}

// openPanelAsTab makes the surface an ordinary main tab, like a file or an
// agent: it can be split, moved between panes and closed back to the dock.
func (m *App) openPanelAsTab(id string) {
	if m.placePanel(id, false) {
		m.preparePlacedPanel(id)
	}
}

// openPanelAsWindow shows the surface as a tab in its own movable,
// resizable window; the window's Dock button returns the tab to the main
// area and closing the tab returns the surface to the dock.
func (m *App) openPanelAsWindow(id string) {
	if m.placePanel(id, true) {
		m.preparePlacedPanel(id)
	}
}

// placePanel handles placement and focus only. A newly mounted panel needs
// one refresh, owned by the caller that chose the page to display.
func (m *App) placePanel(id string, floating bool) bool {
	if m.openSettingsDeckAsTab(id, floating) || !movablePanel(id) || m.terminals.dock == nil || m.terminals.dock.Panel(id) == nil {
		return false
	}
	created := !m.revealPlacedPanel(id)
	if created {
		m.releasePlacement(id)
		m.panes.setPlacement(id, placeTab)
		title := panelTitles[id]
		if terminal, ok := terminalIDFromPanel(id); ok {
			title = m.terminals.screens[terminal].TabLabel(m.rootHost.Tokens().NerdFont())
		}
		tab := m.Win.OpenResource(panelResource(id), title, true)
		m.Win.SwitchTo(m.Win.IndexOf(tab.ID))
		m.handleTabSwitch()
		m.focusPanelContent(id)
		m.forceFrame()
	}
	if floating {
		if tab := m.panelTab(id); tab != nil && (!m.Win.IsFloating(tab.Group) || len(m.Win.GroupTabs(tab.Group)) != 1) {
			m.openTabInWindow(tab.ID)
			m.focusPanelContent(id)
		}
	}
	return created
}

// dockPanel returns a tab or window surface to the dock and shows it there.
func (m *App) dockPanel(id string) {
	if terminal, ok := terminalIDFromPanel(id); ok {
		m.dockTerminal(terminal)
		return
	}
	if m.panes.placementOf(id) == placeDock {
		return
	}
	m.releasePlacement(id)
	if id == termdock.PanelGit {
		m.startSourceControlMutation(m.toggleGitPanel())
		return
	}
	if id == termdock.PanelWorkspace && m.hub.screen != nil {
		m.runDetachedAsyncCmd(m.showWorkspacePage(m.hub.screen.Active()))
		return
	}
	m.toggleWorkspacePanel(id)
}

// preparePlacedPanel refreshes the data a surface shows when it appears in
// a new place, as opening it in the dock does.
func (m *App) preparePlacedPanel(id string) {
	switch id {
	case termdock.PanelGit:
		m.startSourceControlMutation(m.refreshSourceControl())
	case termdock.PanelWorkspace, termdock.PanelProblems:
		m.hub.lastVersion, m.hub.lastSecond = 0, 0
		m.syncWorkspacePanels()
		if id == termdock.PanelWorkspace {
			m.runDetachedAsyncCmd(m.refreshWorkspaceHub(true))
		}
	case termdock.PanelPerformance:
		// The next tick refreshes it; the new placement may change chart width.
		m.perf.requestedAt = time.Time{}
	}
}

// activePanelTabContent is the surface shown by the focused group's tab.
func (m *App) activePanelTabContent() ui.Component {
	if page := m.activeSettingsPage(); page != nil {
		return page
	}
	if m.Win == nil || m.terminals.dock == nil {
		return nil
	}
	tab := m.Win.ActiveTab()
	if tab == nil || tab.Resource.Kind != window.ResourcePanel || m.panes.placementOf(tab.Resource.ID) != placeTab {
		return nil
	}
	return m.terminals.dock.Panel(tab.Resource.ID)
}

// panelOwnsFocus reports whether id is the surface or one of its controls.
func panelOwnsFocus(content ui.Component, id ui.ComponentID) bool {
	if owner, ok := content.(interface{ OwnsFocus(ui.ComponentID) bool }); ok {
		return owner.OwnsFocus(id)
	}
	root := string(content.ID())
	return string(id) == root || strings.HasPrefix(string(id), root+"/")
}
