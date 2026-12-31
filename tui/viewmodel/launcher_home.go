package viewmodel

import (
	"cmp"
	"crude/agent/sessionimport"
	"strings"

	"crude/tui/ui"
)

// homeRows is the most agents that workspace home offers.
const homeRows = 5

// homeChats are the agents to go on with: the open ones, the one that needs
// the person most first, then the ones used last. The phone page of workspace
// home has a card for the first one. An open one has no title of its own on
// its row in the Agents view, so its saved session gives it, or else the task
// that it got.
func (m *App) homeChats() []ui.ListItem {
	var chats []ui.ListItem
	for _, item := range m.agentTreeItems(false) {
		if item.Depth > 0 || len(chats) == homeRows {
			continue
		}
		id := strings.TrimPrefix(item.ID, "agent:")
		if session := m.ws.SessionsByAgent()[id]; session != nil && item.LabelSuffix == "" {
			if meta, ok := m.savedSession(session.SessionID); ok {
				item.LabelSuffix = agentLine(cmp.Or(meta.HistoryTitle, promptLine(meta.FirstPrompt.String)))
			}
		}
		if node := m.ws.AgentMgr().Node(id); item.LabelSuffix == "" && node != nil && node.State != nil {
			item.LabelSuffix = promptLine(node.State.Messages.Brief())
		}
		item.Prose, item.Active = true, false
		chats = append(chats, item)
	}
	saved, _ := m.savedAgentRows(&m.agents.previousRows, m.syncAgentSections(), m.activity.searchingAgents())
	for _, item := range saved {
		if len(chats) == homeRows {
			break
		}
		id, previous := strings.CutPrefix(item.ID, sidebarItemPreviousPrefix)
		_, foreign := item.Payload.(sessionimport.Entry)
		if item.Depth > 0 || !previous && !foreign {
			continue
		}
		// Work that is not finished says so in place of its time, which its
		// place in the list also tells.
		if meta, ok := m.savedSession(id); ok {
			if state := savedAgentState(meta.HistoryOutcome); state.word != "" && state.tone != agentFinishedTone {
				item.Detail = strings.ToLower(state.word)
			}
		}
		chats = append(chats, item)
	}
	finished := ui.SuccessIcon.ForFont(m.rootHost.Tokens().NerdFont())
	for i := range chats {
		if chats[i].Icon == finished {
			chats[i].IconTone = agentQuietTone
		}
	}
	return chats
}
