package viewmodel

import (
	"context"
	"slices"

	tea "charm.land/bubbletea/v2"

	"crude/agent/sessiondb"
	"crude/tui/input"
	"crude/types/usertext"
	"crude/workspace"
	"crude/workspace/promptrefs"
)

// carriedDraft is the unsent prompt of a conversation that /clear removes, on
// its way to the agent that replaces it. The composer feature holds it from the
// confirmation until the prompt is in its new composer. So a new agent that
// fails, another workspace or a closed pane only delays it: the next new agent
// of the same workspace and privacy takes it.
type carriedDraft struct {
	workspace string
	private   bool
	// source is the conversation while it is being removed. It still owns the
	// prompt, so edits go on to count (followDraft).
	source string
	// agent is the new agent. It is empty until there is one.
	agent    string
	placing  bool // the paste queue has it
	fragment input.PromptFragment
	cursor   int
	// copies has what each attachment was made from, by the ID it had. Clear
	// removes the attachments of the old session.
	copies attachmentCopies
}

type attachmentCopies map[string]sessiondb.CreateRequest

// carryDraft takes hold of the prompt in the composer of source, or returns nil
// when there is none.
func (m *App) carryDraft(source *workspace.Session) *carriedDraft {
	draft := &carriedDraft{workspace: draftWorkspaceID(m.ws), private: source.Incognito, source: source.SessionID}
	model := m.draftModel(source.SessionID)
	if model == nil || model.Value() == "" {
		return nil
	}
	draft.capture(model)
	m.composer.carried = append(m.composer.carried, draft)
	return draft
}

func (d *carriedDraft) capture(model *input.Model) {
	d.fragment = model.Fragment(0, len([]rune(model.Value())))
	d.cursor = model.CursorFlat()
}

// followDraft keeps what the person types while the conversation is removed.
func (m *App) followDraft(sessionID string) {
	for _, draft := range m.composer.carried {
		if draft.source != sessionID {
			continue
		}
		if model := m.draftModel(sessionID); model != nil && model.Value() != "" {
			draft.capture(model)
		}
	}
}

// settleDraftSource ends the claim of the old conversation. One that is still
// there keeps its prompt.
func (m *App) settleDraftSource(msg sessionClearedMsg) {
	if msg.replace == nil || msg.replace.next.draft == nil {
		return
	}
	draft := msg.replace.next.draft
	if msg.err != nil && !slices.Contains(msg.cleared, draft.source) {
		m.releaseDraft(draft)
		return
	}
	draft.source, draft.copies = "", msg.copies
}

func (m *App) releaseDraft(draft *carriedDraft) {
	m.composer.carried = slices.DeleteFunc(m.composer.carried, func(d *carriedDraft) bool { return d == draft })
}

// waitingDraft is the oldest prompt that lost its conversation and has no new
// agent, or nil.
func (m *App) waitingDraft(private bool) *carriedDraft {
	id := draftWorkspaceID(m.ws)
	for _, draft := range m.composer.carried {
		if draft.source == "" && draft.agent == "" && draft.workspace == id && draft.private == private {
			return draft
		}
	}
	return nil
}

// deliver gives the prompt to a new agent.
func (d *carriedDraft) deliver(agentID string) {
	if d != nil && d.agent == "" {
		d.agent = agentID
	}
}

// placeCarriedDraft puts the prompt that waits for the active agent into its
// composer, before anything that the person typed there meanwhile. The paste
// queue holds Send until the attachments have their copies.
func (m *App) placeCarriedDraft() tea.Cmd {
	session := m.ActiveSession
	if session == nil || m.composer.hydratedFor != session {
		return nil
	}
	index := slices.IndexFunc(m.composer.carried, func(d *carriedDraft) bool { return d.agent == session.AgentID && !d.placing })
	if index < 0 {
		return nil
	}
	target := m.sessionDraft()
	if target.model == nil || target.store() == nil {
		return nil
	}
	draft := m.composer.carried[index]
	draft.placing = true
	event := target.model.BeginFragmentPaste(draft.fragment)
	copies := draft.copies
	return m.placeFragment(target, event, draft, func(store promptrefs.SessionStore, ref sessiondb.Reference) (sessiondb.Reference, error) {
		request, ok := copies[ref.ID]
		if !ok {
			return sessiondb.Reference{}, usertext.InputError("The conversation was removed before Crude could copy an attachment.")
		}
		return store.CreateReference(request)
	})
}

// finishCarriedDraft puts the prompt at the start of the composer and the caret
// where it was. Without its attachments the words still arrive.
func (m *App) finishCarriedDraft(msg pastedTextStoredMsg) {
	composer, draft := msg.target.model, msg.carried
	text, spans, cursor := msg.text, msg.spans, len([]rune(msg.text))
	if text == draft.fragment.Text {
		cursor = draft.cursor
	}
	if msg.err != nil {
		text, spans = draft.fragment.WithoutAttachments(), nil
		cursor = len([]rune(text))
		m.Feedback.NotifyErrorDetail(usertext.Join("Crude moved your prompt but not its attachments", usertext.Reason(msg.err), "Attach the files again"), usertext.Detail(msg.err))
	}
	typed := composer.Value()
	if typed != "" && text != "" {
		text += "\n"
		cursor = len([]rune(text)) + composer.CursorFlat()
	}
	composer.SetCursorFlat(0)
	if !composer.FinishFragmentPaste(*msg.fragment, text, spans) {
		m.discardFragmentCopies(msg)
		return
	}
	composer.SetCursorFlat(cursor)
	m.releaseDraft(draft)
	m.composerChanged(msg.target)
}

// copyAttachments reads what the attachments of a prompt were made from while
// their session still has them. It runs off Update.
func copyAttachments(ctx context.Context, fragment input.PromptFragment) (attachmentCopies, error) {
	copies := make(attachmentCopies, len(fragment.Attachments))
	for _, span := range fragment.Attachments {
		ref := span.Reference
		request := sessiondb.CreateRequest{Kind: ref.Kind, Label: ref.Label, Title: ref.Title, Mime: ref.Mime, Content: ref.Content,
			SourcePath: ref.SourcePath, SourceLine: ref.SourceLine, SourceColumn: ref.SourceColumn, Inline: ref.Inline}
		if ref.FilePath != "" {
			reader, ok := fragment.Store.(interface {
				ReadReferenceMedia(context.Context, sessiondb.Reference) ([]byte, error)
			})
			if !ok {
				return nil, usertext.InputError("Crude cannot read an attachment of your prompt.")
			}
			data, err := reader.ReadReferenceMedia(ctx, ref)
			if err != nil {
				return nil, err
			}
			if ref.Kind == sessiondb.KindPastedTextFile {
				request.Content = string(data)
			} else {
				request.Data = data
			}
		}
		copies[ref.ID] = request
	}
	return copies, nil
}
