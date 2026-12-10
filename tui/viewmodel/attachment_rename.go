package viewmodel

import (
	"context"
	"errors"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/tui/ui"
	"crude/workspace"
	"crude/workspace/promptrefs"
)

type attachmentRenamedMsg struct {
	session    *workspace.Session
	store      promptrefs.SessionStore
	generation uint64
	id, label  string
}

func (m *App) startAttachmentRename(id, current string) {
	session, store := m.ActiveSession, m.RefStore()
	if store == nil {
		return
	}
	generation := m.workspaces.switchGen.Load()
	prompt := ui.NewTextPromptState(ui.TextPromptRename, "Rename attachment", "Name", current)
	prompt.SubmitCommand = func(value string) (tea.Cmd, error) {
		if strings.TrimSpace(strings.Trim(strings.TrimSpace(value), "[]")) == "" {
			return nil, errors.New("enter a name")
		}
		if generation != m.workspaces.switchGen.Load() || m.ActiveSession != session || m.RefStore() != store {
			return nil, errors.New("the draft changed. Open Rename attachment again")
		}
		return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
			if ctx.Err() != nil {
				return nil
			}
			label, _ := store.RenameReference(id, value)
			return attachmentRenamedMsg{session: session, store: store, generation: generation, id: id, label: label}
		}), nil
	}
	m.mountTextPrompt(prompt)
}

func (m *App) applyAttachmentRename(msg attachmentRenamedMsg) {
	if msg.generation != m.workspaces.switchGen.Load() || msg.session.RefStore != msg.store {
		return
	}
	if current := m.composerSession(); current != nil && current.SessionID == msg.session.SessionID && current != msg.session {
		return
	}
	active := m.ActiveSession == msg.session
	if msg.label == "" {
		if active && m.Feedback != nil {
			m.Feedback.NotifyError("Could not rename the attachment. Open Rename attachment again.")
		}
		return
	}
	ref, ok := msg.store.Reference(msg.id)
	if !ok || !ref.Active() || ref.DisplayName() != msg.label {
		return
	}
	if model := m.draftModel(msg.session.SessionID); model != nil {
		model.ReplaceReferenceSpans(model.ReferenceSpans(msg.id), msg.label)
		m.persistComposerDraftFor(msg.session)
	}
}
