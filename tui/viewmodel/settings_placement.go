package viewmodel

import (
	"strings"

	settingsui "crude/tui/screens/settingspages"
	"crude/tui/ui"
	"crude/tui/window"
)

func (m *App) activeSettingsDeck() *settingsui.WorkspaceSettingsSurface {
	dock := m.terminals.dock
	if dock == nil || !dock.IsOpen() {
		return nil
	}
	body, _ := dock.Panel(dock.ActivePanel()).(*settingsui.WorkspaceSettingsSurface)
	return body
}

func (m *App) settingsDeckOwnsFocus(body *settingsui.WorkspaceSettingsSurface) bool {
	return m.activeSettingsDeck() == body && m.termDockOwnsKeys()
}

func (m *App) revealSettingsDeck(body *settingsui.WorkspaceSettingsSurface) bool {
	dock := m.terminals.dock
	if dock == nil || dock.Panel(string(body.ID())) != body {
		return false
	}
	dock.ShowPanel(string(body.ID()))
	m.FocusStack.Clear()
	m.setTermDockFocused(true)
	m.markSettingsChanged(body)
	return true
}

func (m *App) removeSettingsDeck(body *settingsui.WorkspaceSettingsSurface) {
	dock := m.terminals.dock
	if dock == nil || dock.Panel(string(body.ID())) != body {
		return
	}
	if dock.ActivePanel() == string(body.ID()) {
		dock.ClosePanel()
		m.setTermDockFocused(false)
	}
	dock.RemovePanel(string(body.ID()))
}

func (m *App) dockSettingsTab(id window.TabID) {
	body := m.settings.tabs[id]
	if body == nil || m.terminals.dock == nil {
		return
	}
	delete(m.settings.tabs, id)
	m.Win.CloseTabByID(id)
	m.handleTabSwitch()
	m.terminals.dock.SetPanel(string(body.ID()), body)
	m.revealSettingsDeck(body)
}

func (m *App) openSettingsDeckAsTab(id string, floating bool) bool {
	if m.terminals.dock == nil {
		return false
	}
	body, ok := m.terminals.dock.Panel(id).(*settingsui.WorkspaceSettingsSurface)
	if !ok {
		return false
	}
	m.removeSettingsDeck(body)
	m.addSettingsTab(body, m.Win.DockedGroup(), false)
	if floating {
		m.openTabInWindow(m.settingsTabOf(body).ID)
	}
	m.markSettingsChanged(body)
	return true
}

func (m *App) settingsControlOwner(host *ui.Host, id ui.ComponentID) *settingsui.WorkspaceSettingsSurface {
	for _, body := range m.settings.pages {
		if (id == body.ID() || strings.HasPrefix(string(id), string(body.ID())+"/")) && host.Component(body.ID()) == body {
			return body
		}
	}
	return nil
}

func (m *App) syncSettingsTabPresentation() {
	for id, page := range m.settings.tabs {
		index := m.Win.IndexOf(id)
		if index < 0 {
			continue
		}
		state := window.TabReady
		if page.Unsaved() {
			state = window.TabModified
		}
		if tab, _ := m.Win.TabAt(index); tab.State != state {
			m.Win.SetTabState(index, state)
		}
		if id != m.settings.working {
			if tab, _ := m.Win.TabAt(index); tab.DisplayTitle != page.PaneTitle() {
				m.Win.SetTabDisplayTitleByIndex(index, page.PaneTitle())
			}
		}
	}
}

func (m *App) settingsAnimating() bool {
	if page := m.activeSettingsDeck(); page != nil && page.NeedsAnimation() {
		return true
	}
	for id, page := range m.settings.tabs {
		if !page.NeedsAnimation() {
			continue
		}
		if active := m.Win.GroupActiveTab(m.Win.GroupOf(id)); active != nil && active.ID == id {
			return true
		}
	}
	return false
}
