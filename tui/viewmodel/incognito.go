package viewmodel

import (
	"context"
	"time"

	tea "charm.land/bubbletea/v2"
	"crude/core/shellport"
)

type incognitoMsg struct {
	owner         shellport.Workspace
	generation    uint64
	id            string
	err, draftErr error
	enabled       bool
}

func (m *App) incognitoAgent(id string) bool {
	if id == "" || m.ws == nil {
		return false
	}
	owner := m.ws.SessionForAgent(id)
	return owner != nil && owner.Incognito
}

func (m *App) toggleIncognito(id string) tea.Cmd {
	if m.agents.privacyPending != "" {
		return nil
	}
	session := m.ws.SessionForAgent(id)
	service, ok := m.ws.(shellport.IncognitoSessions)
	if !ok || session == nil || !session.CanIncognito || session.AgentID != id || m.composer.inputAdmissionPending(id) {
		m.Feedback.NotifyInfo("Use Incognito in a new empty agent in this window.")
		return nil
	}
	msg := incognitoMsg{owner: m.ws, generation: m.workspaces.switchGen.Load(), id: id, enabled: !session.Incognito}
	sessionID := session.SessionID
	m.agents.privacyPending = id
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		msg.err = service.SetIncognito(ctx, sessionID, msg.enabled)
		return msg
	}
}

func (m *App) applyIncognito(msg incognitoMsg) {
	if msg.owner != m.ws || msg.generation != m.workspaces.switchGen.Load() {
		return
	}
	if msg.id == "" {
		if msg.draftErr != nil {
			m.Feedback.NotifyFailure("Could not remove the previous Incognito draft", msg.draftErr)
		}
		return
	}
	if m.agents.privacyPending != msg.id {
		return
	}
	m.agents.privacyPending = ""
	if msg.err != nil {
		m.showOperationError("Could not confirm Incognito", msg.err)
		return
	}
	if msg.enabled {
		m.reportIncognito()
	} else {
		m.Feedback.NotifyInfo("Incognito is off.")
	}
	m.forceFrame()
}

func (m *App) forgetPrivateDraft(record *composerDraftRecord) tea.Cmd {
	owner, generation := m.ws, m.workspaces.switchGen.Load()
	return func() tea.Msg {
		return incognitoMsg{owner: owner, generation: generation, draftErr: record.clearPrevious()}
	}
}

// incognitoNotice says what Incognito does, in the words of the phone's
// Incognito empty state.
const incognitoNotice = "Incognito: this chat clears when you disconnect."

// reportIncognito confirms that a chat is Incognito. A phone shows it on
// the chat itself (its empty state and app bar), so only a wider screen
// gets the notice.
func (m *App) reportIncognito() {
	if m.Feedback != nil && !m.phoneChrome() {
		m.Feedback.NotifyInfo(incognitoNotice)
	}
}
