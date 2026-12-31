package viewmodel

import (
	"slices"
	"strings"

	"crude/tui/screens/activitybar"
	"crude/tui/ui"
)

// previousAgentMenu is the context menu of a saved chat's row.
func (m *App) previousAgentMenu(item ui.ListItem) *ui.ContextMenuState {
	id := strings.TrimPrefix(item.ID, sidebarItemPreviousPrefix)
	owner, generation := m.ws, m.workspaces.switchGen.Load()
	valid := func() bool { return m.ws == owner && generation == m.workspaces.switchGen.Load() }
	meta, _ := m.savedSession(id)
	name := agentLine(meta.AgentName.String)
	title := firstNonempty(chatTitle(meta), item.Label)
	return &ui.ContextMenuState{
		Title: activitybar.ViewAgents.Title(item.Label, m.rootHost.Tokens()),
		Sections: []ui.ContextMenuSection{
			{SectionLabel: "Chat", Items: slices.Concat([]ui.ContextMenuItem{
				{Label: "Open chat", Mark: m.menuMark(m.rootHost.Tokens().ChatIcon()), Action: func() {
					if valid() {
						m.runDetachedAsyncCmd(m.openPreviousAgent(id))
					}
				}},
				m.renameAgentItem(meta.ID, "", name),
			}, m.pinChatItems(meta.ID), []ui.ContextMenuItem{
				{Label: "Delete chat…", Mark: m.menuMark(ui.TrashIcon), Danger: true, Disabled: meta.ID == "", Action: func() {
					if valid() {
						m.runDetachedAsyncCmd(m.previewSessionClear(id))
					}
				}},
				{Label: "Copy title", Mark: m.menuMark(ui.CopyIcon), Action: func() { m.copyToClipboard(title) }},
				{Label: "Copy agent name", Mark: m.menuMark(ui.CopyIcon), Disabled: name == "", Action: func() { m.copyToClipboard(name) }},
				{Label: "Copy first prompt", Mark: m.menuMark(ui.CopyIcon), Disabled: meta.FirstPrompt.String == "", Action: func() { m.copyToClipboard(meta.FirstPrompt.String) }},
			})},
			m.agentViewActions(),
		},
	}
}

func (m *App) previousChildMenu(item ui.ListItem, target previousChildTarget) *ui.ContextMenuState {
	owner, generation := m.ws, m.workspaces.switchGen.Load()
	return &ui.ContextMenuState{Title: activitybar.ViewAgents.Title(item.Label, m.rootHost.Tokens()), Sections: []ui.ContextMenuSection{
		{SectionLabel: "Agent", Items: []ui.ContextMenuItem{
			{Label: "Open its chat", Mark: m.menuMark(m.rootHost.Tokens().ChatIcon()), Action: func() {
				if m.ws == owner && m.workspaces.switchGen.Load() == generation {
					m.runDetachedAsyncCmd(m.openPreviousAgent(target.rootSession))
				}
			}},
			m.renameAgentItem(target.rootSession, strings.TrimPrefix(item.ID, sidebarItemSavedChildPrefix), item.Label),
			{Label: "Copy agent name", Mark: m.menuMark(ui.CopyIcon), Action: func() { m.copyToClipboard(item.Label) }},
		}},
		m.agentViewActions(),
	}}
}

// actionShortcut is the live key hint of a registered action, if any.
func (m *App) actionShortcut(id ui.ActionID) string {
	if m.actionRegistry == nil {
		return ""
	}
	return ui.FormatShortcut(m.actionRegistry.HintFor(id))
}

// agentViewActions are the commands of Chats itself, at the end of every menu
// that it opens.
func (m *App) agentViewActions() ui.ContextMenuSection {
	return ui.ContextMenuSection{SectionLabel: "Chats", Items: append(m.newAgentItems(0),
		m.withMenuIcon(ui.HistoryIcon, ui.ContextMenuItem{Label: "Show all chats", Detail: m.actionShortcut(actionShowPreviousAgents), Action: m.showChats}),
	)}
}
