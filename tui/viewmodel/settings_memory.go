package viewmodel

import (
	"fmt"
	"hash/fnv"

	settingsui "crude/tui/screens/settingspages"
	"crude/tui/viewstate"
	"crude/tui/window"
	"crude/types/setting"
)

// captureSettingsPlacement records each Settings tab's page, record and place.
// Values are never stored: every page shows the stored settings when it opens.
func (m *App) captureSettingsPlacement() []viewstate.SettingsPage {
	if len(m.settings.pages) == 0 || m.Win == nil {
		return nil
	}
	groups := m.Win.GroupIDs()
	records := make([]viewstate.SettingsPage, 0, len(m.settings.pages))
	appendPage := func(body *settingsui.WorkspaceSettingsSurface, placement string, pane int, selected bool) {
		if len(records) < viewstate.MaxSettingsPages {
			records = append(records, viewstate.SettingsPage{Category: string(body.Model().Page()), Record: body.RememberedRecord(), Placement: placement, Pane: pane, Selected: selected, Last: body == m.settings.last})
		}
	}
	for index, group := range groups {
		if index >= viewstate.MaxPanes {
			break
		}
		active := m.Win.GroupActiveTab(group)
		for _, tab := range m.Win.GroupTabs(group) {
			if body := m.settings.tabs[tab.ID]; body != nil {
				appendPage(body, "tab", index, active != nil && active.ID == tab.ID)
			}
		}
	}
	for _, group := range m.Win.FloatingGroupIDs() {
		placement := "window"
		// The preference groups these pages on restore. If it is later
		// disabled, they belong in main tabs, not one window per page.
		if m.isSettingsWindow(group) {
			placement = "tab"
		}
		for _, tab := range m.Win.GroupTabs(group) {
			if body := m.settings.tabs[tab.ID]; body != nil {
				appendPage(body, placement, 0, false)
			}
		}
	}
	if dock := m.terminals.dock; dock != nil {
		for _, body := range m.settings.pages {
			if dock.Panel(string(body.ID())) == body {
				appendPage(body, "deck", 0, m.activeSettingsDeck() == body)
			}
		}
	}
	return records
}

// capturedSettingsScope is the Settings scope worth remembering. Application
// is the default and needs no record.
func (m *App) capturedSettingsScope() string {
	if m.settingsScope() == setting.ScopeWorkspace {
		return string(setting.ScopeWorkspace)
	}
	return ""
}

func (m *App) settingsPlacementMark() uint64 {
	records := m.captureSettingsPlacement()
	if len(records) == 0 && m.capturedSettingsScope() == "" {
		return 0
	}
	h := fnv.New64a()
	fmt.Fprintf(h, "%s;", m.capturedSettingsScope())
	for _, page := range records {
		fmt.Fprintf(h, "%#v;", page)
	}
	return h.Sum64()
}

// restoreSettingsScope shows the remembered scope when it is still available.
func (m *App) restoreSettingsScope(scope string) {
	m.settings.scope = setting.ScopeApplication
	if scope == string(setting.ScopeWorkspace) && m.workspaceSettingsAvailable() {
		m.settings.scope = setting.ScopeWorkspace
	}
	m.settings.nav = nil
}

func (m *App) restoreSettingsPlacement(records []viewstate.SettingsPage, groups []window.GroupID) {
	active := m.Win.DockedGroup()
	selected := make(map[window.GroupID]window.TabID)
	windowed := len(records) > 0 && m.windowedSettings()
	for _, record := range records {
		page := settingsui.Page(record.Category)
		if !page.Valid() || m.findSettingsPage(page) != nil {
			continue
		}
		body := m.newSettingsPage(page)
		if cmd := body.RestoreRecord(record.Record); cmd != nil {
			m.settings.surfaceCommands = append(m.settings.surfaceCommands, cmd)
		}
		switch {
		case windowed:
			m.mountSettingsWindowPage(body)
			if record.Last {
				selected[m.settings.window.group] = m.settingsTabOf(body).ID
			}
		case record.Placement == "tab":
			if record.Pane < 0 || record.Pane >= len(groups) {
				m.releaseSettingsPage(body)
				continue
			}
			group := groups[record.Pane]
			m.addSettingsTab(body, group)
			if record.Selected {
				selected[group] = m.Win.ActiveTab().ID
			}
		case record.Placement == "window":
			m.addSettingsTab(body, active)
			m.Win.DetachTab(m.Win.ActiveTab().ID)
		case record.Placement == "deck":
			if m.terminals.dock == nil {
				m.releaseSettingsPage(body)
				continue
			}
			m.terminals.dock.SetPanel(string(body.ID()), body)
			if record.Selected {
				m.terminals.dock.ShowPanel(string(body.ID()))
			}
		default:
			m.releaseSettingsPage(body)
			continue
		}
		if record.Last || m.settings.last == nil {
			m.settings.last = body
		}
	}
	for _, group := range groups {
		if id := selected[group]; id != 0 {
			m.Win.SwitchTo(m.Win.IndexOf(id))
		}
	}
	if id := selected[m.settings.window.group]; id != 0 {
		m.Win.SwitchTo(m.Win.IndexOf(id))
	}
	if m.isSettingsWindow(m.settings.window.group) {
		active = m.settings.window.group
	}
	m.Win.FocusGroup(active)
	m.handleTabSwitch()
}
