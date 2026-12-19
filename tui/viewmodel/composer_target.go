package viewmodel

import (
	tea "charm.land/bubbletea/v2"

	"crude/workspace/promptrefs"

	"crude/tui/input"
	"crude/tui/screens/question"
	"crude/tui/ui"
	"crude/types/recovery"
	"crude/workspace"
	"crude/workspace/agentstate"
)

// composerTarget names the draft that an attachment gesture changes: the
// session composer (prompt is nil) or one question answer. Paste, clipboard
// image, Attach files and fragment handlers take a target, so both drafts
// share one implementation. Attachments belong to the composer's own session;
// a background agent's question stores them in that agent's session.
type composerTarget struct {
	model   *input.Model
	session *workspace.Session
	prompt  *agentPromptState
	// agentID is the session composer's tab when the gesture began; root and
	// child tabs of one session share that draft.
	agentID string
}

// sessionDraft is the active session's composer as an attachment target.
func (m *App) sessionDraft() composerTarget {
	return composerTarget{model: &m.composer.input, session: m.ActiveSession, agentID: m.AgentView.ActiveID()}
}

// answerComposer is one question write-in of a retained request.
func (m *App) answerComposer(state *agentPromptState, model *input.Model) composerTarget {
	return composerTarget{model: model, session: m.ws.SessionForAgent(state.request.agentID), prompt: state}
}

func (t composerTarget) store() promptrefs.SessionStore {
	if t.session == nil {
		return nil
	}
	return t.session.RefStore
}

// focusedDraft is the draft that Attach files and the composer's chords
// target: the write-in of the question in front of the person, when a
// focused request or a focused session-deck question owns the keys, and
// otherwise the session composer.
func (m *App) focusedDraft() composerTarget {
	var state *agentPromptState
	if m.agents.prompt != nil && m.windowManager != nil {
		if fw := m.windowManager.Focused(); fw != nil && fw.ID == string(ui.OverlayAgentPrompt) {
			state = m.agents.prompt
		}
	}
	if state == nil && m.sessionDeckCapturesInput() {
		if projection := m.activeSessionDeck(); projection != nil {
			if panel := projection.deck.Active(); panel != nil {
				for _, candidate := range m.agents.prompts {
					if candidate.inline && candidate.projection == projection && candidate.panelID() == panel.ID {
						state = candidate
						break
					}
				}
			}
		}
	}
	if state != nil && state.question != nil {
		if composer := state.question.CurrentComposer(); composer != nil {
			return m.answerComposer(state, composer)
		}
	}
	return m.sessionDraft()
}

// composerLive reports whether the target still owns the draft its gesture
// began in. A switched session, a resolved or replaced question, or a
// workspace switch drops a late result.
func (m *App) composerLive(t composerTarget) bool {
	if t.model == nil || t.session == nil {
		return false
	}
	if t.prompt == nil {
		return t.model == &m.composer.input && t.session == m.ActiveSession
	}
	question := t.prompt.question
	return question != nil && m.agents.promptForScreen(question) == t.prompt && question.OwnsComposer(t.model) &&
		m.ws.SessionForAgent(t.prompt.request.agentID) == t.session
}

// composerCurrent is composerLive plus, for the session composer, the same
// agent tab: a gesture never lands in a draft the person has left.
func (m *App) composerCurrent(t composerTarget) bool {
	return m.composerLive(t) && (t.prompt != nil || t.agentID == m.AgentView.ActiveID())
}

// composerChanged publishes an edit made outside the draft's own keys: the
// session composer persists its draft; a question answer updates its answer.
func (m *App) composerChanged(t composerTarget) {
	if t.prompt == nil {
		m.persistComposerDraftIfChanged()
		return
	}
	if t.prompt.question != nil && t.prompt.question.ComposerChanged(t.model) {
		m.agentPromptChanged(t.prompt)
	}
}

// composerFlags are the thinking/blocking states a draft's Update sees. Only
// the session composer can send or steer; a write-in has no such state.
func (m *App) composerFlags(t composerTarget) (thinking, blocking bool) {
	if t.prompt != nil {
		return false, false
	}
	thinking, blocking, _ = m.composerRunMode(m.ws.AgentMgr().Node(t.agentID))
	return thinking, blocking
}

// composerRunMode is shared by the composer hint and Enter dispatch.
func (m *App) composerRunMode(node *agentstate.Node) (steering, blocking, parked bool) {
	blocking = m.OverlayState != nil && m.OverlayState.IsBlocking()
	if node == nil || node.State == nil {
		return false, blocking, false
	}
	status := node.State.RecoveryStatus()
	parked = status.State == recovery.Interrupted ||
		status.State == recovery.NeedsAttention && !m.ws.AgentTurnActive(node.ID)
	// An exclusive compaction is active work for Stop, but it has no live
	// turn inbox. Enter submits a message to the session queue, not a note.
	exclusive := agentstate.IsSessionCompactionTrigger(node.State.ActiveCompaction.Trigger)
	return !node.State.Completed && node.State.IsActive() && !exclusive && !parked && !blocking, blocking, parked
}

// handleComposerEvent completes a draft's attachment events for either
// composer: a large paste, a copied fragment, a pending paste or Attach files.
func (m *App) handleComposerEvent(target composerTarget, evt input.Event) []tea.Cmd {
	switch e := evt.(type) {
	case input.PasteAttachmentEvent:
		return []tea.Cmd{m.storePastedText(target, e)}
	case input.PasteFragmentEvent:
		return []tea.Cmd{m.pasteFragment(target, e)}
	case input.PastePendingEvent:
		m.Feedback.NotifyInfo("Wait for the pasted text to attach before you send the message.")
	case input.AttachFilesEvent:
		m.openFilePicker(target)
	}
	return nil
}

// questionComposerAction completes a question write-in's request with the
// same handlers as the session composer.
func (m *App) questionComposerAction(request question.ComposerRequest) tea.Cmd {
	state := m.agents.promptForScreen(request.Screen)
	if state == nil || request.Composer == nil || !request.Screen.OwnsComposer(request.Composer) {
		return nil
	}
	target := m.answerComposer(state, request.Composer)
	switch {
	case request.Open != "":
		if target.session != m.ActiveSession {
			m.Feedback.NotifyInfo("Select Inspect agent to open this attachment in its session")
			return nil
		}
		return m.openAttachment(request.Open, false)
	case request.Clipboard:
		operation := clipboardAsyncPasteInputImageFirst
		if request.ImageOnly {
			operation = clipboardAsyncPasteInputImage
		}
		return m.beginInputClipboardPaste(target, operation)
	case request.Event != nil:
		return tea.Batch(m.handleComposerEvent(target, request.Event)...)
	}
	return nil
}
