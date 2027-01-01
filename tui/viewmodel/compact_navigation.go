package viewmodel

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/activitybar"
	"crude/tui/screens/agentrail"
	"crude/tui/screens/panelchrome"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/screens/shellfooter"
	"crude/tui/screens/termdock"
	"crude/tui/ui"
	"crude/tui/window"
	"crude/workspace/docsave"
)

func (m *App) leaveCompactNavigator() {
	if m.compactShell() && m.FocusStack.Top() == FocusTree {
		m.FocusStack.Pop()
		m.forceFrame()
	}
}

// navGroup places a destination in the navigation drawer.
type navGroup uint8

const (
	navPlaces  navGroup = iota // the sidebar tools
	navWork                    // terminals, Git and commands
	navSession                 // the open chat's session
	navPinned                  // Errand and Settings, at the bottom of the drawer
	navTabs                    // the open tabs of a phone, which shows no tab strip
)

// navDestination is one place or action of the shell navigation. The
// desktop rail overflow and the phone drawer show the same list.
type navDestination struct {
	id, label, icon, badge string
	group                  navGroup
	active, danger, alert  bool
	run                    func() tea.Cmd
	close                  func() tea.Cmd // closes the place, such as an open file
	stay                   bool           // the drawer stays open
	inside                 bool           // active for a page inside the place: its row still goes to it
}

// navigationDestinations lists the places and, for a phone, the actions
// that its narrow screen keeps out of the header and the footer.
func (m *App) navigationDestinations() []navDestination {
	nerdFont := panelchrome.NerdFont(m.Theme)
	icon := func(nerd, plain string) string {
		if nerdFont {
			return nerd
		}
		return plain
	}
	var list []navDestination
	// A phone's tab bar holds Agents, Files, Changes and Terminal, and the
	// drawer's header opens Workspaces; no row repeats them.
	phone := m.phoneChrome()
	for _, view := range activitybar.Views() {
		if phone && (view == activityFiles || view == activityAgents || view == activityWorkspaces) {
			continue
		}
		d := navDestination{id: fmt.Sprintf("view:%d", view), label: view.Label(), icon: view.Icon(m.rootHost.Tokens()),
			active: m.sidebarHostVisible() && m.activity.view == view, run: func() tea.Cmd { return m.toggleActivity(view) }}
		if view == activityFiles && m.compactShell() {
			d.label = "Files"
		}
		if m.activity.bar != nil {
			if n := m.activity.bar.BadgeCount(view); n > 0 {
				d.badge = fmt.Sprint(n)
			}
		}
		if view == activitySettings {
			if errand, ok := m.errandState(); ok {
				e := navDestination{id: activitybar.ActionErrand, label: "Errand", icon: m.rootHost.Tokens().Glyphs().Errand, group: navPinned, run: m.openErrandMenu, alert: errand.Ink == ui.ColorWarning}
				if errand.Metered {
					e.badge = fmt.Sprintf("%d%%", errand.Left)
				}
				list = append(list, e)
			}
			d.group = navPinned
			if phone && m.activeSettingsPage() != nil && !m.sidebarHostVisible() && m.phonePanel() == "" {
				d.active, d.inside = true, true // the row goes back to the list of pages
			}
		}
		list = append(list, d)
	}
	if !m.compactShell() {
		return list
	}
	// The narrow header and footer have no room for these.
	work := func(id, label, nerd, plain string, run func() tea.Cmd) navDestination {
		return navDestination{id: id, label: label, icon: icon(nerd, plain), group: navWork, run: func() tea.Cmd {
			m.leaveCompactNavigator()
			return run()
		}}
	}
	if phone {
		list = append(list, m.phoneTabDestinations()...)
		list = append(list, m.phoneWorkspaceDestinations()...)
	} else {
		git := work("git", "Git", ui.BranchIcon.Nerd, "", m.toggleGitPanel)
		git.active = m.gitPanelOpen()
		if m.git.panel != nil {
			git.badge, _ = gitChanges(panelchrome.NerdFont(m.Theme), m.git.panel.Snapshot())
		}
		list = append(list, work("terminal", "Terminal", "\U000f018d", "", func() tea.Cmd { m.openTerminalPicker(); return nil }), git)
	}
	list = append(list, work("palette", "Command Palette", "\uf0e7", "", func() tea.Cmd { _, cmd := m.toggleCommandPalette(); return cmd }))
	if owner := m.activeSessionDeck(); owner != nil && m.ActiveSession != nil {
		session := work("session-settings", "Session Settings", "\uf1de", "", func() tea.Cmd {
			if owner == m.activeSessionDeck() {
				m.openSessionSettings()
			}
			return nil
		})
		panel := owner.deck.Active()
		session.active = panel != nil && panel.ID == sessionSettingsPanelID && owner.deckFocused && !m.sidebarHostVisible()
		session.group = navSession
		list = append(list, session)
	}
	if len(m.Win.GroupIDs()) > 1 {
		list = append(list, work("panes", "Panes", "\uf0db", "", m.openMainPaneMenu))
	}
	if target := m.currentStopTarget(m.activeAgentTabID()); target.agent != "" {
		stop := work("stop", "Stop agent", "\uf04d", "", func() tea.Cmd {
			if m.currentStopTarget(target.agent) == target {
				m.requestStopAgent(target.agent)
			}
			return nil
		})
		stop.danger, stop.group = true, navSession
		list = append(list, stop)
	}
	return list
}

// openNavigationMenu is Menu: the drawer on a phone, the rail overflow on
// a desktop.
func (m *App) openNavigationMenu() {
	if m.compactShell() {
		m.openNavigationDrawer()
		return
	}
	var tools []ui.ContextMenuItem
	for _, d := range m.navigationDestinations() {
		tools = append(tools, ui.ContextMenuItem{Label: d.label, Checked: d.active, Action: func() { m.runDetachedAsyncCmd(d.run()) }})
	}
	menu := &ui.ContextMenuState{Title: "Navigation", Sections: []ui.ContextMenuSection{{Items: tools}}}
	m.openContextMenuState(tea.Mouse{X: m.frameLeftCol() + m.activityChromeWidth(), Y: m.shellTopRow()}, menu)
}

// compactFooter fits navigation and the primary action into a phone's
// footer. A finger gets a dock: the destinations share the strip evenly, so
// each press area is wide. A mouse gets compact pills. More uses the normal
// footer projection, including panels with urgent notices.
func (m *App) compactFooter(panels []shellfooter.Segment) (dock, right []shellfooter.Segment) {
	pill := func(label, action string) shellfooter.Segment {
		return shellfooter.Segment{Text: label, Action: action, FillRole: ui.ColorDiffHunk, Pill: true}
	}
	if m.touchViewer() {
		return m.phoneTabs(), nil // Send and Stop belong to the composer.
	}
	// Settings retains its field help and scope. An open dock must keep
	// its own close/toggle action visible.
	if m.activeSettingsPage() != nil && !m.sidebarHostVisible() {
		return nil, panels
	}
	for _, panel := range panels {
		if panel.Active {
			return nil, panels
		}
	}
	more := pill("More", "footer-more")
	more.Priority = -1
	for _, p := range panels {
		if p.Blink || p.Attention && (!more.Attention || p.FillRole == ui.ColorError) {
			more.Attention, more.Blink, more.FillRole = true, p.Blink, p.FillRole
			if p.Blink {
				break
			}
		}
	}
	right = make([]shellfooter.Segment, 0, 8)
	if m.usableWidth() >= 40 {
		right = append(right, pill("Files", "phone.files"), pill("Chats", "phone.agents"))
	}
	right = append(right, more)
	for _, p := range panels {
		if p.Indicator != "" {
			right = append(right, p)
		}
	}
	if m.sidebarHostVisible() || m.termDockOwnsKeys() || m.sessionDeckCapturesInput() {
		return dock, right
	}
	if m.EditorState.ActiveView != "" {
		edit := pill("Edit", "phone.edit")
		edit.TargetID = m.EditorState.ActiveView
		edit.Priority = -1
		right = append(right, edit)
	}
	// The footer already has the controls of a running conversation.
	if primary := m.compactPrimary(); primary.Text != "" && (m.voice.activity == "" || !isVoiceButton(primary.Action)) {
		if primary.Compact != "" && (m.usableWidth() < 40 || len(right) > 3) {
			primary.Text = primary.Compact
		}
		right = append(right, primary)
	}
	return dock, right
}

func (m *App) compactPrimary() shellfooter.Segment {
	s := shellfooter.Segment{FillRole: ui.ColorAccent, Pill: true, Primary: true, Attention: true, Priority: -1}
	if path := m.EditorState.ActiveView; path != "" {
		s.Text, s.Action, s.TargetID = "Save", "phone.save", path
		return s
	}
	id := m.activeAgentTabID()
	if id == "" {
		return shellfooter.Segment{}
	}
	node := m.AgentView.ActiveNode()
	steering, blocked, _ := m.composerRunMode(node)
	draft := m.composer.input
	s.Text = "Send"
	if !draft.HasDraftText() {
		talk, canTalk := m.voicePrimary(id)
		if canTalk && m.voice.activity != "" {
			return talk // a running conversation keeps the button
		}
		if canTalk && (!m.compactShell() || m.currentStopTarget(id).agent == "") && (node == nil || node.State == nil || !node.State.Cancelling) {
			return talk // the desktop has Stop beside the activity
		}
		if node != nil && node.State != nil && node.State.Cancelling {
			s.Text = "Stopping…"
		} else if target := m.currentStopTarget(id); target.agent != "" {
			s.Text, s.Action, s.FillRole = "Stop", "phone.stop", ui.ColorError
			s.TargetID = target.key()
			return s
		}
	} else if !blocked && !draft.Sending() && !draft.SlashActive() && !draft.MentionActive() {
		if steering {
			s.Text, s.Compact = "Send follow-up", "Note"
		}
		s.Action = "phone.send"
		s.TargetID = fmt.Sprintf("%d:%q:%d:%d:%t:%s", m.workspaces.switchGen.Load(), id, draft.DraftEpoch(), draft.DraftRevision(), steering, m.currentStopTarget(id).key())
		return s
	}
	s.Role = ui.ColorMuted
	return s
}

// The posted action must still belong to the same draft, file, or exact run.
func (m *App) runCompactAction(action, target string) tea.Cmd {
	if action == voiceTurnsAction && target == m.voiceTarget() {
		return m.switchVoiceTurns()
	}
	if action == voiceFooterAction && target == m.voiceTarget() {
		m.stopVoice()
		m.forceFrame()
		return nil
	}
	if !m.compactShell() && action != "phone.send" && !isVoiceButton(action) || m.compactShell() && m.sidebarHostVisible() || m.focusedPopup() != nil || m.termDockOwnsKeys() || m.sessionDeckCapturesInput() {
		return nil
	}
	if action == "phone.edit" {
		if target == m.EditorState.ActiveView {
			return m.openEditorActions()
		}
		return nil
	}
	s := m.compactPrimary()
	if s.Action != action || s.TargetID != target {
		return nil
	}
	if isVoiceButton(action) {
		return m.pressVoice(action)
	}
	switch action {
	case "phone.save":
		return m.requestActiveEditorSave(docsave.Manual)
	case "phone.stop":
		m.requestStopAgent(m.activeAgentTabID())
	case "phone.send":
		var cmds []tea.Cmd
		_, cmd := m.dispatchChatKey(tea.KeyPressMsg{Code: tea.KeyEnter}, &cmds)
		return cmd
	}
	return nil
}

// phoneTab names the phone tab bar's destinations. Each tab's list is its
// root; a chat or a file opened from the list belongs to the same tab.
type phoneTab uint8

const (
	phoneTabNone phoneTab = iota
	phoneTabChats
	phoneTabFiles
	phoneTabChanges
	phoneTabTerminal
)

// activePhoneTab is the tab the person is in now.
func (m *App) activePhoneTab() phoneTab {
	if pick := m.details.pick; m.details.open && pick != nil {
		// The details of a row belong to the list that has the row.
		switch {
		case pick.file != "":
			return phoneTabFiles
		case pick.node != nil, pick.saved != "", pick.foreign != nil:
			return phoneTabChats
		}
	}
	switch {
	case m.gitPanelOpen():
		return phoneTabChanges
	case m.panelShown(termdock.PanelTerminal):
		return phoneTabTerminal
	case m.phonePanel() != "":
		return phoneTabNone // Problems, Performance or Workspace, from the drawer
	case m.sidebarHostVisible() && m.activity.view == activityAgents:
		return phoneTabChats
	case m.sidebarHostVisible() && m.activity.view == activityFiles:
		return phoneTabFiles
	case m.sidebarHostVisible():
		return phoneTabNone
	case m.activeAgentTabID() != "":
		return phoneTabChats
	case m.EditorState.ActiveView != "":
		return phoneTabFiles
	}
	// A file opened in a viewer (a picture, a PDF) belongs to Files as an
	// editor does, and a Git review to Changes.
	if tab := m.Win.ActiveTab(); tab != nil && !m.mainAreaEmpty() {
		switch tab.Resource.Kind {
		case window.ResourceDocument, window.ResourceLocalDiff:
			return phoneTabFiles
		case window.ResourceGitReview:
			return phoneTabChanges
		}
	}
	return phoneTabNone
}

// phoneTabs is the phone tab bar: four destinations in equal shares, the
// same on every screen. It holds no actions: Save lives in the app bar and
// Send in the composer. Git carries the count of changed files, as the
// desktop header does.
func (m *App) phoneTabs() []shellfooter.Segment {
	nerdFont := panelchrome.NerdFont(m.Theme)
	active := m.activePhoneTab()
	tab := func(label, action, icon string, id phoneTab) shellfooter.Segment {
		s := shellfooter.Segment{Text: label, Action: action, Role: ui.ColorMuted, Active: active == id}
		if nerdFont {
			s.Icon = icon
		}
		return s
	}
	tabs := []shellfooter.Segment{
		tab("Chats", "phone.chats", activityAgents.Icon(m.rootHost.Tokens()), phoneTabChats),
		tab("Files", "phone.files", activityFiles.Icon(m.rootHost.Tokens()), phoneTabFiles),
		tab("Git", "git", ui.BranchIcon.Nerd, phoneTabChanges),
		tab("Terminal", "terminals", ui.TerminalIcon.ForFont(true), phoneTabTerminal),
	}
	if m.git.panel != nil {
		// A tab has room for one count. The top of the drawer has all.
		snapshot := m.git.panel.Snapshot()
		if n := len(snapshot.Changes); n > 0 {
			tabs[2].Indicator = strconv.Itoa(n)
		}
		_, label := gitChanges(nerdFont, snapshot)
		tabs[2].Detail = label
	}
	return tabs
}

// drawerTabs is how many open tabs the phone drawer lists before Show all.
const drawerTabs = 5

// phoneTabDestinations lists the open tabs for the phone drawer, the way
// the tab strip lists them on a wider screen: each opens or closes its exact
// tab. A long list starts folded, so the tools stay in reach; the tab on
// screen always shows.
func (m *App) phoneTabDestinations() []navDestination {
	if m.Win == nil {
		return nil
	}
	nerd := panelchrome.NerdFont(m.Theme)
	active := m.Win.ActiveTab()
	main := !m.mainAreaEmpty() && !m.sidebarHostVisible() && m.phonePanel() == ""
	var list []navDestination
	for _, tab := range m.Win.Tabs() {
		if tab.Resource.Kind == window.ResourceSettings {
			continue // the pinned Settings row lists the pages
		}
		label := tab.DisplayTitle
		if label == "" {
			label = tab.Title
		}
		icon, _ := m.tabIcon(tab)
		switch {
		case m.isAgentTabTitle(tab.Title):
			icon = ui.AgentIcon.ForFont(nerd)
			if m.ws != nil && m.ws.AgentMgr() != nil {
				if node := m.ws.AgentMgr().Node(m.agentIDFromTabTitle(tab.Title)); node != nil {
					label = m.chatLabel(node)
					icon = m.chatIcon(node)
				}
			}
		case icon == "" && tab.Resource.Kind == window.ResourcePanel:
			icon = ui.TerminalIcon.ForFont(nerd)
		case tab.Resource.Kind == window.ResourceGitReview:
			icon = ui.BranchIcon.Nerd // the Changes icon of the tab bar
		case icon == "" && nerd:
			icon = ui.FileIcon.Nerd // a file
		}
		if !nerd {
			icon = ""
		}
		badge := ""
		if ed := m.editorForTab(tab.ID); ed != nil && ed.Modified() {
			badge = "●"
		}
		id := tab.ID
		var closeTab func() tea.Cmd
		if tab.Closable && (!tab.Pinned || m.Win.TabCount() == 1) {
			closeTab = func() tea.Cmd { return m.handleAgentTabClose(m.Win.IndexOf(id)) }
		}
		list = append(list, navDestination{id: drawerTabID(id), label: label, icon: icon, badge: badge, group: navTabs, close: closeTab,
			active: main && active != nil && active.ID == id, run: func() tea.Cmd {
				index := m.Win.IndexOf(id)
				if index < 0 {
					return nil
				}
				m.Win.SwitchTo(index)
				m.handleTabSwitch()
				m.releaseTabBarFocus()
				m.showPhoneMain()
				return nil
			}})
	}
	if len(list) <= drawerTabs+1 || m.drawer.allTabs {
		return list
	}
	all := len(list)
	if at := slices.IndexFunc(list, func(d navDestination) bool { return d.active }); at >= drawerTabs {
		list[drawerTabs-1] = list[at]
	}
	more := ""
	if nerd {
		more = "\uf141"
	}
	return append(list[:drawerTabs], navDestination{id: "tabs:all", label: fmt.Sprintf("Show all %d", all), icon: more, group: navTabs, stay: true,
		run: func() tea.Cmd {
			m.drawer.allTabs = true
			m.refreshDrawer()
			return nil
		}})
}

// drawerTabID is the drawer row of an open tab.
func drawerTabID(id window.TabID) string { return fmt.Sprintf("tab:%d", id) }

// phoneWorkspaceDestinations lists the workspace places of the desktop
// footer that the phone tab bar does not hold: Problems, Workspace,
// Performance and the Notices, Jobs and MCP server counts. Each opens the
// same page as its footer control, with its count on the row.
func (m *App) phoneWorkspaceDestinations() []navDestination {
	var list []navDestination
	for _, p := range m.footerStatusSegments() {
		if p.Action == "" || p.Action == "git" || p.Action == "terminals" {
			continue
		}
		label := strings.TrimSpace(strings.TrimSuffix(p.Text, p.Indicator))
		if p.Action == "problems" {
			label = "Problems"
			if m.problems.errors+m.problems.warnings > 0 {
				p.Indicator = strconv.Itoa(m.problems.errors + m.problems.warnings)
			}
		}
		icon := p.Icon
		switch {
		case p.Action == "problems":
			icon = ui.ProblemsIcon.ForFont(panelchrome.NerdFont(m.Theme))
		case icon == "@":
			// The footer writes the count as @1; a row has an icon of its own.
			icon = settingsui.PageMCP.Icon(panelchrome.NerdFont(m.Theme))
		}
		action, target := p.Action, p.TargetID
		list = append(list, navDestination{id: "footer:" + action, label: label, icon: icon, badge: p.Indicator, group: navWork,
			active: p.Active, alert: p.Action == "problems" && m.problems.errors > 0 || p.Action == "performance" && m.performanceDrawerAlert(),
			run: func() tea.Cmd {
				return func() tea.Msg { return shellfooter.ActionMsg{Action: action, TargetID: target} }
			}})
		if action == "workspace" {
			list = append(list, navDestination{id: agentrail.ActionDetails, label: "Details", icon: ui.DetailsIcon.ForFont(m.rootHost.Tokens().NerdFont()), group: navWork, run: func() tea.Cmd { return m.toggleDetails(false) }})
		}
	}
	return list
}

// showPhoneMain shows the main area on a phone: the open tab, without a
// tab's list or a panel over it. Panels and their work stay open.
func (m *App) showPhoneMain() {
	m.closePhonePanel()
	m.leaveCompactNavigator()
}

// phonePanel is the docked panel that takes a phone's whole screen, such as
// Changes or Problems, or "" when none is open.
func (m *App) phonePanel() string {
	if dock := m.terminals.dock; dock != nil && dock.IsOpen() {
		return dock.ActivePanel()
	}
	return ""
}

// closePhonePanel closes the panel that covers a phone's screen, whichever
// it is, so that the place the person chose shows. Its work continues.
func (m *App) closePhonePanel() {
	switch panel := m.phonePanel(); panel {
	case "":
	case termdock.PanelGit:
		m.toggleGitPanel()
	default:
		m.toggleWorkspacePanel(panel)
	}
}

// showPhoneList opens a tab's list, the root of the tab: Chats shows the
// agents and their chats, Files the project files. An open panel closes so
// the list takes the screen.
func (m *App) showPhoneList(view activitybar.View) tea.Cmd {
	if m.sidebarHostVisible() && m.activity.view == view {
		m.closePhonePanel()
		return nil
	}
	return m.toggleActivity(view)
}
