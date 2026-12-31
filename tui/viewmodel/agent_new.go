package viewmodel

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/ui"
	"crude/tui/window"
)

// newAgentRequest is one explicit request for a new root agent from the
// palette, the tab rail, an empty pane or the Agents view.
type newAgentRequest struct {
	// lead is the agent and what it runs on. Empty uses this window's choice.
	lead sessionLead
	// incognito turns Incognito on before the agent appears, so a first
	// prompt can never reach the saved history.
	incognito bool
	// afterClear reports creation failure without implying that cleanup
	// can be retried or that the old conversation is still available.
	afterClear bool
	// draft is the unsent prompt that the new agent takes over.
	draft *carriedDraft
	// first is the message that the new agent starts with, from the prompt of
	// the start page.
	first string
}

// startNewAgent creates a root agent; the focused pane shows it.
func (m *App) startNewAgent(r newAgentRequest) tea.Cmd {
	if log := m.ws.Logger(); log != nil {
		log.Info("SESSION", "new_session_requested", "opening", m.sessions.lifecyclePending,
			"errand_opening", m.errand.ensureInFlight, "switching", m.workspaces.attachPending)
	}
	if r.draft == nil {
		r.draft = m.waitingDraft(r.incognito)
	}
	return m.remoteLifecycleCommand("", r)
}

// agentMenuFence keeps a menu action to the workspace that built the menu.
// A non-zero group is focused first, so the agent opens in that pane.
func (m *App) agentMenuFence(group window.GroupID) func(func()) func() {
	owner, generation := m.ws, m.workspaces.switchGen.Load()
	return func(action func()) func() {
		return func() {
			if m.ws != owner || generation != m.workspaces.switchGen.Load() {
				m.logAction("menu", "new agent dropped: the workspace changed")
				return
			}
			if group != 0 && m.Win != nil && m.Win.HasGroup(group) {
				m.focusMainGroup(group)
			}
			action()
		}
	}
}

// newAgentItems are the shared commands that start an agent: the tab rail,
// an empty pane and the Agents view show the same rows.
func (m *App) newAgentItems(group window.GroupID) []ui.ContextMenuItem {
	fence := m.agentMenuFence(group)
	start := func(r newAgentRequest) func() {
		return fence(func() { m.runDetachedAsyncCmd(m.startNewAgent(r)) })
	}
	_, private := m.ws.(shellport.IncognitoSessions)
	return []ui.ContextMenuItem{
		m.withMenuIcon(ui.AddIcon, ui.ContextMenuItem{Label: newChatTitle, Detail: m.menuShortcut("pane.new-session"), Action: start(newAgentRequest{})}),
		m.withMenuIcon(ui.ActionIcon{Nerd: ui.IncognitoIcon.Nerd}, ui.ContextMenuItem{Label: "New incognito chat", Disabled: !private, Action: start(newAgentRequest{incognito: true})}),
		m.withMenuIcon(ui.PersonIcon, ui.ContextMenuItem{Label: "New chat with", Submenu: m.newAgentWithMenu(group)}),
	}
}

// newTabMenu lists what a new tab of group can hold: an agent, with an account
// of the person's choice, a terminal or a file. The tab bar, a window and the
// start page open the same menu.
func (m *App) newTabMenu(group window.GroupID) *ui.ContextMenuState {
	fence := m.agentMenuFence(group)
	menu := &ui.ContextMenuState{Title: "New tab", SearchPlaceholder: "Find a chat, a tab or a file", Sections: []ui.ContextMenuSection{
		{Searchable: true, Items: append(m.newAgentItems(group), m.restoreAgentItem(group))},
	}}
	menu.Sections = append(menu.Sections, ui.ContextMenuSection{Searchable: true, Items: []ui.ContextMenuItem{
		m.withMenuIcon(ui.ActionIcon{Nerd: ui.TerminalIcon.Nerd}, ui.ContextMenuItem{Label: "New terminal", Detail: m.menuShortcut("terminal.new"), Action: fence(func() { m.runDetachedAsyncCmd(m.openNewTerminal()) })}),
		m.withMenuIcon(ui.FileIcon, ui.ContextMenuItem{Label: "New file", Action: fence(func() { m.runDetachedAsyncCmd(m.createPaneUntitled(m.targetGroup(group))) })}),
		m.withMenuIcon(ui.OpenFileIcon, ui.ContextMenuItem{Label: "Open file…", Detail: m.menuShortcut("pane.open-file"), Action: fence(func() { m.openPaneFilePicker(m.targetGroup(group)) })}),
	}})
	m.addNewTabSearch(menu, group)
	return menu
}

// addNewTabSearch lets the search of the + menu also find what exists already:
// an open tab, an earlier agent, or a file of the project with these words.
func (m *App) addNewTabSearch(menu *ui.ContextMenuState, group window.GroupID) {
	fence, tokens := m.agentMenuFence(0), m.rootHost.Tokens()
	var tabs []ui.ContextMenuItem
	for _, tab := range m.Win.Tabs() {
		item := ui.ContextMenuItem{ID: fmt.Sprintf("tab/%d", tab.ID), Label: tabName(tab), Detail: tab.LabelDetail, Action: fence(func() {
			if i := m.Win.IndexOf(tab.ID); i >= 0 {
				m.Win.SwitchTo(i)
				m.handleTabSwitch()
			}
		})}
		switch agent := m.agentIDFromTabTitle(tab.Title); {
		case agent != "":
			item.Mark = ui.AgentIcon.ForFont(tokens.NerdFont())
			if node := m.ws.AgentMgr().Node(agent); node != nil {
				item.Mark = m.chatIcon(node)
			}
		case m.isEditorTabTitle(tab.Title):
			item.FilePath = m.editorPathFromTabTitle(tab.Title)
		}
		tabs = append(tabs, item)
	}
	if len(tabs) > 0 {
		menu.Sections = append(menu.Sections, ui.ContextMenuSection{SectionLabel: "Open tabs", Searchable: true, SearchOnly: true, Items: tabs})
	}
	for _, section := range m.restoreAgentMenu(group).Sections {
		section.SectionLabel = strings.TrimSpace("Chats · " + strings.ToLower(section.SectionLabel))
		section.SearchOnly = true
		menu.Sections = append(menu.Sections, section)
	}
	files := m.withMenuIcon(ui.FindIcon, ui.ContextMenuItem{Label: "Find in file names", Detail: m.menuShortcut("search.file.open"), AnyQuery: true})
	files.Action = m.agentMenuFence(group)(func() { m.runDetachedAsyncCmd(m.goToFileNamed(menu.Query)) })
	menu.Sections = append(menu.Sections, ui.ContextMenuSection{Searchable: true, SearchOnly: true, Items: []ui.ContextMenuItem{files}})
}

// targetGroup is group, or the focused pane when a menu names none.
func (m *App) targetGroup(group window.GroupID) window.GroupID {
	if group == 0 {
		return m.Win.ActiveGroup()
	}
	return group
}

// restoreAgentItem opens the chats that have no tab. It is disabled, not a
// dead end, when there is nothing to restore; Detail is for shortcuts only.
func (m *App) restoreAgentItem(group window.GroupID) ui.ContextMenuItem {
	if group != 0 && m.Win.HasGroup(group) && m.Win.GroupActiveTab(group) == nil && !m.mainAreaEmpty() {
		return ui.ContextMenuItem{Label: "Open a chat", Mark: m.menuMark(ui.HistoryIcon), Action: m.agentMenuFence(group)(func() { m.openRestoreAgentForGroup(group) })}
	}
	menu := m.restoreAgentMenu(group)
	if !menu.HasRows() {
		return ui.ContextMenuItem{Label: "Open a chat", Mark: m.menuMark(ui.HistoryIcon), Disabled: true}
	}
	return ui.ContextMenuItem{Label: "Open a chat", Mark: m.menuMark(ui.HistoryIcon), Submenu: menu}
}

// restoreAgentMenu lists the chats without a tab in the groups of the sidebar.
// One search filters all of them.
func (m *App) restoreAgentMenu(group window.GroupID) *ui.ContextMenuState {
	fence := m.agentMenuFence(group)
	menu := &ui.ContextMenuState{Title: "Open a chat", SearchPlaceholder: "Search chats"}
	var cache chatRowsCache
	title := ""
	for _, row := range m.chatRows(&cache, false) {
		if row.Header {
			title = row.Label
			continue
		}
		id, live := strings.CutPrefix(row.ID, "agent:")
		if row.Spacer || row.Depth > 0 || live && !m.AgentView.IsHidden(id) {
			continue
		}
		if last := len(menu.Sections) - 1; last < 0 || menu.Sections[last].SectionLabel != title {
			menu.Sections = append(menu.Sections, ui.ContextMenuSection{SectionLabel: title, Searchable: true})
		}
		section := &menu.Sections[len(menu.Sections)-1]
		section.Items = append(section.Items, chatMenuItem(row, fence(func() { m.runDetachedAsyncCmd(m.activateChatRow(row, m.openPreviousAgent)) })))
	}
	if programs := m.programSessionItems(fence); len(programs) > 0 {
		menu.Sections = append(menu.Sections, ui.ContextMenuSection{Items: programs})
	}
	return menu
}

// chatMenuItem is the menu row of a chat.
func chatMenuItem(row ui.ListItem, open func()) ui.ContextMenuItem {
	return ui.ContextMenuItem{ID: row.ID, Label: row.Label, Detail: row.Detail, Mark: row.Icon, SearchText: row.SearchText, Action: open}
}

// openAgentChoice opens a palette-launched agent menu near the top center.
func (m *App) openAgentChoice(menu *ui.ContextMenuState) tea.Cmd {
	if !menu.HasRows() && menu.Prepare == nil {
		m.Feedback.NotifyInfo("No other chats yet.")
		return nil
	}
	return m.openMenuFor(ui.Rect{}, menu)
}
