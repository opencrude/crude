package viewmodel

import (
	"strings"

	"crude/workspace/promptrefs"

	tea "charm.land/bubbletea/v2"

	"crude/agent/sessiondb"
	"crude/tui/input"
	"crude/types/attachment"
	"crude/types/usertext"
)

// pasteFragment reproduces composer text this shell copied, with its
// attachments, at the caret of the target composer. Attachments from another
// session are copied into the target's session off Update; the same session
// reuses them. The paste keeps its place in the ordered paste queue and holds
// Send.
func (m *App) pasteFragment(target composerTarget, event input.PasteFragmentEvent) tea.Cmd {
	store := target.store()
	attachment := input.PasteAttachmentEvent{ID: event.ID, Epoch: event.Epoch}
	if target.model == nil {
		return nil
	}
	if store == nil {
		// No session owns attachments here: the text arrives as typed.
		target.model.FinishFragmentPaste(event, event.Fragment.Text, nil)
		m.composerChanged(target)
		return nil
	}
	request := pastedTextStoredMsg{target: target, store: store, generation: m.workspaces.switchGen.Load(), event: attachment, fragment: &event}
	m.composer.pastedText = append(m.composer.pastedText, request)
	source, _ := event.Fragment.Store.(promptrefs.SessionStore)
	return func() tea.Msg {
		request.text, request.spans, request.created, request.err = reproduceFragment(source, store, event.Fragment)
		request.done = true
		return request
	}
}

// reproduceFragment rebuilds fragment text with attachments owned by dst.
// Labels can differ between sessions, so each span takes its new label.
// A failure removes every copy it made and pastes nothing.
func reproduceFragment(source, dst promptrefs.SessionStore, fragment input.PromptFragment) (string, []attachment.Target, []string, error) {
	runes := []rune(fragment.Text)
	copies := make(map[string]sessiondb.Reference, len(fragment.Attachments))
	var text strings.Builder
	var spans []attachment.Target
	var created []string
	end, offset := 0, 0
	for _, span := range fragment.Attachments {
		if span.Start < end || span.End > len(runes) || span.Start >= span.End {
			continue
		}
		ref, ok := copies[span.Reference.ID]
		if !ok {
			var err error
			ref, err = reproduceReference(source, dst, span.Reference)
			if err != nil {
				for _, id := range created {
					_ = dst.DeleteReference(id)
				}
				return "", nil, nil, err
			}
			if ref.ID != span.Reference.ID {
				created = append(created, ref.ID)
			}
			copies[span.Reference.ID] = ref
		}
		text.WriteString(string(runes[end:span.Start]))
		offset += span.Start - end
		label := ref.DisplayName()
		text.WriteString(label)
		length := len([]rune(label))
		spans = append(spans, attachment.Target{Start: offset, End: offset + length, ReferenceID: ref.ID, Label: label})
		offset += length
		end = span.End
	}
	text.WriteString(string(runes[end:]))
	return text.String(), spans, created, nil
}

// reproduceReference returns dst's attachment for ref. The same session keeps
// the very same attachment; another session receives its own copy.
func reproduceReference(source, dst promptrefs.SessionStore, ref sessiondb.Reference) (sessiondb.Reference, error) {
	if source == dst {
		if current, ok := dst.Reference(ref.ID); ok && current.Active() {
			return current, nil
		}
	}
	return dst.ImportReferenceFrom(source, ref)
}

func (m *App) attachPastedFragment(msg pastedTextStoredMsg) {
	composer := msg.target.model
	if !m.composerCurrent(msg.target) {
		composer.CompletePaste(msg.event)
		m.discardFragmentCopies(msg)
		return
	}
	if msg.err != nil {
		composer.FinishFragmentPaste(*msg.fragment, "", nil)
		m.Feedback.NotifyErrorDetail(usertext.Join("Could not paste the attachments", usertext.Reason(msg.err), "Nothing was pasted. Paste again"), usertext.Detail(msg.err))
		return
	}
	if !composer.FinishFragmentPaste(*msg.fragment, msg.text, msg.spans) {
		m.discardFragmentCopies(msg)
		return
	}
	m.composerChanged(msg.target)
}

// discardFragmentCopies removes attachment copies a stale paste made.
func (m *App) discardFragmentCopies(msg pastedTextStoredMsg) {
	if msg.fragment == nil || len(msg.created) == 0 || msg.store == nil {
		return
	}
	store, created := msg.store, append([]string(nil), msg.created...)
	m.runDetachedAsyncCmd(func() tea.Msg {
		for _, id := range created {
			_ = store.DeleteReference(id)
		}
		return nil
	})
}
