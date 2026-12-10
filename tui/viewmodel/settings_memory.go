package viewmodel

import (
	"fmt"
	"hash/fnv"

	settingsui "crude/tui/screens/settingspages"
	"crude/tui/viewstate"
	"crude/tui/window"
	"crude/types/setting"
)

func (m *App) captureSettingsPlacement() []viewstate.SettingsPage {
	if len(m.settings.pages) == 0 || m.Win == nil {
		return nil
	}
	groups := m.Win.GroupIDs()
	records := make([]viewstate.SettingsPage, 0, len(m.settings.pages))
	appendPage := func(body *settingsui.WorkspaceSettingsSurface, placement string, pane int, working, selected bool) {
		if len(records) < viewstate.MaxSettingsPages {
			records = append(records, viewstate.SettingsPage{Scope: string(body.Model().Scope()), Category: string(body.Model().Page()), Record: body.RememberedRecord(), Placement: placement, Pane: pane, Working: working, Selected: selected, Last: body == m.settings.last})
		}
	}
	for index, group := range groups {
		if index >= viewstate.MaxPanes {
			break
		}
		active := m.Win.GroupActiveTab(group)
		for _, tab := range m.Win.GroupTabs(group) {
			if body := m.settings.tabs[tab.ID]; body != nil {
				appendPage(body, "tab", index, tab.ID == m.settings.working && tab.Group == m.settings.workingGroup, active != nil && active.ID == tab.ID)
			}
		}
	}
	for _, group := range m.Win.FloatingGroupIDs() {
		for _, tab := range m.Win.GroupTabs(group) {
			if body := m.settings.tabs[tab.ID]; body != nil {
				appendPage(body, "window", 0, false, false)
			}
		}
	}
	if dock := m.terminals.dock; dock != nil {
		for _, body := range m.settings.pages {
			if dock.Panel(string(body.ID())) == body {
				appendPage(body, "deck", 0, false, m.activeSettingsDeck() == body)
			}
		}
	}
	return records
}

func (m *App) settingsPlacementMark() uint64 {
	records := m.captureSettingsPlacement()
	if len(records) == 0 {
		return 0
	}
	h := fnv.New64a()
	for _, page := range records {
		fmt.Fprintf(h, "%#v;", page)
	}
	return h.Sum64()
}

func (m *App) restoreSettingsPlacement(records []viewstate.SettingsPage, groups []window.GroupID) {
	active := m.Win.DockedGroup()
	selected := make(map[window.GroupID]window.TabID)
	for _, record := range records {
		category, scope := settingsui.Page(record.Category), setting.Scope(record.Scope)
		if !category.Valid() || scope != setting.ScopeApplication && scope != setting.ScopeWorkspace ||
			scope == setting.ScopeWorkspace && m.ws.RootPath() == "" {
			continue
		}
		body := m.newSettingsPage(scope, category)
		if cmd := body.RestoreRecord(record.Record); cmd != nil {
			m.settings.surfaceCommands = append(m.settings.surfaceCommands, cmd)
		}
		switch record.Placement {
		case "tab":
			if record.Pane < 0 || record.Pane >= len(groups) {
				m.releaseSettingsPage(body)
				continue
			}
			group := groups[record.Pane]
			m.addSettingsTab(body, group, record.Working)
			if record.Selected {
				selected[group] = m.Win.ActiveTab().ID
			}
		case "window":
			m.addSettingsTab(body, active, false)
			m.Win.DetachTab(m.Win.ActiveTab().ID)
		case "deck":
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
	m.Win.FocusGroup(active)
	m.handleTabSwitch()
}
