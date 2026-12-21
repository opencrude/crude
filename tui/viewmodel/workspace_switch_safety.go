package viewmodel

import (
	"context"
	"errors"
	"sort"
	"sync"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/editor"
	"crude/tui/input"
	"crude/tui/ui"
	"crude/types/statuscenter"
	"crude/workspace"
)

// A switch is one shell-owned intent, not a dirty-tab close followed by a new
// navigation request. Decisions retain their exact editor lifetime and revision.
// Nothing is closed until destination preparation and all preconditions succeed.
type remoteWorkspaceSwitchIntent struct {
	owner          shellport.Workspace
	sequence       uint64
	root, resumeID string
	target         *workspaceResourceTarget
	attaching      bool
	prompt         *editor.Editor
	saving         bool
	keepShared     map[*editor.Editor]workspaceSwitchEditorSeal
	editors        map[*editor.Editor]workspaceSwitchEditorSeal
	drafts         map[string]workspaceSwitchDraftSeal
	session        *workspace.Session
	draftEpoch     uint64
	agentTabs      uint64
	paneTabs       uint64
	preparation    *remoteWorkspacePreparation
	// A backend switch supplies a different SDK attachment factory but shares
	// every editor/draft decision and preparation lease with workspace navigation.
	prepare   func(context.Context) (shellport.Workspace, error)
	backendID string
}

// A prepared attachment remains command-owned until Update explicitly claims
// it. Cancellation/timeout releases it even if the ready message is never
// delivered during shell shutdown. The callback captures no mutable App state.
type remoteWorkspacePreparation struct {
	mu        sync.Mutex
	ctx       context.Context
	owner     shellport.Workspace
	next      shellport.Workspace
	abandoned bool
	claimed   bool
	released  chan struct{}
	done      chan struct{}
	cancel    context.CancelFunc
	start     tea.Cmd
}

func (p *remoteWorkspacePreparation) publish(next shellport.Workspace) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.abandoned || p.ctx.Err() != nil {
		return false
	}
	p.next = next
	return true
}

func (p *remoteWorkspacePreparation) claim(next shellport.Workspace) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.abandoned || p.claimed || p.ctx.Err() != nil || p.next != next {
		return false
	}
	p.claimed, p.next = true, nil
	close(p.released)
	return true
}

// abandon is called only from an async command or context cancellation worker.
// It never closes an adopted/origin attachment and releases a candidate once.
func (p *remoteWorkspacePreparation) abandon() {
	p.mu.Lock()
	if p.claimed || p.abandoned {
		p.mu.Unlock()
		return
	}
	p.abandoned = true
	next := p.next
	p.next = nil
	p.mu.Unlock()
	defer close(p.released)
	if close := closePreparedWorkspace(next, p.owner, p.owner); close != nil {
		close()
	}
}

// stopRemoteWorkspaceSwitch is the exclusive post-program shutdown barrier.
// Cancellation is cheap on Update; only teardown joins prepared-owner cleanup.
func (m *App) stopRemoteWorkspaceSwitch() {
	m.cancelRemoteWorkspaceSwitch(false)
	for preparation := range m.workspaces.switchPreparations {
		preparation.cancel()
	}
	for preparation := range m.workspaces.switchPreparations {
		// Observe the original exact command even if Bubble Tea queued it but
		// never began it. Once admission joins an active call, never replays it.
		preparation.start()
		preparation.abandon()
		<-preparation.done
		<-preparation.released
		delete(m.workspaces.switchPreparations, preparation)
	}
}

func (w *workspacesFeature) pruneRemotePreparations() {
	for preparation := range w.switchPreparations {
		select {
		case <-preparation.done:
			select {
			case <-preparation.released:
				delete(w.switchPreparations, preparation)
			default:
			}
		default:
		}
	}
}

type workspaceSwitchEditorSeal struct {
	path, bufferID            string
	revision, canonical, disk uint64
	modified                  bool
}

type workspaceSwitchDraftSeal struct {
	owner           *composerDraftOwner
	revision, epoch uint64
}

func switchEditorSeal(ed *editor.Editor) workspaceSwitchEditorSeal {
	return workspaceSwitchEditorSeal{path: ed.FilePath(), bufferID: ed.BufferID(), revision: ed.Revision(), canonical: ed.DocumentState().Revision, disk: ed.DiskGeneration(), modified: ed.Modified()}
}

func (w *workspacesFeature) remoteSwitchStatus() string {
	intent := w.switchIntent
	if intent == nil {
		return ""
	}
	if intent.prompt != nil {
		return "Resolve unsaved changes to switch workspace · Esc cancels"
	}
	if intent.attaching {
		return "Opening workspace… · Esc to cancel"
	}
	return "Preparing workspace switch… · Esc to cancel"
}

func (m *App) handleWorkspaceSwitchInput(msg tea.Msg) (bool, tea.Cmd) {
	intent := m.workspaces.switchIntent
	if intent == nil {
		return false, nil
	}
	// Only the switch's own decision dialog may consume input while preparing.
	// An unrelated dirty-close dialog is never adopted or cancelled by a switch.
	if intent.prompt != nil && m.editor.dirtyPromptPath == editorDocumentKey(intent.prompt) {
		return false, nil
	}
	switch event := msg.(type) {
	case tea.KeyPressMsg:
		if event.Code == tea.KeyEsc {
			m.cancelRemoteWorkspaceSwitch(true)
		}
		return true, nil
	case tea.PasteMsg, tea.MouseClickMsg, tea.MouseMotionMsg, tea.MouseReleaseMsg, tea.MouseWheelMsg:
		return true, nil
	}
	return false, nil
}

func (m *App) cancelRemoteWorkspaceSwitch(notify bool) {
	intent := m.workspaces.switchIntent
	if m.workspaces.attachCancel != nil {
		m.workspaces.attachCancel()
	}
	// Cancellation is a monotonic boundary even if AttachWorkspace ignores ctx.
	// A late result can only release its own destination connection off Update.
	m.workspaces.attachSequence++
	m.workspaces.attachCancel, m.workspaces.attachPending = nil, false
	m.workspaces.switchIntent = nil
	if intent != nil && intent.prompt != nil && m.editor.dirtyPromptPath == editorDocumentKey(intent.prompt) {
		path := m.editor.dirtyPromptPath
		m.overlayHost.Close(ui.OverlayDirtyClose)
		m.rearmAfterDelayAutosave(path)
	}
	if notify && intent != nil && m.Feedback != nil {
		m.Feedback.NotifyInfo("Workspace switch cancelled.")
	}
}

// workspaceSwitchEditorPending deliberately checks the real coordinator, not
// just Modified: Undo may make a buffer byte-clean with unpublished work queued.
func (m *App) workspaceSwitchEditorPending(ed *editor.Editor) (bool, error) {
	if state := m.editor.saves[ed.BufferID()]; state != nil {
		if state.inFlight || state.pending {
			return true, nil
		}
		if state.err != nil {
			return false, state.err
		}
	}
	ds := ed.DocumentState()
	if ds.Conflict != nil && !errors.Is(ds.Conflict, editor.ErrDocumentPending) {
		return false, ds.Conflict
	}
	if state := m.editor.live[ed.Primary()]; state != nil {
		if state.uncertain != nil {
			return false, errors.New("a shared document outcome is uncertain; resolve it before switching")
		}
		if state.err != nil {
			return false, state.err
		}
		if save := m.editor.untitledSave; save != nil && save.workspace == m.ws &&
			save.generation == m.workspaces.switchGen.Load() && save.editor == ed.Primary() {
			// The save decision is not settled until the picker is cancelled
			// or its exact first-save result has been installed.
			return true, nil
		}
		if live, ok := m.ws.(shellport.LiveDocuments); ok && state.owner != live.DocumentOwner() {
			state.sync = true
		}
		if state.busy || state.sync || !state.topicReady || state.save || state.reload || state.undo != nil || state.closeView || state.closeAfter {
			return true, nil
		}
	} else if ed.Modified() {
		return false, errors.New("an unsaved editor is not bound to the shared document owner; save it before switching")
	}
	return ds.PendingEdits > 0 || ds.InFlight || ds.UndoPending || ds.HistoryQueued, nil
}

func (m *App) failRemoteWorkspaceSwitch(detail string) {
	m.cancelRemoteWorkspaceSwitch(false)
	m.showOperationFailure("Could not switch workspaces", detail)
}

// showWorkspaceSwitchError keeps the blocked switch and its recovery in one
// prompt. An inactive draft can fail its save too, so never copy m.Input by
// default or expose the draft text in Notices.
func (m *App) showWorkspaceSwitchError(err error) {
	var draftErr *composerDraftIOError
	if !errors.As(err, &draftErr) {
		m.showOperationError("Could not switch workspaces", err)
		return
	}
	prompt := operationIssuePrompt{Title: "Could not switch workspaces"}
	if draftErr.reading {
		prompt.Summary = "Crude could not read a saved draft."
	} else {
		prompt.Summary = "Crude could not save a draft."
		prompt.Guidance = "Keep this Crude window open."
		if m.workspaceDraftText(draftErr.record) != "" {
			prompt.Guidance = "Copy the draft before you close this Crude window."
			prompt.action = operationIssueAction{label: "Copy draft text", run: func() tea.Cmd {
				text := m.workspaceDraftText(draftErr.record)
				if text == "" {
					m.Feedback.NotifyError("That draft is no longer available to copy.")
					return nil
				}
				return m.clipboardCopyCommand(text)
			}}
		}
	}
	m.presentOperationIssuePrompt(prompt, err.Error())
}

func (m *App) workspaceDraftText(record *composerDraftRecord) string {
	if record == nil {
		return ""
	}
	id := record.key.SessionID
	owner := m.composer.draftOwners[id]
	if owner != nil && owner.record == record {
		if draft := m.draftModel(id); draft != nil {
			return draft.Value()
		}
	}
	return ""
}

// continueRemoteWorkspaceSwitch runs only on Update. Existing asynchronous
// editor commands publish local edits and settle saves/history; this method
// observes their results and never runs an I/O barrier on the UI goroutine.
func (m *App) continueRemoteWorkspaceSwitch() tea.Cmd {
	m.workspaces.pruneRemotePreparations()
	intent := m.workspaces.switchIntent
	if intent == nil || intent.attaching {
		return nil
	}
	if intent.owner != m.ws || intent.sequence != m.workspaces.attachSequence || m.asyncIOStopped.Load() {
		m.cancelRemoteWorkspaceSwitch(false)
		return nil
	}
	if name := m.largeFilePending(); name != "" {
		m.failRemoteWorkspaceSwitch("Save or close " + name + " before switching workspaces.")
		return nil
	}
	paths := make([]string, 0, len(m.EditorState.Tabs))
	for path := range m.EditorState.Tabs {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		tab := m.EditorState.Tabs[path]
		if tab == nil || tab.Editor == nil || !tab.Editor.IsOpen() {
			continue
		}
		ed := tab.Editor
		pending, err := m.workspaceSwitchEditorPending(ed)
		if err != nil {
			m.cancelRemoteWorkspaceSwitch(false)
			m.presentOperationIssueWithEvidence(statuscenter.OperationIssue{
				Title:   "Could not switch workspaces",
				Summary: "Crude could not check for unsaved changes in " + ed.BaseTitle() + ".",
			}, err.Error())
			return nil
		}
		if pending {
			return nil
		}
		if intent.prompt == ed {
			if !intent.saving {
				return nil
			}
			intent.saving = false
			if ed.Modified() {
				// A peer/new local revision was not part of that Save decision.
				return nil
			}
			m.overlayHost.Close(ui.OverlayDirtyClose)
			intent.prompt = nil
		}
		if ed.Modified() {
			if seal, approved := intent.keepShared[ed]; approved && seal == switchEditorSeal(ed) {
				continue
			}
			if m.editor.dirtyPromptPath != "" {
				return nil
			}
			intent.prompt = ed
			m.showDirtyClosePrompt(path)
			return nil
		}
	}
	if intent.prompt != nil {
		// A pending external close/retarget cannot authorize another editor.
		m.failRemoteWorkspaceSwitch("The file changed while Crude was waiting for your choice. Start the switch again.")
		return nil
	}
	if len(m.composer.admissions) == 0 && m.sessions.lifecyclePending && m.errand.ensureInFlight {
		// The automatic Errand open is background work: the switch continues
		// on the Update that applies its reply instead of failing.
		return nil
	}
	if len(m.composer.admissions) != 0 || m.sessions.lifecyclePending {
		m.failRemoteWorkspaceSwitch("Wait for the session to open or the message to send before you switch.")
		return nil
	}
	if m.ActiveSession == nil && switchComposerHasWork(m.composer.input) {
		m.failRemoteWorkspaceSwitch("This draft has no session. Open a session for it before you switch.")
		return nil
	}
	if m.composer.draftClient == nil {
		unsupported := switchComposerHasWork(m.composer.input)
		for _, owner := range m.composer.draftOwners {
			unsupported = unsupported || owner.input != nil && switchComposerHasWork(*owner.input)
		}
		if unsupported {
			m.failRemoteWorkspaceSwitch("Crude cannot save drafts in this window. Copy your unsent text before you close it.")
			return nil
		}
	}
	if m.composer.draftErr != nil {
		m.cancelRemoteWorkspaceSwitch(false)
		m.showWorkspaceSwitchError(m.composer.draftErr)
		return nil
	}
	for _, owner := range m.composer.draftOwners {
		if len(owner.inFlight) != 0 || len(owner.queued) != 0 {
			// Await the existing ordered writer before the final immutable flush;
			// an older command must never overwrite that flush after detachment.
			return nil
		}
	}
	return m.prepareRemoteWorkspaceAttachment(intent)
}

func switchComposerHasWork(model input.Model) bool {
	return model.Value() != "" || len(model.SnapshotReferenceIDs()) != 0
}

func (m *App) workspaceSwitchPrompt() (*remoteWorkspaceSwitchIntent, *editor.Editor) {
	intent := m.workspaces.switchIntent
	if intent == nil || intent.owner != m.ws || intent.sequence != m.workspaces.attachSequence || intent.prompt == nil {
		return nil, nil
	}
	if tab := m.EditorState.Tabs[m.editor.dirtyPromptPath]; tab != nil && tab.Editor == intent.prompt {
		return intent, tab.Editor
	}
	return nil, nil
}

func (m *App) remoteWorkspaceSwitchStillSafe(intent *remoteWorkspaceSwitchIntent) bool {
	if m.largeFilePending() != "" || m.settingsLeaveReason() != "" {
		return false
	}
	if m.history.operation != nil || m.history.safetyOperation != nil {
		return false
	}
	if intent == nil || m.workspaces.switchIntent != intent || intent.owner != m.ws || intent.sequence != m.workspaces.attachSequence || !m.workspaces.attachPending || m.asyncIOStopped.Load() || intent.session != m.ActiveSession || intent.draftEpoch != m.composer.draftEpoch || len(intent.drafts) != len(m.composer.draftOwners) {
		return false
	}
	// A tab can close without changing the selected session or any editor,
	// for example a background agent or a second view of a document.
	if m.savedViews.store != nil && (intent.agentTabs != m.AgentView.Revision() || intent.paneTabs != m.paneMemoryMark()) {
		return false
	}
	for session, seal := range intent.drafts {
		owner := m.composer.draftOwners[session]
		if owner != seal.owner || owner == nil {
			return false
		}
		if owner.input != nil && (seal.revision != owner.input.DraftRevision() || seal.epoch != owner.input.DraftEpoch()) {
			return false
		}
	}
	count := 0
	for _, tab := range m.EditorState.Tabs {
		if tab == nil || tab.Editor == nil || !tab.Editor.IsOpen() {
			continue
		}
		count++
		seal, ok := intent.editors[tab.Editor]
		pending, err := m.workspaceSwitchEditorPending(tab.Editor)
		if !ok || pending || err != nil || seal != switchEditorSeal(tab.Editor) {
			return false
		}
	}
	return count == len(intent.editors) && len(m.composer.admissions) == 0 && !m.sessions.lifecyclePending
}
