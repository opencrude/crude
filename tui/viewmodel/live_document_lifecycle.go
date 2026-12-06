package viewmodel

import (
	"crude/core/shellport"
	"crude/workspace/document"
)

// Fence before clearing the UI's accepted publications: tokens held by the
// ingress queue become stale too, including a switch away and back to this port.
func (m *App) fenceLiveDocumentTopics() {
	if epoch, ok := m.ws.(shellport.LiveDocumentEpoch); ok {
		epoch.FenceDocumentTopics()
	}
	clear(m.lsp.pendingInsights)
	for id, msg := range m.editor.pendingTopics {
		if msg.Done != nil {
			msg.Done(document.ErrOwner)
		}
		delete(m.editor.pendingTopics, id)
	}
	for _, state := range m.editor.live {
		if state.topic != nil && state.topic.Done != nil {
			state.topic.Done(document.ErrOwner)
		}
		state.topic = nil
		state.topicReady = false
		state.sync = false
	}
}

func (m *App) resumeLiveDocumentTopics() {
	if epoch, ok := m.ws.(shellport.LiveDocumentEpoch); ok {
		epoch.ResumeDocumentTopics()
	}
}
