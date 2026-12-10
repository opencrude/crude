package viewmodel

import (
	"path/filepath"
	"slices"
	"strconv"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/activitylist"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/ui"
	"crude/tui/window"
	"crude/types/setting"
	"crude/workspace"
)

func (m *App) settingsOwner(target *settingsui.Model) *settingsui.WorkspaceSettingsSurface {
	for _, page := range m.settings.pages {
		if target != nil && page.Model() == target {
			return page
		}
	}
	return nil
}

func (m *App) activeSettingsPage() *settingsui.WorkspaceSettingsSurface {
	if m.Win != nil {
		if tab := m.Win.ActiveTab(); tab != nil {
			return m.settings.tabs[tab.ID]
		}
	}
	return nil
}

func (m *App) settingsTabOf(page *settingsui.WorkspaceSettingsSurface) *window.Tab {
	for id, body := range m.settings.tabs {
		if body == page {
			return m.Win.TabByID(id)
		}
	}
	return nil
}

func (m *App) newSettingsPage(scope setting.Scope, category settingsui.Page) *settingsui.WorkspaceSettingsSurface {
	application, effective, overrides := m.settingsLayers()
	working := application
	if scope == setting.ScopeWorkspace {
		working = effective
	}
	model := settingsui.NewScoped(m.Theme, working, m.settings.providerPresets, scope, application, overrides)
	model.SelectPage(category)
	model.SetCapabilitySnapshot(m.capabilities.snapshot)
	m.settings.nextPage++
	id := ui.ComponentID("settings/" + strconv.FormatUint(m.settings.nextPage, 10))
	root := m.ws.RootPath()
	if root != "" {
		root = filepath.Base(root)
	}
	body := settingsui.NewPage(m.Theme, model, id, root)
	body.SetFocusHandler(func(id ui.ComponentID) {
		if m.activeSettingsPage() == body || m.settingsDeckOwnsFocus(body) {
			m.hostFor(body.ID()).Focus(id)
		}
	})
	body.SetRecordOwner(func(category settingsui.Page, record string) bool {
		other := m.findSettingsPage(body.Model().Scope(), category, record)
		return other != nil && other != body
	})
	m.settings.pages = append(m.settings.pages, body)
	m.bindRemoteSettings(body)
	m.requestSettingsShellInventory()
	return body
}

// openSettingsPage resolves the page first, before selecting a placement.
// In particular, opening a deep link must not pull a page out of a window.
func (m *App) openSettingsPage(scope setting.Scope, category settingsui.Page, record string) (*settingsui.WorkspaceSettingsSurface, bool) {
	if m.ws == nil || m.Win == nil {
		return nil, false
	}
	if scope == setting.ScopeWorkspace && m.ws.RootPath() == "" {
		scope = setting.ScopeApplication
	}
	if !category.Valid() || (category == settingsui.PageAccounts && scope == setting.ScopeWorkspace) {
		category = settingsui.PageGeneral
	}
	if page := m.findSettingsPage(scope, category, record); page != nil {
		m.showSettingsPage(page)
		return page, false
	}
	page := m.newSettingsPage(scope, category)
	m.showSettingsPage(page)
	return page, true
}

type settingsRecipient struct {
	session *workspace.Session
	agent   string
}

func (m *App) findSettingsPage(scope setting.Scope, category settingsui.Page, record string) *settingsui.WorkspaceSettingsSurface {
	for _, page := range m.settings.pages {
		if page.Model().Scope() == scope && page.Model().Page() == category && page.Record() == record {
			return page
		}
	}
	return nil
}

func (m *App) showSettingsPage(page *settingsui.WorkspaceSettingsSurface) {
	if agent := m.activeAgentTabID(); agent != "" && m.ActiveSession != nil {
		if m.settings.recipients == nil {
			m.settings.recipients = make(map[*settingsui.WorkspaceSettingsSurface]settingsRecipient)
		}
		m.settings.recipients[page] = settingsRecipient{m.ActiveSession, agent}
	} else if previous := m.settings.last; previous != nil && m.settings.recipients[page].session == nil {
		if recipient := m.settings.recipients[previous]; recipient.session != nil {
			m.settings.recipients[page] = recipient
		}
	}
	m.reconcileSettingsSlot()
	m.settings.last = page
	if m.activity.view != activitySettings {
		m.settings.returnView, m.settings.returnSidebar, m.settings.returnRail = m.activity.view, m.Tree != nil && m.Tree.Visible, true
	}
	if m.activity.view != activitySettings || m.Tree == nil || !m.Tree.Visible {
		m.setActivity(activitySettings, true)
	}
	if m.revealSettingsDeck(page) {
		return
	}
	if tab := m.settingsTabOf(page); tab != nil {
		m.Win.SwitchTo(m.Win.IndexOf(tab.ID))
	} else if m.settings.working != 0 {
		old := m.settings.tabs[m.settings.working]
		m.settings.tabs[m.settings.working] = page
		m.Win.SwitchTo(m.Win.IndexOf(m.settings.working))
		m.releaseHiddenSettingsPage(old)
	} else {
		m.addSettingsTab(page, m.Win.DockedGroup(), true)
	}
	m.FocusStack.Clear()
	m.setTermDockFocused(false)
	m.handleTabSwitch()
	m.syncPaneWindowFocus()
	m.markSettingsChanged(page)
	m.layoutSettingsFocus()
}

func (m *App) addSettingsTab(page *settingsui.WorkspaceSettingsSurface, group window.GroupID, working bool) {
	m.Win.FocusGroup(group)
	m.settings.nextTab++
	tab := m.Win.OpenResource(window.Resource{Kind: window.ResourceSettings, ID: strconv.FormatUint(m.settings.nextTab, 10)}, "Settings", true)
	if m.settings.tabs == nil {
		m.settings.tabs = make(map[window.TabID]*settingsui.WorkspaceSettingsSurface)
	}
	m.settings.tabs[tab.ID] = page
	if working {
		m.settings.working, m.settings.workingGroup = tab.ID, tab.Group
	}
	m.handleTabSwitch()
}

func (m *App) reconcileSettingsSlot() {
	if tab := m.Win.TabByID(m.settings.working); tab == nil || tab.Group != m.settings.workingGroup || m.Win.IsFloating(tab.Group) {
		m.settings.working = 0
	}
}

// A hidden clean page need not retain its snapshot of preferences. Pending
// writes and unsaved editor state stay addressable even when not mounted.
func (m *App) releaseHiddenSettingsPage(body *settingsui.WorkspaceSettingsSurface) {
	if body != nil && !body.Unsaved() && !body.Busy() {
		m.releaseSettingsPage(body)
	}
}

func (m *App) releaseSettingsPage(body *settingsui.WorkspaceSettingsSurface) {
	m.releaseSettingsPreview(body)
	delete(m.settings.recipients, body)
	for sequence, op := range m.capabilities.operations {
		if op.target == body.Model() {
			op.cancel()
			delete(m.capabilities.operations, sequence)
		}
	}
	body.CancelRemoteAccess()
	body.CancelCodeTools()
	m.settings.pages = slices.DeleteFunc(m.settings.pages, func(page *settingsui.WorkspaceSettingsSurface) bool { return page == body })
	if m.settings.last == body {
		m.settings.last = nil
		m.settings.emptySidebar = body.Model().NavigationItems()
		for i := range m.settings.emptySidebar {
			m.settings.emptySidebar[i].Active = false
			if m.settings.emptySidebar[i].Detail == "●" {
				m.settings.emptySidebar[i].Detail = ""
			}
		}
	}
}

func (m *App) closeSettingsPage(target *settingsui.Model) {
	body := m.settingsOwner(target)
	if body == nil || body.Busy() {
		return
	}
	if tab := m.settingsTabOf(body); tab != nil {
		delete(m.settings.tabs, tab.ID)
		m.Win.CloseTabByID(tab.ID)
		if m.settings.working == tab.ID {
			m.settings.working = 0
		}
	}
	m.removeSettingsDeck(body)
	m.releaseSettingsPage(body)
	if len(m.settings.pages) == 0 && m.settings.returnRail {
		if m.activity.view == activitySettings && m.Tree != nil {
			m.Tree.Visible = m.settings.returnSidebar
			m.setActivity(m.settings.returnView, false)
		}
		m.settings.returnRail = false
	}
	m.handleTabSwitch()
	m.markSettingsChanged(body)
	// The next editor key can request a caret-anchored popup before View.
	// Publish the returning pane's geometry when the tab close commits.
	m.layoutSettingsFocus()
}

func (m *App) openSettingsRail() {
	if body := m.settings.last; body != nil {
		m.showSettingsPage(body)
	} else {
		m.openSettingsPage(setting.ScopeApplication, settingsui.PageGeneral, "")
	}
	if m.rootHost != nil && m.sidebarHostVisible() {
		m.FocusStack.Clear()
		m.FocusStack.Push(FocusTree)
		m.setTermDockFocused(false)
		m.layoutSettingsFocus()
		m.rootHost.Focus(activitylist.FilterID)
	}
}

func (m *App) openSettings(scope setting.Scope) {
	if page := m.settings.last; page != nil && page.Model().Scope() == scope {
		m.showSettingsPage(page)
		return
	}
	m.openSettingsPage(scope, settingsui.PageGeneral, "")
}

func (m *App) switchSettingsScope(msg settingsui.ScopeMsg) {
	source := m.settingsOwner(msg.Target)
	if source == nil || source.Busy() || msg.Scope == msg.Target.Scope() ||
		msg.Scope != setting.ScopeApplication && msg.Scope != setting.ScopeWorkspace {
		return
	}
	if body, created := m.openSettingsPage(msg.Scope, msg.Target.Page(), source.Record()); created {
		if cmd := body.RestoreRecord(source.Record()); cmd != nil {
			m.settings.surfaceCommands = append(m.settings.surfaceCommands, cmd)
		}
		m.markSettingsChanged(body)
	}
}

func (m *App) markSettingsChanged(body *settingsui.WorkspaceSettingsSurface) {
	if m.rootHost != nil {
		m.rootHost.MarkLayout()
	}
	if tab := m.settingsTabOf(body); tab != nil && m.panes.layout != nil {
		if pane := m.panes.layout.windows[tab.Group]; pane != nil {
			pane.frame.Host().MarkLayout()
			pane.fw.MarkContentDirty()
		}
	}
	m.forceFrame()
}

func (m *App) settingsSidebarItems() []ui.ListItem {
	body := m.settings.last
	if active := m.activeSettingsPage(); active != nil {
		body = active
	}
	if body == nil {
		return m.settings.emptySidebar
	}
	items := body.Model().NavigationItems()
	for _, page := range m.settings.pages {
		if page.Model().Scope() != body.Model().Scope() || !page.Unsaved() {
			continue
		}
		for i := range items {
			if items[i].ID == string(page.Model().Page()) {
				items[i].Detail = "●"
				break
			}
		}
	}
	return items
}

func (m *App) activateSettingsCategory(item ui.ListItem) tea.Cmd {
	scope := setting.ScopeApplication
	if body := m.settings.last; body != nil {
		scope = body.Model().Scope()
	}
	if body := m.activeSettingsPage(); body != nil {
		scope = body.Model().Scope()
	}
	if body, _ := m.openSettingsPage(scope, settingsui.Page(item.ID), ""); body != nil {
		body.FocusForm()
	}
	return nil
}

func (m *App) settingsLeaveReason() string {
	for _, page := range m.settings.pages {
		if page.Busy() {
			return "Wait for the Settings save to finish, then try again."
		}
	}
	for _, page := range m.settings.pages {
		if page.Unsaved() {
			return "Save or discard your Settings changes, then try again."
		}
	}
	return ""
}

func (m *App) settingsRestartBlock() string {
	for _, page := range m.settings.pages {
		if page.Busy() {
			return "Settings are still saving"
		}
		if page.Unsaved() {
			return "Settings have unsaved changes"
		}
	}
	return ""
}

func (m *App) reviewSettingsBeforeQuit() tea.Cmd {
	for _, page := range m.settings.pages {
		if page.Busy() {
			m.Feedback.NotifyInfo("Wait for the Settings save to finish, then close Crude.")
			return nil
		}
		if page.Unsaved() {
			m.showSettingsPage(page)
			return page.RequestClose().Cmd
		}
	}
	return nil
}

func (m *App) releaseSettingsPreview(body *settingsui.WorkspaceSettingsSurface) {
	if m.settings.preview != body {
		return
	}
	m.settings.preview = nil
	m.clearFramePreview()
	m.applyThemePreset(themePresetFromSettings(m.ws.LoadAppSettings()))
}

func (m *App) layoutSettingsFocus() {
	if m.rootHost != nil && m.shell != nil && m.width > 0 && m.height > 0 {
		m.configureShell()
		m.rootHost.Resize(m.width, m.height)
		m.rootHost.Layout()
		m.syncRootFocus()
	}
}

func (m *App) refreshCleanSettings(except *settingsui.WorkspaceSettingsSurface) {
	if len(m.settings.pages) == 0 {
		return
	}
	application, effective, overrides := m.settingsLayers()
	for _, page := range m.settings.pages {
		if page != except && page.RefreshCleanPreferences(application, effective, overrides) {
			m.bindRemoteSettings(page)
			m.markSettingsChanged(page)
		}
	}
}

// A confirmed settings update is the next baseline, not a request to cancel
// a preview in another page. Only the preview owner settles its preview.
func (m *App) applySettingsPalette(effective setting.App, saved *settingsui.WorkspaceSettingsSurface) {
	if saved != nil && m.settings.preview == saved {
		m.settings.preview = nil
		m.clearFramePreview()
	}
	if m.settings.preview == nil {
		m.applyThemePreset(themePresetFromSettings(effective))
	}
}
