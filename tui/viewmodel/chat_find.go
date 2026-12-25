package viewmodel

import (
	tea "charm.land/bubbletea/v2"
)

// chatFindChord reports whether msg opens find in the active chat.
func (m *App) chatFindChord(msg tea.KeyPressMsg) bool {
	if m.actionRegistry == nil || m.chat.screen == nil || m.rootHost == nil || m.chat.rect.Empty() || m.AgentView.ActiveNode() == nil {
		return false
	}
	match := m.actionRegistry.MatchContext("chat", msg)
	return match != nil && match.ID == "chat.find"
}

// openChatFind searches the active chat. A long chat reads its earlier
// messages for the search.
func (m *App) openChatFind() {
	if m.chat.screen == nil || m.chat.rect.Empty() {
		return
	}
	m.openFind(transcriptTarget{app: m, screen: m.chat.screen}, m.chat.rect, false)
	m.runDetachedAsyncCmd(m.readEarlierChat(m.chat.screen, true))
	m.refreshFindReplacePopup()
}

// closeChatFind ends the search of a conversation that does not show any more.
func (m *App) closeChatFind() {
	if m.find.inChat() {
		m.closeFindReplace()
	}
}

// chatFindPending reports whether a visible chat still counts matches, so the
// shell keeps frames coming until the count is final.
func (f *findFeature) chatFindPending() bool {
	screen := f.transcript()
	return screen != nil && screen.FindPending()
}
