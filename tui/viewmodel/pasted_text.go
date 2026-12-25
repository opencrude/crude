package viewmodel

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/workspace/promptrefs"

	"crude/agent/sessiondb"
	"crude/tui/input"
	"crude/types/attachment"
	"crude/types/usertext"
)

type pastedTextStoredMsg struct {
	target     composerTarget
	store      promptrefs.SessionStore
	generation uint64
	event      input.PasteAttachmentEvent
	ref        sessiondb.Reference
	err        error
	done       bool
	// fragment is a pasted composer fragment; text and spans reproduce it in
	// this session, and created names the attachment copies made for it.
	fragment *input.PasteFragmentEvent
	text     string
	spans    []attachment.Target
	created  []string
	// carried is the prompt of a cleared conversation that this fragment is.
	carried *carriedDraft
}

// storePastedText stores a large paste of either composer as an attachment of
// that composer's session, off Update, and inserts its chip when it is ready.
func (m *App) storePastedText(target composerTarget, event input.PasteAttachmentEvent) tea.Cmd {
	store := target.store()
	if target.model == nil || store == nil {
		if target.model != nil {
			target.model.CompletePaste(event)
		}
		m.Feedback.NotifyError("Open an agent session before attaching pasted text")
		return nil
	}
	kind, inline := sessiondb.KindPastedText, input.PastedTextInline(event.Content)
	if !inline {
		kind = sessiondb.KindPastedTextFile
	}
	result := pastedTextStoredMsg{target: target, store: store, generation: m.workspaces.switchGen.Load(), event: event}
	m.composer.pastedText = append(m.composer.pastedText, result)
	m.Feedback.NotifyInfo("Attaching pasted text…")
	return func() tea.Msg {
		result.ref, result.err = store.CreateReference(sessiondb.CreateRequest{
			Kind: kind, Title: fmt.Sprintf("Pasted text · %d lines", strings.Count(event.Content, "\n")+1),
			Mime: "text/plain; charset=utf-8", Content: event.Content, Inline: inline,
		})
		result.done = true
		return result
	}
}

func (m *App) applyPastedText(msg pastedTextStoredMsg) {
	for index, request := range m.composer.pastedText {
		if request.target.model == msg.target.model && request.target.session == msg.target.session &&
			request.event.ID == msg.event.ID && request.event.Epoch == msg.event.Epoch {
			m.composer.pastedText[index] = msg
			break
		}
	}
	// Storage can complete out of order. Keep accepted paste gestures in input
	// order while allowing typing; discard invalidated draft owners immediately.
	for len(m.composer.pastedText) > 0 {
		request := m.composer.pastedText[0]
		sameOwner := request.generation == m.workspaces.switchGen.Load() && m.composerLive(request.target) && request.store == request.target.store()
		current := sameOwner && m.composerCurrent(request.target) && request.target.model.PasteCurrent(request.event)
		if current && !request.done {
			break
		}
		m.composer.pastedText[0] = pastedTextStoredMsg{}
		m.composer.pastedText = m.composer.pastedText[1:]
		if len(m.composer.pastedText) == 0 {
			m.composer.pastedText = nil
		}
		if !current {
			// Root/child tabs may share the same draft, but another session's
			// first paste can reuse the numeric event ID/epoch. Never settle it.
			if sameOwner {
				request.target.model.CompletePaste(request.event)
			}
			m.discardFragmentCopies(request)
			continue
		}
		m.attachPastedText(request)
	}
}

func (m *App) attachPastedText(msg pastedTextStoredMsg) {
	if msg.generation != m.workspaces.switchGen.Load() || !m.composerLive(msg.target) || msg.target.store() != msg.store {
		m.discardFragmentCopies(msg)
		return
	}
	if msg.fragment != nil {
		m.attachPastedFragment(msg)
		return
	}
	if !msg.target.model.CompletePaste(msg.event) {
		return
	}
	if !m.composerCurrent(msg.target) {
		return
	}
	if msg.err != nil {
		m.Feedback.NotifyErrorDetail(usertext.Join("Could not attach the pasted text", usertext.Reason(msg.err), "Paste the text again"), usertext.Detail(msg.err))
		return
	}
	msg.target.model.InsertReference(msg.ref)
	m.composerChanged(msg.target)
	m.Feedback.NotifyInfo("Pasted text attached. Open the attachment to read it.")
}
