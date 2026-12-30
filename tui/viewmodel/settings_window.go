package viewmodel

import (
	tea "charm.land/bubbletea/v2"

	"crude/tui/placenav"
	"crude/tui/screens/activitylist"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/ui"
	"crude/tui/window"
)

// The group retains page identities and pending saves just like the main
// panes. Only its selected page and these navigation controls are mounted.
type settingsWindow struct {
	history placenav.History
	group   window.GroupID
	nav     *activitylist.Screen
	width   int
	browse  bool
	compact bool // the list and the page take turns
	scope   *settingsui.ScopeSwitch
	// Rebuild rows only when the category projection or selection changes.
	source   *settingsui.Model
	tokens   *ui.TokenSet
	page     tokenIdentity // the tokens of the shell that tokens come from
	selected settingsui.Page
}

type tokenIdentity struct {
	set     *ui.TokenSet
	version uint64
}

// settingsTokens are the tokens of the Settings pages of a group: those of a
// window in the Settings window, and those of the shell in a tab.
func (m *App) settingsTokens(group window.GroupID) *ui.TokenSet {
	shell := m.rootHost.Tokens()
	if !m.isSettingsWindow(group) {
		return shell
	}
	w := &m.settings.window
	if now := (tokenIdentity{shell, shell.Version}); w.tokens == nil || w.page != now {
		w.tokens, w.page = ui.WindowTokens(shell), now
	}
	return w.tokens
}

const (
	windowNavID    ui.ComponentID = "settings-window"
	windowSearchID                = windowNavID + "/filter"
	windowListID                  = windowNavID + "/list"
	windowScopeID                 = windowNavID + "/scope"
)

// windowedSettings reports whether Settings opens in its own window. The
// choice is for a screen that has room beside a window: on a phone, Settings
// pages are always full pages.
func (m *App) windowedSettings() bool {
	if m.ws == nil || m.phoneChrome() {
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
	m.restoreSettingsSidebar()
	// Consolidate pages already open as tabs when the preference changes.
	for _, other := range m.settings.pages {
		if other != page {
			m.mountSettingsWindowPage(other)
		}
	}
	m.settings.window.browse = false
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

// Keep the same navigator when a narrow window alternates between the
// categories and the form. The page itself supplies the compact return link.
func (m *App) addSettingsWindowControls(g *mainPaneGroup, body ui.Rect, selected settingsui.Page) ui.Rect {
	w := &m.settings.window
	compact := ui.CompactWidth(body.W)
	w.compact = compact
	if body.H > 16 { // a blank row below the title of the window
		body.Y++
		body.H--
	}
	if compact && !w.browse {
		return body
	}
	tokens := m.settingsTokens(w.group)
	if w.nav == nil {
		w.scope = settingsui.NewScopeSwitch(windowScopeID, tokens)
		w.nav = activitylist.NewNavigator(m.Theme, windowNavID)
		w.nav.SetToolbar(w.scope)
		w.nav.SetKeepGroupSpacing(true)
		w.nav.SetHeading("Settings")
		w.nav.SetFilterControl("Search settings", true)
		w.nav.SetActivateOnClick(true)
		w.width = 28
	}
	w.nav.SetTokens(tokens)
	w.scope.SetTokens(tokens)
	w.scope.Sync(m.settingsScope(), m.workspaceSettingsAvailable())
	source := m.settingsNav()
	if source != w.source || selected != w.selected {
		w.nav.SetItems(m.settingsNavigationItems(source, selected))
		w.source, w.selected = source, selected
	}
	// Leave room for the form even when the divider was dragged on a wider grid.
	limit := max(18, body.W-41)
	w.nav.SetSplitMaxFirst(limit)
	width := min(w.width, limit) + 1
	if compact {
		width = body.W
	}
	g.add(w.nav, ui.Rect{X: body.X, Y: body.Y, W: width, H: body.H})
	body.X += width
	body.W -= width
	return body
}

func (m *App) focusWindowNavigation() {
	m.settings.window.browse = true
	m.syncPaneWindows()
	m.mainHost().Focus(windowSearchID)
	m.forceFrame()
}

func (m *App) windowNavigationFocused() bool {
	if !m.settingsWindowActive() {
		return false
	}
	host := m.mainHost()
	switch host.Focused() {
	case windowSearchID, windowListID, windowScopeID:
		return host.Component(host.Focused()) != nil
	}
	return false
}

func (m *App) windowNavigationKey(msg tea.KeyPressMsg) bool {
	if !m.windowNavigationFocused() {
		return false
	}
	w := &m.settings.window
	host := m.mainHost()
	switch msg.Code {
	case tea.KeyTab:
		stops := []ui.ComponentID{windowSearchID, windowScopeID, windowListID}
		for i, id := range stops {
			if host.Focused() == id {
				next := i + 1
				if msg.Mod.Contains(tea.ModShift) {
					next = i - 1
				}
				if next >= 0 && next < len(stops) {
					host.Focus(stops[next])
					return true
				}
				break
			}
		}
	case tea.KeyEsc:
		if w.nav.Query() != "" {
			w.nav.RestoreViewState(activitylist.ViewState{})
			host.Focus(windowSearchID)
			return true
		}
		if !w.compact {
			return false // the page is beside the list, so Escape closes the window
		}
	default:
		return false
	}
	w.browse = false
	m.syncPaneWindows()
	m.activeSettingsPage().FocusForm()
	return true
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
			m.showSettingsWindow(page)
			return page.RequestClose().Cmd
		}
	}
	var cmds []tea.Cmd
	for _, tab := range tabs {
		cmds = append(cmds, m.settings.tabs[tab.ID].RequestClose().Cmd)
	}
	return tea.Batch(cmds...)
}
