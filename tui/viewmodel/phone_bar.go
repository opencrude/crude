package viewmodel

import (
	"path/filepath"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/decision"
	"crude/tui/screens/gitreview"
	"crude/tui/screens/panelchrome"
	"crude/tui/screens/sessionsettings"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/screens/shellheader"
	"crude/tui/screens/termdock"
	"crude/tui/ui"
	"crude/tui/window"
)

// phoneBar returns the phone app bar in three slots, the same on every
// screen: one leading control (Back where Back goes somewhere, else the
// menu), the title of the place the person is in, then at most two actions of
// the page and the connection signal at the end. The agent's options fold into
// one control.
func (m *App) phoneBar(health connectionHealth, right []shellheader.Segment) (leading, title, trailing []shellheader.Segment) {
	nerd := panelchrome.NerdFont(m.Theme)
	menu := shellheader.Segment{Text: ui.MenuIcon.ForFont(nerd), Tooltip: "Menu", Role: ui.ColorFg, Action: "navigation.open"}
	back := shellheader.Segment{Text: ui.ActionIcon{Text: "←", Nerd: "\U000f004d"}.ForFont(nerd), Tooltip: "Back", Role: ui.ColorFg, Action: "navigation.back"}
	if m.details.open {
		back.Action = "details.back"
		if health.away() || health.brand != shellheader.ConnectionReady {
			trailing = append(trailing, health.signal(nerd))
		}
		return []shellheader.Segment{back}, []shellheader.Segment{{Text: "Details", Role: ui.ColorFg}}, trailing
	}
	name := ""
	tab := m.activePhoneTab()
	switch {
	case m.sidebarHostVisible():
		// A tab's list is its root: the menu opens the drawer.
		leading = []shellheader.Segment{menu}
		name = m.activity.view.Label()
		if m.activity.view == activityFiles {
			name = "Files"
		}
	case m.phonePanel() != "" && tab == phoneTabNone:
		leading = []shellheader.Segment{menu}
		name = panelTitles[m.phonePanel()]
		if title := m.phonePanelPage(); title != "" {
			back.Action = "phone.panel-back"
			leading, name = []shellheader.Segment{back}, title
		}
	case m.activeSettingsPage() != nil && !m.settingsWindowActive():
		// A page goes back to the list of pages, and a level inside a page
		// back to the level above it.
		back.Action = "phone.settings"
		if m.activeSettingsPage().HasParent() {
			back.Action = "nav.back"
		}
		leading = []shellheader.Segment{back}
		name = m.activeSettingsPage().PhoneTitle()
		if len(m.activeSettingsPage().PhoneMenu()) > 0 {
			more := ui.MoreIcon.ForFont(nerd)
			trailing = append(trailing, shellheader.Segment{Text: more, Tooltip: "Page menu", Role: ui.ColorFg, Action: "phone.settings-menu"})
		}
	case tab == phoneTabChats && m.phoneSessionSettings() != nil:
		back.Action = "phone.session-settings-back"
		leading = []shellheader.Segment{back}
		name = m.phoneSessionSettings().PhoneTitle()
	case tab == phoneTabChats && m.activeAgentTabID() != "":
		// A chat opened from Agents goes back to the list. The title is
		// the one that the list shows; an Incognito chat shows its mask beside the
		// chat options instead (below).
		back.Action = "phone.chats"
		leading = []shellheader.Segment{back}
		name = m.activeTabTitle()
		if node := m.ws.AgentMgr().Node(m.activeAgentTabID()); node != nil {
			name = m.chatLabel(node)
		}
	case tab == phoneTabChanges && m.gitPanelOpen():
		leading = []shellheader.Segment{menu}
		name = "Git"
	case tab == phoneTabChanges:
		back.Action = "phone.leave-page"
		leading = []shellheader.Segment{back}
		name = m.activeTabTitle()
	case tab == phoneTabTerminal:
		leading = []shellheader.Segment{menu}
		name = "Terminal"
		trailing = append(trailing, shellheader.Segment{Text: ui.AddIcon.ForFont(nerd), Tooltip: "New terminal", Role: ui.ColorFg, Action: termdock.ActionNew})
		if m.terminals.dock.ActiveID() != "" {
			more := ui.MoreIcon.ForFont(nerd)
			trailing = append(trailing, shellheader.Segment{Text: more, Tooltip: "Terminal menu", Role: ui.ColorFg, Action: "phone.terminal-menu"})
		}
	case tab == phoneTabFiles:
		// A file in the editor or a viewer.
		back.Action = "phone.leave-page"
		leading = []shellheader.Segment{back}
		name = m.activeTabTitle()
	default:
		leading = []shellheader.Segment{menu}
		name = m.activeTabTitle()
	}
	if name == "" {
		if root := m.ws.RootPath(); root != "" {
			name = filepath.Base(root)
		} else {
			name = "Crude"
		}
	}
	title = []shellheader.Segment{{Text: name, Role: ui.ColorFg}}
	if path := m.EditorState.ActiveView; tab == phoneTabFiles && path != "" && !m.sidebarHostVisible() {
		save := ui.ActionIcon{Text: "Save", Nerd: "\uf0c7"}.ForFont(nerd)
		ink := ui.ColorMuted // nothing to save
		if ed := m.EditorState.Editor; ed != nil && ed.Modified() {
			ink = ui.ColorAccent
		}
		trailing = append(trailing, shellheader.Segment{Text: save, Tooltip: "Save", Role: ink, Action: "phone.save", TargetID: path})
	}
	if tab == phoneTabFiles && !m.sidebarHostVisible() && m.phoneFileHasTools() {
		// The file's tools open as a sheet from the standard overflow.
		more := ui.MoreIcon.ForFont(nerd)
		trailing = append(trailing, shellheader.Segment{Text: more, Tooltip: "Tools", Role: ui.ColorFg, Action: "phone.tools"})
	}
	if tab == phoneTabChanges && !m.gitPanelOpen() && !m.sidebarHostVisible() && m.isGitReviewActive() {
		more := ui.MoreIcon.ForFont(nerd)
		trailing = append(trailing, shellheader.Segment{Text: more, Tooltip: "Tools", Role: ui.ColorFg, Action: "phone.review-tools"})
	}
	if _, commands := m.phonePageMenu(); len(commands) > 0 {
		more := ui.MoreIcon.ForFont(nerd)
		trailing = append(trailing, shellheader.Segment{Text: more, Tooltip: "Page menu", Role: ui.ColorFg, Action: "phone.page-menu"})
	}
	// Chat options belong to the open chat, not to a list, a panel or the
	// pages of its settings.
	chat := tab == phoneTabChats && !m.sidebarHostVisible() && m.activeAgentTabID() != "" && m.phoneSessionSettings() == nil
	if chat && m.drivenAgent(m.activeAgentTabID()) {
		trailing = append(trailing, shellheader.Segment{Text: ui.DrivenIcon.ForFont(nerd), Tooltip: "Driven by an app over MCP", Role: ui.ColorAccent})
	}
	if owner := m.ws.SessionForAgent(m.activeAgentTabID()); chat && owner != nil && owner.Incognito {
		// The mask says what Incognito does when tapped.
		trailing = append(trailing, shellheader.Segment{Text: ui.IncognitoIcon.ForFont(nerd), Tooltip: "Incognito", Role: ui.ColorAccent, Action: "phone.incognito"})
	}
	for _, segment := range right {
		if !chat {
			break
		}
		switch segment.Action {
		case shellheader.AccessAction, shellheader.AccountAction, shellheader.ModelAction, shellheader.EffortAction:
			// The standard overflow: the agent's model, access and effort.
			options := ui.MoreIcon.ForFont(nerd)
			trailing = append(trailing, shellheader.Segment{Text: options, Tooltip: "Chat options", Role: ui.ColorFg, Action: shellheader.AgentAction, TargetID: segment.TargetID})
		}
		if len(trailing) > 0 {
			break
		}
	}
	if health.away() || health.brand != shellheader.ConnectionReady {
		// The connection signal has one place on every screen: the end of the
		// bar, after the screen's own actions.
		trailing = append(trailing, health.signal(nerd))
	}
	return leading, title, trailing
}

// phonePageMenu is the panel page on the phone's screen and its commands for
// the app bar's menu (ui.PhoneMenu).
func (m *App) phonePageMenu() (ui.Component, []ui.ActionBarButton) {
	panel := m.phonePanel()
	if panel == "" || m.sidebarHostVisible() {
		return nil, nil
	}
	page := m.terminals.dock.Panel(panel)
	if panel == termdock.PanelWorkspace && m.hub.screen != nil {
		page = m.hub.screen.Page(m.hub.screen.Active())
	}
	menu, ok := page.(ui.PhoneMenu)
	if !ok {
		return nil, nil
	}
	return page, menu.PhoneMenu()
}

// openPhonePageMenu opens the commands of the panel page as a sheet. A row
// does what the page's own button does on a desktop.
func (m *App) openPhonePageMenu() tea.Cmd {
	page, commands := m.phonePageMenu()
	if len(commands) == 0 {
		return nil
	}
	return m.openPhoneCommands(m.phoneTitle(), commands, func(action string) tea.Cmd {
		if shown, _ := m.phonePageMenu(); shown != page {
			return nil // the person went to another page meanwhile
		}
		host := m.hostOf(page.ID())
		if host == nil {
			return nil
		}
		result := host.RunAction(page.ID(), ui.Action{ID: action})
		host.MarkLayout()
		return tea.Batch(result.Cmd, m.handleHostAction(result.Action))
	})
}

// openPhoneCommands opens a sheet with the commands of a page. run runs the
// chosen one.
func (m *App) openPhoneCommands(title string, commands []ui.ActionBarButton, run func(action string) tea.Cmd) tea.Cmd {
	items := make([]ui.ContextMenuItem, len(commands))
	for i, command := range commands {
		items[i] = ui.ContextMenuItem{Label: command.Label, Disabled: !command.Enabled, Checked: command.On, Danger: command.Variant == ui.VariantDanger, Action: func() {
			m.menus.command = run(command.Action)
		}}
	}
	menu := ui.QuickMenu(title, items...)
	return m.openContextMenuPlaced(menu, func(int, int) (int, int) { return 0, 0 })
}

// phoneTitle is the title that the app bar shows.
func (m *App) phoneTitle() string {
	_, title, _ := m.phoneBar(connectionHealth{}, nil)
	if len(title) == 0 {
		return ""
	}
	return title[0].Text
}

// phonePanelPage names the detail that is open inside the phone's panel.
func (m *App) phonePanelPage() string {
	if m.phonePanel() != termdock.PanelWorkspace || m.hub.screen == nil {
		return ""
	}
	return m.hub.screen.PhoneTitle()
}

// backInPhonePanel closes the detail that is open inside the phone's panel,
// as Esc does.
func (m *App) backInPhonePanel() tea.Cmd {
	if !m.hub.screen.OwnsFocus(m.rootHost.Focused()) {
		m.setTermDockFocused(true)
		m.rootHost.Focus(m.hub.screen.PreferredFocus())
	}
	return func() tea.Msg { return tea.KeyPressMsg{Code: tea.KeyEsc} }
}

// phoneSessionSettings is the open Session Settings page that takes the
// phone's pane, or nil.
func (m *App) phoneSessionSettings() *sessionsettings.Screen {
	projection := m.activeSessionDeck()
	if projection == nil || !m.phoneChrome() {
		return nil
	}
	if panel := projection.deck.Active(); panel == nil || panel.ID != sessionSettingsPanelID {
		return nil
	}
	return projection.settings
}

// backInSessionSettings goes up one page of Session Settings, and from the
// first page back to the chat, as Esc does.
func (m *App) backInSessionSettings() tea.Cmd {
	if m.phoneSessionSettings() == nil {
		return nil
	}
	if projection := m.activeSessionDeck(); !projection.deckFocused {
		m.openSessionSettingsPanel() // Esc goes to what has the focus
	}
	return func() tea.Msg { return tea.KeyPressMsg{Code: tea.KeyEsc} }
}

// deviceBack answers the Back key or Back swipe of the viewer's device. It
// closes what is open over the screen, as Esc does; then it does what Back in
// the app bar does, so the two never differ. From another tab's list it goes
// to the agents. It never stops an agent, answers a request or clears a
// draft, which Esc can do in a chat.
func (m *App) deviceBack() tea.Cmd {
	if m.clearPicked() {
		return nil
	}
	if !m.phoneChrome() || m.escapeClosesOverlay() {
		return func() tea.Msg { return tea.KeyPressMsg{Code: tea.KeyEsc} }
	}
	if !m.details.open && m.sidebarHostVisible() && m.clearSidebarMarks() {
		m.rootHost.MarkLayout()
		return nil
	}
	leading, _, _ := m.phoneBar(connectionHealth{}, nil)
	back := leading[0]
	if back.Action == "navigation.open" {
		if m.sidebarHostVisible() && m.activity.view == activityAgents {
			return nil // the first screen; a phone keeps the page open
		}
		back.Action = "phone.chats"
	}
	return func() tea.Msg { return shellheader.ActionMsg{Action: back.Action, TargetID: back.TargetID} }
}

// clearSidebarMarks releases the checked rows of the list that shows. It
// reports whether there were any.
func (m *App) clearSidebarMarks() bool {
	if m.activity.view == activityFiles {
		return m.tree.screen.ClearMarks()
	}
	if m.activity.list == nil || len(m.activity.list.MarkedItems()) == 0 {
		return false
	}
	m.activity.list.ClearMarks()
	return true
}

// escapeClosesOverlay reports that Esc would close or end something the
// person opened over the current screen: the drawer, a sheet, a settings
// level, a question about their own command, the composer's suggestions, a
// search in a list or a selection of rows.
func (m *App) escapeClosesOverlay() bool {
	if nb := m.activeNotebook(); nb != nil && !m.sidebarHostVisible() && m.phonePanel() == "" && nb.EscapeStays() {
		return true
	}
	if m.drawerOpen() || m.focusedPopup() != nil {
		return true
	}
	if m.sessionDeckFocused() {
		panel := m.activeSessionDeck().deck.Active()
		asked, ok := panel.Content.(*decision.Screen)
		return panel.ID == sessionSettingsPanelID || ok && asked.Asked()
	}
	if m.focusTarget() == FocusInput && (m.composer.input.SlashActive() || m.composer.input.MentionActive()) {
		return true
	}
	if m.sidebarHostVisible() && m.treeFilterBlocksEscPop() {
		return true
	}
	rows, ok := m.rootHost.Component(m.rootHost.Focused()).(interface{ Marks() *ui.RowMarks })
	return ok && rows.Marks().Count() > 0
}

// phoneFileHasTools reports whether the file the phone shows has a Tools
// sheet (openPhoneFileTools): an open editor or a viewer's tools.
func (m *App) phoneFileHasTools() bool {
	if strip := m.activeViewerTools(); strip != nil && strip.InAppBar() {
		return true
	}
	return m.EditorState != nil && m.EditorState.Editor != nil && m.EditorState.Editor.IsOpen() && m.EditorState.ActiveView != ""
}

// openPhoneFileTools opens the Tools sheet of the file the phone shows:
// the editor's Undo, Redo and Find, then the viewer's own tools. A row runs
// what its key or its rail button runs on a desktop.
func (m *App) openPhoneFileTools() tea.Cmd {
	menu := &ui.ContextMenuState{Title: "Tools"}
	nb := m.activeNotebook()
	if nb != nil {
		menu, _ = m.notebookMenu(nb, func(deliver func(tea.Msg)) (*ui.ContextMenuState, bool) {
			menu.Sections = nb.PageMenu(deliver)
			return menu, true
		})
	} else if strip := m.activeViewerTools(); strip != nil && strip.InAppBar() {
		if _, tools := m.viewerToolsMenu(strip); tools != nil {
			menu = tools
		}
	}
	if ed := m.EditorState.Editor; ed != nil && ed.IsOpen() && m.EditorState.ActiveView != "" {
		nerd := panelchrome.NerdFont(m.Theme)
		row := func(label, icon string, id ui.ActionID) ui.ContextMenuItem {
			return ui.ContextMenuItem{ID: "phone-tools/" + string(id), Label: label, Mark: ui.ActionIcon{Nerd: icon}.ForFont(nerd), Action: func() {
				m.menus.command, _ = m.runEditorContextAction(id)
			}}
		}
		var edit []ui.ContextMenuItem
		if !ed.ReadOnly() {
			edit = append(edit, row("Undo", "\uf0e2", "edit.undo"), row("Redo", "\uf01e", "edit.redo"))
		}
		edit = append(edit, row("Find", "\uf002", "edit.find"))
		if nb == nil { // they change the text of a file, which a notebook does not show
			edit = append(edit, row("Editor actions", "\uf0ad", "edit.actions"))
		}
		menu.Sections = append([]ui.ContextMenuSection{{Items: edit}}, menu.Sections...)
	}
	if len(menu.Sections) == 0 {
		return nil
	}
	// A phone opens every menu as a bottom sheet; no anchor places it.
	return m.openContextMenuPlaced(menu, func(int, int) (int, int) { return 0, 0 })
}

// openPhoneReviewTools opens the Tools sheet of the Git review the phone
// shows: its find bar, Refresh and the actions on all of its files.
func (m *App) openPhoneReviewTools() tea.Cmd {
	view := m.activeGitReview()
	if view == nil {
		return nil
	}
	nerd := panelchrome.NerdFont(m.Theme)
	var items []ui.ContextMenuItem
	for _, tool := range view.screen.Tools() {
		items = append(items, ui.ContextMenuItem{Label: tool.Label, Mark: tool.Icon.ForFont(nerd), Action: func() {
			m.runDetachedAsyncCmd(m.runGitReviewTool(view, tool))
		}})
	}
	return m.openContextMenuPlaced(ui.QuickMenu("Tools", items...), func(int, int) (int, int) { return 0, 0 })
}

// openPhoneSettingsMenu opens the commands of the settings page the phone
// shows, such as Restore defaults.
func (m *App) openPhoneSettingsMenu() tea.Cmd {
	page := m.activeSettingsPage()
	if page == nil {
		return nil
	}
	return m.openPhoneSettingsCommands(page, page.PhoneTitle(), page.PhoneMenu())
}

func (m *App) openPhoneSettingsCommands(page *settingsui.WorkspaceSettingsSurface, title string, commands []ui.ActionBarButton) tea.Cmd {
	if len(commands) == 0 {
		return nil
	}
	return m.openPhoneCommands(title, commands, func(action string) tea.Cmd {
		if m.activeSettingsPage() == page {
			m.settingsMenuResult(page)(page.HandleAction(ui.EventContext{}, ui.Action{ID: action}))
		}
		return nil
	})
}

// openSettingsListMenu opens the choices for the list of a settings page below
// their control, or as a sheet on a phone.
func (m *App) openSettingsListMenu(msg settingsui.ListMenuMsg) tea.Cmd {
	if m.phoneChrome() {
		return m.openPhoneSettingsCommands(msg.Page, msg.Title, msg.Choices)
	}
	items := make([]ui.ContextMenuItem, 0, len(msg.Choices))
	for _, choice := range msg.Choices {
		items = append(items, ui.ContextMenuItem{ID: choice.Action, Label: choice.Label, Checked: choice.On, Action: func() {
			if m.activeSettingsPage() == msg.Page {
				m.settingsMenuResult(msg.Page)(msg.Page.HandleAction(ui.EventContext{}, ui.Action{ID: choice.Action}))
			}
		}})
	}
	var at ui.Rect
	if rect, ok := m.screenRectOf(msg.Control); ok {
		at = ui.Rect{X: rect.X + msg.At.X, Y: rect.Y + msg.At.Y, W: 1, H: 1}
	}
	return m.openMenuFor(at, &ui.ContextMenuState{Title: msg.Title, Sections: []ui.ContextMenuSection{{Items: items}}})
}

// runGitReviewTool runs one command of the Tools sheet as its header button
// or its key does.
func (m *App) runGitReviewTool(view *gitReviewView, tool gitreview.Tool) tea.Cmd {
	if m.gitReviewForScreen(view.screen) != view {
		return nil
	}
	result := view.screen.HandleAction(ui.EventContext{}, ui.Action{ID: tool.Action, Payload: view.screen})
	m.rootHost.MarkLayout()
	if result.Action == nil {
		return nil
	}
	if tool.Action == ui.ActionOpenFind {
		m.openFindReplace(false)
		return nil
	}
	cmd, _ := m.handleGitReviewScreenAction(*result.Action)
	return cmd
}

// activeTabTitle names the tab the main area shows, or "" for the
// workspace home.
func (m *App) activeTabTitle() string {
	if m.Win == nil || m.mainAreaEmpty() {
		return ""
	}
	tab := m.Win.ActiveTab()
	if tab == nil {
		return ""
	}
	return tabName(*tab)
}

// tabName is the text that a tab shows.
func tabName(tab window.Tab) string { return firstNonempty(tab.DisplayTitle, tab.Title) }

// phoneShowsChat reports whether a phone has this agent's chat on screen.
func (m *App) phoneShowsChat(agentID string) bool {
	return m.phoneChrome() && !m.sidebarHostVisible() && m.phonePanel() == "" && m.activeAgentTabID() == agentID
}
