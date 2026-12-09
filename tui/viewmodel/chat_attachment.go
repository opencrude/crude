package viewmodel

import (
	"slices"

	tea "charm.land/bubbletea/v2"

	"crude/tui/chatprojection"
)

func (m *App) openChatAttachment(payload chatprojection.ChatAttachmentOpenPayload) tea.Cmd {
	list := m.activeMessageList()
	if list == nil {
		return nil
	}
	message := list.MessageByID(payload.MessageID)
	if message == nil || !payload.Target.Valid(message.Content) {
		return nil
	}
	retained := slices.Contains(message.Attachments, payload.Target)
	if !retained && payload.Target.ReferenceID == "" {
		if slices.Contains(message.ReferenceLabels, payload.Target.Label) {
			retained = true
		}
	}
	if !retained {
		return nil
	}
	if store := m.RefStore(); store != nil {
		if ref, ok := store.Reference(payload.Target.ReferenceID); ok && ref.Active() && m.ActiveSession != nil && ref.SessionID == m.ActiveSession.SessionID {
			return m.openReferenceIn(ref, true, m.attachmentDestinationFor(ref))
		}
	}
	m.Feedback.NotifyError("Attachment unavailable. Attach the original file again.")
	return nil
}
