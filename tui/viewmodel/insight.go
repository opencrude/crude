package viewmodel

import (
	"crude/core/shellport"
	"crude/types/insight"
	"crude/workspace/document"
)

func (m *App) applyDocumentInsight(msg shellport.DocumentInsightMsg) {
	finish := func(err error) {
		if msg.Done != nil {
			msg.Done(err)
		}
	}
	if msg.Owner != m.ws || msg.Valid != nil && !msg.Valid() {
		finish(document.ErrOwner)
		return
	}
	found := false
	for ed := range m.editor.live {
		if ed.IsOpen() && ed.DocumentState().DocumentID == msg.View.DocumentID {
			found = true
			ed.InstallDocumentInsight(msg.View)
		}
	}
	if !found {
		// Open registration can publish before its asynchronous editor mounts.
		// Cache one derived result per actual subscribed document, with the same
		// exact-open token. ACKing it cannot mutate or acknowledge source.
		if m.lsp.pendingInsights == nil {
			m.lsp.pendingInsights = make(map[string]shellport.DocumentInsightMsg)
		}
		cached := msg
		cached.Done = nil
		m.lsp.pendingInsights[msg.View.DocumentID] = cached
	}
	finish(nil)
	if found && (msg.View.State == insight.Failed || msg.View.State == insight.Limited) {
		if m.Feedback != nil {
			m.Feedback.NotifyErrorDetail("Syntax highlighting is off for this file. Reopen the file to try again.", msg.View.Detail)
		}
	}
}
