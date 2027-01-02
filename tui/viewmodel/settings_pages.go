package viewmodel

import (
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/agent/provider"
	"crude/tui/screens/activitylist"
	"crude/tui/screens/panelchrome"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/ui"
	"crude/tui/window"
	"crude/types/setting"
	"crude/workspace"
)

// Settings pages are ordinary tabs: one tab per page, opened from the Settings
// sidebar like files from the tree. Every page shows the one Settings scope
// chosen in the sidebar, and saves its own values as they change.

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

// settingsScope is the scope every Settings page shows. Workspace needs an
// attached workspace.
func (m *App) settingsScope() setting.Scope {
	if m.settings.scope == setting.ScopeWorkspace && m.workspaceSettingsAvailable() {
		return setting.ScopeWorkspace
	}
	return setting.ScopeApplication
}

func (m *App) workspaceSettingsAvailable() bool { return m.ws != nil && m.ws.RootPath() != "" }

// settingsPageScope is the scope one page shows. Accounts belong to the
// application in every scope.
func (m *App) settingsPageScope(page settingsui.Page) setting.Scope {
	if page == settingsui.PageAccounts {
		return setting.ScopeApplication
	}
	return m.settingsScope()
}

// newSettingsModel builds a page's values from the current layers.
func (m *App) newSettingsModel(page settingsui.Page) *settingsui.Model {
	scope := m.settingsPageScope(page)
	application, effective, overrides := m.settingsLayers()
	working := application
	if scope == setting.ScopeWorkspace {
		working = effective
	}
	model := settingsui.NewScoped(m.Theme, working, m.settings.providerPresets, scope, application, overrides)
	model.SelectPage(page)
	model.SetCapabilitySnapshot(m.capabilities.snapshot)
	m.showRunOn(model)
	model.SetSignIn(m.ws.RedeemChatGPTCode)
	return model
}

func (m *App) newSettingsPage(page settingsui.Page) *settingsui.WorkspaceSettingsSurface {
	m.settings.nextPage++
	id := ui.ComponentID("settings/" + strconv.FormatUint(m.settings.nextPage, 10))
	root := m.ws.RootPath()
	if root != "" {
		root = filepath.Base(root)
	}
	body := settingsui.NewPage(m.Theme, m.newSettingsModel(page), id, root)
	body.SetFocusHandler(func(id ui.ComponentID) {
		if m.activeSettingsPage() == body || m.settingsDeckOwnsFocus(body) {
			m.hostFor(body.ID()).Focus(id)
		}
	})
	body.SetSaveScheduler(m.scheduleSettingsSave)
	if page == settingsui.PageSkills || page == settingsui.PageMCP {
		m.bindCatalogLayout(body)
		body.SetCatalogClipboard(m.clipboardCopyCommand)
		if chat := m.images.pictures.chat; chat != nil {
			body.SetCatalogPictures(chat)
		}
	}
	m.settings.pages = append(m.settings.pages, body)

	m.bindSettingsServices(body)
	if page == settingsui.PageAgents || page == "terminal" {
		m.requestSettingsShellInventory()
	}
	m.loadSettingsPage(body)
	return body
}

// loadSettingsPage starts the request that a new page needs, such as the models
// of its agent.
func (m *App) loadSettingsPage(body *settingsui.WorkspaceSettingsSurface) {
	if load := body.TakeLoad(); load != nil {
		m.settings.surfaceCommands = append(m.settings.surfaceCommands, load)
	}
}

func (m *App) findSettingsPage(page settingsui.Page) *settingsui.WorkspaceSettingsSurface {
	for _, body := range m.settings.pages {
		if body.Model().Page() == page {
			return body
		}
	}
	return nil
}

// openSettingsPage opens or reveals the page's one tab, wherever it is, and
// shows record on it. A page with unfinished editor work keeps that work.
func (m *App) openSettingsPage(page settingsui.Page, record string) (*settingsui.WorkspaceSettingsSurface, bool) {
	if m.ws == nil || m.Win == nil {
		return nil, false
	}
	if !page.Valid() {
		page = settingsui.PageGeneral
	}
	body := m.findSettingsPage(page)
	created := body == nil
	if created {
		body = m.newSettingsPage(page)
	}
	m.showSettingsPage(body)
	if record != "" && body.Record() != record && !body.Unfinished() {
		if cmd := body.RestoreRecord(record); cmd != nil {
			m.settings.surfaceCommands = append(m.settings.surfaceCommands, cmd)
		}
		m.markSettingsChanged(body)
	}
	return body, created
}

// openSettingsAt shows a page in an exact scope, for links that name one.
func (m *App) openSettingsAt(scope setting.Scope, page settingsui.Page, record string) (*settingsui.WorkspaceSettingsSurface, bool) {
	if !m.setSettingsScope(scope) {
		return nil, false
	}
	return m.openSettingsPage(page, record)
}

type settingsRecipient struct {
	session *workspace.Session
	agent   string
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
	m.settings.last = page
	if m.windowedSettings() {
		m.showSettingsWindow(page)
		return
	}
	if m.settings.window.group != 0 {
		group := m.settings.window.group
		m.settings.window = settingsWindow{}
		m.moveWindowToMainTabs(group)
	}
	if m.activity.view != activitySettings || m.Tree == nil || !m.Tree.Visible {
		m.setActivity(activitySettings, true)
	}
	if m.revealSettingsDeck(page) {
		return
	}
	if tab := m.settingsTabOf(page); tab != nil {
		m.Win.SwitchTo(m.Win.IndexOf(tab.ID))
	} else {
		m.addSettingsTab(page, m.Win.DockedGroup())
	}
	m.FocusStack.Clear()
	m.setTermDockFocused(false)
	m.handleTabSwitch()
	m.syncPaneWindowFocus()
	m.markSettingsChanged(page)
	m.layoutSettingsFocus()
}

// addSettingsTab opens the page's tab, titled with the page name.
func (m *App) addSettingsTab(page *settingsui.WorkspaceSettingsSurface, group window.GroupID) {
	m.Win.FocusGroup(group)
	resource := window.Resource{Kind: window.ResourceSettings, ID: string(page.Model().Page())}
	tab := m.Win.OpenResource(resource, page.TabTitle(), true)
	if m.settings.tabs == nil {
		m.settings.tabs = make(map[window.TabID]*settingsui.WorkspaceSettingsSurface)
	}
	m.settings.tabs[tab.ID] = page
	m.handleTabSwitch()
}

// settingsTabTooltip says which page a tab shows and where its values apply.
func (m *App) settingsTabTooltip(page *settingsui.WorkspaceSettingsSurface) string {
	if page == nil {
		return ""
	}
	title := page.TabTitle() + " settings"
	switch {
	case page.Model().Page() == settingsui.PageAccounts:
		return title + "\nAccounts apply to every workspace."
	case page.Model().Scope() == setting.ScopeWorkspace && m.ws != nil && m.ws.RootPath() != "":
		return title + "\nWorkspace: changes apply to " + m.workspaceName() + " only."
	}
	return title + "\nApplication: changes apply to every workspace."
}

func (m *App) releaseSettingsPage(body *settingsui.WorkspaceSettingsSurface) {
	delete(m.settings.recipients, body)
	for sequence, op := range m.capabilities.operations {
		if op.target == body.Model() {
			op.cancel()
			delete(m.capabilities.operations, sequence)
		}
	}
	body.CancelRemoteAccess()
	body.CancelSignIn()
	body.Model().CancelOpenRouter()
	body.CancelCodeTools()
	delete(m.settings.closeAfterWrite, body.Model())
	m.settings.pages = slices.DeleteFunc(m.settings.pages, func(page *settingsui.WorkspaceSettingsSurface) bool { return page == body })
	if m.settings.last == body {
		m.settings.last = nil
		if active := m.activeSettingsPage(); active != nil {
			m.settings.last = active
		}
	}
}

// closeSettingsPage closes a page after its pending writes settle. A write
// that fails keeps the page open one time, to show why.
func (m *App) closeSettingsPage(target *settingsui.Model) {
	body := m.settingsOwner(target)
	if body == nil || body.Busy() {
		return
	}
	if m.flushSettingsPage(body) {
		if m.settings.closeAfterWrite == nil {
			m.settings.closeAfterWrite = make(map[*settingsui.Model]bool)
		}
		m.settings.closeAfterWrite[target] = true
		return
	}
	if tab := m.settingsTabOf(body); tab != nil {
		delete(m.settings.tabs, tab.ID)
		m.Win.CloseTabByID(tab.ID)
	}
	m.removeSettingsDeck(body)
	m.releaseSettingsPage(body)
	if len(m.settings.pages) == 0 {
		m.restoreSettingsSidebar()
	}
	m.handleTabSwitch()
	m.markSettingsChanged(body)
	// The next editor key can request a caret-anchored popup before View.
	// Publish the returning pane's geometry when the tab close commits.
	m.layoutSettingsFocus()
}

// closePassedSettings closes the Settings pages that a phone has left. A phone
// shows one screen, and no list there names a page behind it, so a page that
// stayed open would come up again when the last file closes. A page with
// unfinished work, a failed save or a running operation stays; its row in Settings goes back
// to it.
func (m *App) closePassedSettings() {
	if len(m.settings.tabs) == 0 || !m.phoneChrome() {
		return
	}
	listed := m.sidebarHostVisible()
	if listed && m.activity.view == activitySettings || !listed && m.phonePanel() == "" && m.activeSettingsPage() != nil {
		return // the person is in Settings
	}
	for _, page := range slices.Clone(m.settings.pages) {
		target := page.Model()
		running := false
		for _, op := range m.capabilities.operations {
			running = running || op.target == target
		}
		if running || m.settingsTabOf(page) == nil || page.Busy() || page.Unfinished() || target.SaveRefused() || m.flushSettingsPage(page) {
			continue
		}
		m.settings.priorHidden = !listed // the page goes, the screen stays
		m.closeSettingsPage(target)
	}
}

// Only return the borrowed sidebar if the user has not already moved on.
func (m *App) restoreSettingsSidebar() {
	if m.activity.view != activitySettings || m.Tree == nil {
		return
	}
	m.Tree.Visible = !m.settings.priorHidden
	m.setActivity(m.settings.priorView, false)
	if !m.Tree.Visible && m.FocusStack.Top() == FocusTree {
		m.FocusStack.Pop()
	}
}

// openSettingsRail is the gear and Ctrl+,: the Settings sidebar with its
// search focused, and the last page (General the first time).
func (m *App) openSettingsRail() {
	if body := m.settings.last; body != nil {
		m.showSettingsPage(body)
	} else {
		m.openSettingsPage(settingsui.PageGeneral, "")
	}
	m.focusSettingsNavigation()
}

func (m *App) focusSettingsNavigation() {
	if m.settingsWindowActive() {
		m.focusWindowNavigation()
		return
	}
	if m.compactSettings() {
		m.setActivity(activitySettings, true)
	}
	if m.rootHost != nil && m.activity.view == activitySettings && m.Tree != nil && m.Tree.Visible {
		m.setFocusTree()
		m.layoutSettingsFocus()
		m.rootHost.Focus(activitylist.FilterID)
	}
}

// openSettings is the palette's Application and Workspace Settings.
func (m *App) openSettings(scope setting.Scope) bool {
	if !m.setSettingsScope(scope) {
		return false
	}
	if body := m.settings.last; body != nil {
		m.showSettingsPage(body)
	} else if body, _ := m.openSettingsPage(settingsui.PageGeneral, ""); body == nil {
		return false
	}
	if m.compactSettings() {
		m.focusSettingsNavigation()
	}
	return true
}

// setSettingsScope shows every open page in scope. Pages keep their place,
// tab and record. A typed value waiting for its save is saved first. A page
// with an unfinished editor keeps the scope until that work is done.
func (m *App) setSettingsScope(scope setting.Scope) bool {
	return m.changeSettingsScope(scope, false)
}

func (m *App) changeSettingsScope(scope setting.Scope, deferWhileWriting bool) bool {
	m.settings.scopeAfterWrite = ""
	if scope != setting.ScopeApplication && scope != setting.ScopeWorkspace {
		return false
	}
	if scope == setting.ScopeWorkspace && !m.workspaceSettingsAvailable() {
		m.Feedback.NotifyInfo("Open a workspace to change its settings.")
		return false
	}
	if m.settingsScope() == scope {
		m.settings.scope = scope
		return true
	}
	for _, body := range m.settings.pages {
		if body.Model().Page() != settingsui.PageAccounts && (body.Unfinished() || body.Busy()) {
			m.showSettingsPage(body)
			m.Feedback.NotifyInfo("Finish or close the open editor, then change the scope.")
			return false
		}
	}
	var applying bool
	for _, body := range m.settings.pages {
		if body.Model().Page() != settingsui.PageAccounts && m.flushSettingsPage(body) {
			applying = true
		}
	}
	if applying {
		if deferWhileWriting {
			m.settings.scopeAfterWrite = scope
		} else {
			m.Feedback.NotifyInfo("Wait for the settings to apply, then change the scope.")
		}
		return false
	}
	// The other scope has other values, so a draft would be lost. Its page
	// shows what to correct.
	for _, body := range m.settings.pages {
		if body.Model().Page() != settingsui.PageAccounts && body.Model().Unsaved() {
			m.showSettingsPage(body)
			m.Feedback.NotifyInfo("This page has a value that is not saved. Correct it or close the page, then change the scope.")
			return false
		}
	}
	m.settings.scope = scope
	m.settings.nav = nil
	for _, body := range m.settings.pages {
		if body.Model().Page() == settingsui.PageAccounts {
			continue
		}
		record := body.RememberedRecord()
		body.CancelRemoteAccess()
		body.SetModel(m.newSettingsModel(body.Model().Page()))
		m.bindSettingsServices(body)
		m.loadSettingsPage(body)
		if cmd := body.RestoreRecord(record); cmd != nil {
			m.settings.surfaceCommands = append(m.settings.surfaceCommands, cmd)
		}
		m.markSettingsChanged(body)
	}
	m.layoutSettingsFocus()
	return true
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

// settingsNav is the sidebar's projection of the Settings categories for the
// current scope. It is rebuilt when the scope or the stored settings change.
func (m *App) settingsNav() *settingsui.Model {
	if m.settings.nav == nil || m.settings.nav.Scope() != m.settingsScope() {
		m.settings.nav = m.newSettingsModel(settingsui.PageGeneral)
	}
	return m.settings.nav
}

func (m *App) settingsSidebarItems() []ui.ListItem {
	if m.ws == nil {
		return nil
	}
	nav := m.settingsNav()
	active := settingsui.Page("")
	if body := m.activeSettingsPage(); body != nil {
		active = body.Model().Page()
	} else if body := m.activeSettingsDeck(); body != nil {
		active = body.Model().Page()
	}
	if m.phoneChrome() {
		// A phone's list replaces the page, as a native settings list does:
		// no page is the current one while the list shows.
		active = ""
	}
	return m.settingsNavigationItems(nav, active)
}

// showSettingsNavigation goes from an open settings page to the list of
// pages, and keeps the page open behind it.
func (m *App) showSettingsNavigation(page *settingsui.WorkspaceSettingsSurface) {
	if page == nil {
		return
	}
	m.settings.last = page
	if !m.settingsWindowActive() {
		m.setActivity(activitySettings, true)
	}
	m.focusSettingsNavigation()
}

// settingsNavigationItems lists the pages by group. A page has the icon of its
// tab.
func (m *App) settingsNavigationItems(nav *settingsui.Model, active settingsui.Page) []ui.ListItem {
	items, nerd := nav.NavigationItems(), panelchrome.NerdFont(m.Theme)
	for i := range items {
		items[i].Active = items[i].ID == string(active) && active != ""
		if items[i].Selectable() {
			items[i].Icon = settingsui.Page(items[i].ID).Icon(nerd)
		}
	}
	return items
}

// settingsScopeSwitch is the sidebar's one scope switch.
func (m *App) settingsScopeSwitch() *settingsui.ScopeSwitch {
	if m.settings.scopeSwitch == nil {
		m.settings.scopeSwitch = settingsui.NewScopeSwitch(settingsScopeSwitchID, m.rootHostTokens())
	}
	m.settings.scopeSwitch.SetTokens(m.rootHostTokens())
	m.settings.scopeSwitch.Sync(m.settingsScope(), m.workspaceSettingsAvailable())
	return m.settings.scopeSwitch
}

// settingsScopeSwitchID identifies the sidebar scope switch.
const settingsScopeSwitchID ui.ComponentID = "settings-scope"

func (m *App) rootHostTokens() *ui.TokenSet {
	if m.rootHost != nil {
		return m.rootHost.Tokens()
	}
	return ui.NewTokenSet(m.Theme)
}

func (m *App) activateSettingsCategory(item ui.ListItem) tea.Cmd {
	if body, _ := m.openSettingsPage(settingsui.Page(item.ID), ""); body != nil {
		body.FocusForm()
	}
	return nil
}

// settingsLeaveReason refuses to leave the workspace while Settings holds
// work that no save carries, or a write that is still running.
func (m *App) settingsLeaveReason() string {
	for _, page := range m.settings.pages {
		if page.Busy() {
			return "Wait for Settings to finish, then try again."
		}
		if page.Unfinished() {
			return "Finish or close the open Settings editor, then try again."
		}
	}
	m.flushSettingsSaves()
	if len(m.settings.saves) > 0 {
		return "Wait for the settings to apply, then switch workspaces."
	}
	return ""
}

// settingsRestartBlock keeps the core while a settings save runs.
func (m *App) settingsRestartBlock() string {
	m.flushSettingsSaves()
	if len(m.settings.saves) != 0 {
		return "Settings are still saving"
	}
	return ""
}

// settingsQuitBlocked asks Crude to wait while a settings save runs.
func (m *App) settingsQuitBlocked() bool {
	m.flushSettingsSaves()
	if len(m.settings.saves) == 0 {
		return false
	}
	m.Feedback.NotifyInfo("Wait for the settings to save, then close Crude.")
	return true
}

// flushSettingsSaves starts every save that waits for a typing pause.
func (m *App) flushSettingsSaves() {
	for _, page := range m.settings.pages {
		m.flushSettingsPage(page)
	}
}

func (m *App) flushSettingsPage(page *settingsui.WorkspaceSettingsSurface) bool {
	target := page.Model()
	if target.SaveRefused() {
		return false
	}
	if target.Saving() || target.SaveDue() {
		m.runDetachedAsyncCmd(m.startSettingsSave(target))
	}
	return target.Saving()
}

func (m *App) layoutSettingsFocus() {
	if m.rootHost != nil && m.shell != nil && m.width > 0 && m.height > 0 {
		m.configureShell()
		m.rootHost.Resize(m.width, m.height)
		m.rootHost.MarkLayout()
		m.rootHost.Layout()
		m.syncRootFocus()
	}
}

// A settings publication can come from another shell or self-control. Keep
// pickers current even on pages with unsaved drafts that cannot be rebuilt.
func (m *App) refreshSettingsAccounts(except *settingsui.WorkspaceSettingsSurface, accounts map[string]provider.Account) {
	for _, page := range m.settings.pages {
		if page != except && page.Model().AdoptAccounts(accounts) {
			m.markSettingsChanged(page)
		}
	}
}

// refreshCleanSettings shows confirmed values on pages that have nothing of
// their own in flight, and refreshes the sidebar markers.
func (m *App) refreshCleanSettings(except *settingsui.WorkspaceSettingsSurface) {
	m.settings.nav = nil
	if len(m.settings.pages) == 0 {
		return
	}
	application, effective, overrides := m.settingsLayers()
	for _, page := range m.settings.pages {
		if page != except && page.RefreshCleanPreferences(application, effective, overrides) {
			m.bindSettingsServices(page)
			m.markSettingsChanged(page)
		}
	}
}

// applySettingsPalette shows the stored theme and frame once no page has a
// value on its way to being saved; until then the live preview stays.
func (m *App) applySettingsPalette(effective setting.App) {
	if appearance := m.findSettingsPage("appearance"); appearance != nil &&
		(appearance.Model().Saving() || appearance.Model().SaveDue()) && appearance.Model().SaveError() == "" {
		return
	}
	// A preview, the settings topic and the save receipt can all describe
	// the same look. Only invalidate the painted window when it changes.
	next := m.displayPreset(themePresetFromSettings(effective))
	if m.frameOverlay == nil && reflect.DeepEqual(m.Theme, next) {
		return
	}
	m.clearFramePreview()
	m.publishPreset(next)
}

// settingsAutoSaveMsg runs a page's save after a typing pause.
type settingsAutoSaveMsg struct {
	target *settingsui.Model
	change uint64
}

// scheduleSettingsSave runs a page's save now, or after delay unless a later
// edit replaced this one.
func (m *App) scheduleSettingsSave(target *settingsui.Model, change uint64, delay time.Duration) {
	msg := settingsAutoSaveMsg{target: target, change: change}
	if delay <= 0 {
		m.settings.surfaceCommands = append(m.settings.surfaceCommands, func() tea.Msg { return msg })
		return
	}
	m.settings.surfaceCommands = append(m.settings.surfaceCommands, tea.Tick(delay, func(time.Time) tea.Msg { return msg }))
}

func (m *App) applySettingsAutoSave(msg settingsAutoSaveMsg) tea.Cmd {
	if msg.target == nil || msg.change != msg.target.ChangeSequence() {
		return nil
	}
	return m.startSettingsSave(msg.target)
}

// startSettingsSave starts the page's save when one is due.
func (m *App) startSettingsSave(target *settingsui.Model) tea.Cmd {
	body := m.settingsOwner(target)
	if body == nil {
		return nil
	}
	request, ok := target.PrepareSave()
	m.markSettingsChanged(body)
	if !ok {
		return nil
	}
	return m.savePreferences(request)
}
