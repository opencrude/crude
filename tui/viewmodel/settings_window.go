package viewmodel

import (
	tea "charm.land/bubbletea/v2"

	settingsui "crude/tui/screens/settingspages"
	"crude/tui/ui"
	"crude/tui/window"
)

// The group retains page identities and pending saves just like the main
// panes. Only its selected page and these navigation controls are mounted.
type settingsWindow struct {
	group      window.GroupID
	categories *ui.Button
	scope      *settingsui.ScopeSwitch
}

const actionWindowCategories = "settings-window.categories"

func (m *App) windowedSettings() bool {
	if m.ws == nil {
		return false
	}
	v := m.ws.LoadAppSettings().UI.SettingsWindow
	return v != nil && *v
}

func (m *App) isSettingsWindow(group window.GroupID) bool {
	return group != 0 && m.settings.window.group == group && m.Win != nil && m.Win.IsFloating(group)
}

func (m *App) settingsWindowActive() bool {
	return m.Win != nil && m.isSettingsWindow(m.Win.ActiveGroup())
}

func (m *App) mountSettingsWindowPage(page *settingsui.WorkspaceSettingsSurface) {
	m.removeSettingsDeck(page)
	w := &m.settings.window
	if !m.isSettingsWindow(w.group) {
		w.group = 0
	}
	tab := m.settingsTabOf(page)
	if tab == nil {
		group := w.group
		if group == 0 {
			group = m.Win.DockedGroup()
		}
		m.addSettingsTab(page, group)
		tab = m.settingsTabOf(page)
	}
	if w.group == 0 {
		w.group = m.Win.DetachTab(tab.ID)
	} else if tab.Group != w.group {
		m.Win.MoveTabToGroup(tab.ID, w.group, 0)
	}
}

func (m *App) showSettingsWindow(page *settingsui.WorkspaceSettingsSurface) {
	if m.activity.view == activitySettings && m.Tree != nil {
		m.setActivity(activityFiles, false)
		m.Tree.Visible = false
	}
	// Consolidate pages already open as tabs when the preference changes.
	for _, other := range m.settings.pages {
		if other != page {
			m.mountSettingsWindowPage(other)
		}
	}
	m.mountSettingsWindowPage(page)
	m.Win.SwitchTo(m.Win.IndexOf(m.settingsTabOf(page).ID))
	m.unfocus()
	m.setTermDockFocused(false)
	m.handleTabSwitch()
	m.syncPaneWindows()
	m.windowManager.FocusWindow(string(paneWindowID(m.settings.window.group)))
	m.panes.focusSeen = m.settings.window.group
	m.markSettingsChanged(page)
	m.layoutSettingsFocus()
}

func (m *App) addSettingsWindowControls(g *mainPaneGroup, body ui.Rect) ui.Rect {
	w := &m.settings.window
	tokens := m.rootHost.Tokens()
	if w.categories == nil {
		w.categories = ui.NewButton("settings-window/categories", "Categories", actionWindowCategories)
		w.categories.SetVariant(ui.VariantGhost)
		w.scope = settingsui.NewScopeSwitch("settings-window/scope", tokens)
	}
	w.categories.SetTokens(tokens)
	w.scope.SetTokens(tokens)
	w.scope.Sync(m.settingsScope(), m.workspaceSettingsAvailable())
	width := min(body.W, ui.ButtonWidth("Categories"))
	scopeX, scopeY := width+1, 0
	if body.W-scopeX < 13 {
		scopeX, scopeY = 0, 1
	}
	g.add(w.categories, ui.Rect{W: width, H: min(1, body.H)})
	g.add(w.scope, ui.Rect{X: scopeX, Y: scopeY, W: min(28, max(0, body.W-scopeX)), H: min(1, max(0, body.H-scopeY))})
	used := min(body.H, scopeY+1)
	body.Y += used
	body.H -= used
	return body
}

// Never issue simultaneous discard prompts for hidden categories. Bring the
// editor that needs a decision to the front before asking about it.
func (m *App) closeSettingsWindow(group window.GroupID) tea.Cmd {
	tabs := m.Win.GroupTabs(group)
	for _, tab := range tabs {
		page := m.settings.tabs[tab.ID]
		if page == nil {
			return nil
		}
		if page.Busy() || m.flushSettingsPage(page) {
			m.Feedback.NotifyInfo("Wait for Settings to finish, then close the window.")
			return nil
		}
		if page.Unfinished() {
			m.showSettingsPage(page)
			return page.RequestClose().Cmd
		}
	}
	var cmds []tea.Cmd
	for _, tab := range tabs {
		cmds = append(cmds, m.settings.tabs[tab.ID].RequestClose().Cmd)
	}
	return tea.Batch(cmds...)
}

func (m *App) openWindowCategories() tea.Cmd {
	w := &m.settings.window
	if !m.settingsWindowActive() || w.categories == nil {
		return nil
	}
	anchor, ok := m.screenRectOf(w.categories.ID())
	if !ok {
		return nil
	}
	menu := &ui.ContextMenuState{Title: "Settings", SearchPlaceholder: "Search settings"}
	group := w.group
	for _, item := range m.settingsSidebarItems() {
		if item.Header {
			menu.Sections = append(menu.Sections, ui.ContextMenuSection{SectionLabel: item.Label})
			continue
		}
		if !item.Selectable() || len(menu.Sections) == 0 {
			continue
		}
		section := &menu.Sections[len(menu.Sections)-1]
		section.Items = append(section.Items, ui.ContextMenuItem{ID: item.ID, Label: item.Label, Detail: item.Detail, SearchText: item.SearchText, Checked: item.Active, Action: func() {
			if m.isSettingsWindow(group) {
				m.activateSettingsCategory(item)
			}
		}})
	}
	return m.openMenuFor(anchor, menu)
}
