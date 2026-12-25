package viewmodel

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"crude/text/textencoding"
	"crude/types/setting"
	"crude/types/statuscenter"
	"crude/types/usertext"
	"crude/workspace/docsave"

	"math/rand/v2"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/tui/editor"
	"crude/tui/ui"
	"crude/workspace/document"
)

// All mutable coordinator and editor state is owned by Update. Commands capture
// immutable requests; at most one operation per document is outstanding.
type liveEditorState struct {
	busy, sync, save, closeAfter, closeView bool
	reason                                  docsave.Reason
	undo                                    *editor.DocumentUndoIntent
	due                                     time.Time
	err                                     error
	format, formatOnly                      bool
	notifyFormat                            bool
	uncertain                               *liveEditorResult
	recoverDue                              time.Time
	refs                                    *liveDocumentRefs
	owner                                   document.Owner
	done                                    chan liveEditorResult
	start                                   tea.Cmd
	topic                                   *shellport.LiveDocumentsChangedMsg
	topicReady                              bool
	pushedRevision                          uint64
	saveDirectory, saveName                 string
	saveEncoding                            textencoding.Encoding
	convertEncoding                         *textencoding.Encoding
	reload                                  bool
	// resolve, when set, makes the next reload keep or replace the text
	// instead of loading the file text. resolveRevision is the editor
	// revision it was made against; zero accepts any revision.
	resolve         *document.Resolution
	resolveRevision uint64
	firstSavePath   string
	permission      *savePermissionRetry
}

// Only the exclusive post-program flush can supply this alternative source
// observation. It is not a topic acknowledgement or persistent admission flag.
type liveEditorObservedSource struct {
	owner    document.Owner
	revision uint64
}

// Core view registration is owner/document keyed, not counted. Serialize opens
// and final releases and retain a shell-local count so stale opens cannot revoke
// a newer same-document view.
type liveDocumentRefs struct {
	mu     sync.Mutex
	owner  shellport.Workspace
	live   shellport.LiveDocuments
	counts map[string]int
}

func (r *liveDocumentRefs) open(ctx context.Context, path string, options paneFileOptions) (document.Snapshot, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var s document.Snapshot
	var err error
	if options.unsaved != nil {
		reader, ok := r.owner.(workspaceResourceReader)
		if !ok {
			return document.Snapshot{}, document.ErrOwner
		}
		s, err = reader.OpenUnsavedDocument(ctx, path)
	} else if document.IsUntitledID(path) {
		untitled, ok := r.owner.(shellport.UntitledDocuments)
		if !ok {
			return document.Snapshot{}, errors.New("unnamed documents are unavailable")
		}
		s, err = untitled.OpenUntitledDocument(ctx, path)
	} else if options.existing {
		s, err = r.live.OpenExistingDocument(ctx, path)
	} else {
		s, err = r.live.OpenDocument(ctx, path)
	}
	if err == nil {
		r.counts[s.ID]++
	}
	return s, err
}

// createUntitled creates an unnamed document; name and text are optional.
func (r *liveDocumentRefs) createUntitled(ctx context.Context, name, text string) (document.Snapshot, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	untitled, ok := r.owner.(shellport.UntitledDocuments)
	if !ok {
		return document.Snapshot{}, errors.New("unnamed documents are unavailable")
	}
	s, err := untitled.CreateUntitledDocument(ctx, name, text)
	if err == nil {
		r.counts[s.ID]++
	}
	return s, err
}

func (r *liveDocumentRefs) releaseCmd(id string) tea.Cmd {
	return func() tea.Msg {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.counts[id] > 1 {
			r.counts[id]--
			return nil
		}
		delete(r.counts, id)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = r.live.CloseDocument(ctx, id)
		return nil
	}
}

type liveEditorResult struct {
	owner         shellport.Workspace
	generation    uint64
	ed            *editor.Editor
	state         *liveEditorState
	kind          string
	receipt       document.Receipt
	sync          document.SyncResult
	snapshot      document.Snapshot
	undo          *editor.DocumentUndoIntent
	err           error
	requestID     string
	saveRevision  uint64
	localRevision uint64
	protected     bool
	reason        docsave.Reason
	// resend re-attaches this exact request by its identity. The core returns
	// the outcome it recorded, or admits the request once if it never arrived.
	// It is never sent under a new identity.
	resend func(context.Context) liveEditorResult
}

func (m *App) installLiveEditor(s document.Snapshot) error {
	key := documentEditorKey(s)
	if tab := m.EditorState.Tabs[key]; tab != nil && tab.Editor.IsOpen() {
		return nil
	}
	live := m.ws.(shellport.LiveDocuments)
	ed := editor.New(m.Theme)
	m.bindEditorClipboard(ed)
	if err := ed.InstallDocument(s); err != nil {
		return err
	}
	ed.SetPresentation(m.editor.settings)
	if err := ed.BindDocumentOwner(live.DocumentOwner()); err != nil {
		ed.Close()
		return err
	}
	if m.editor.live == nil {
		m.editor.live = make(map[*editor.Editor]*liveEditorState)
	}
	state := &liveEditorState{owner: live.DocumentOwner()}
	m.editor.live[ed] = state
	ed.SetOnDocumentUndo(func(intent editor.DocumentUndoIntent) { state.undo = &intent })
	ed.SetOnDocumentEdited(func() { m.onEditorContentChanged(ed, ed.FilePath()) })
	ed.SetOnContentChanged(func(path, text string) { m.onEditorContentChanged(ed, path) })
	ed.SetOnTyping(func(key tea.KeyPressMsg) { m.onEditorTyping(ed, key) })
	ed.SetOnGhostOutcome(func(owner string, outcome editor.GhostOutcome) { m.onSuggestionOutcome(ed, owner, outcome) })
	m.editor.buffers.InstallPrepared(ed.DocumentBuffer())
	m.EditorState.Tabs[key] = NewEditorTab(key, ed)
	if msg, ok := m.lsp.pendingInsights[s.ID]; ok {
		delete(m.lsp.pendingInsights, s.ID)
		m.applyDocumentInsight(msg)
	}
	if msg, ok := m.editor.pendingTopics[s.ID]; ok {
		delete(m.editor.pendingTopics, s.ID)
		m.applyDocumentTopic(msg)
	}
	if lsp := m.ws.LSPMgr(); lsp != nil {
		if facts, ok := lsp.FileDiagnostics(s.Path); ok {
			ed.SetDiagnosticsVisible(lsp.ShowDiagnosticsInEditor())
			ed.SetDiagnostics(facts)
		}
	}
	return nil
}

func (m *App) drainLiveEditorCommands() tea.Cmd {
	return m.captureLiveEditorCommands(nil)
}

func (m *App) captureLiveEditorCommands(observed map[*editor.Editor]liveEditorObservedSource) tea.Cmd {
	// A stale asynchronous open can close its registration before mounting.
	// Release retained initial publications when that exact token expires.
	for id, msg := range m.editor.pendingTopics {
		if msg.Owner != m.ws || msg.Valid != nil && !msg.Valid() {
			if msg.Done != nil {
				msg.Done(document.ErrOwner)
			}
			delete(m.editor.pendingTopics, id)
		}
	}
	for id, msg := range m.lsp.pendingInsights {
		if msg.Owner != m.ws || msg.Valid != nil && !msg.Valid() {
			delete(m.lsp.pendingInsights, id)
		}
	}
	commands := m.editor.commands
	m.editor.commands = nil
	live, connected := m.ws.(shellport.LiveDocuments)
	if !connected {
		return tea.Batch(commands...)
	}
	for ed, state := range m.editor.live {
		if ed.ConsumeRefusedHeldEdit() && m.Feedback != nil {
			m.Feedback.NotifyInfo("The file changed before the suggestion was inserted. Request suggestions again.")
		}
		if state.busy || !ed.IsOpen() {
			continue
		}
		if previous := state.uncertain; previous != nil {
			// A request whose outcome this shell does not know blocks later
			// edits of the document until the core answers for its identity.
			if previous.resend == nil || time.Now().Before(state.recoverDue) {
				continue
			}
			state.busy = true
			state.done = make(chan liveEditorResult, 1)
			done := state.done
			state.recoverDue = time.Now().Add(time.Second)
			resend := previous.resend
			var once sync.Once
			var outcome liveEditorResult
			state.start = func() tea.Msg {
				once.Do(func() {
					ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
					defer cancel()
					outcome = resend(ctx)
					done <- outcome
				})
				return outcome
			}
			commands = append(commands, state.start)
			continue
		}
		if state.owner != live.DocumentOwner() {
			state.sync = true
			state.err = nil
		}
		if state.sync && state.undo != nil {
			// A gesture may arrive after its preceding edit receipt but before
			// that edit's publication. It has not been submitted (busy/uncertain
			// were handled above), so return it to the ordered input queue rather
			// than letting UndoPending block the very publication it awaits.
			if err := ed.DeferDocumentUndoUntilSync(*state.undo); err != nil {
				m.liveEditorFailure(state, err)
				continue
			}
			state.undo = nil
			if pending := state.topic; pending != nil {
				state.topic = nil
				m.applyDocumentTopic(*pending)
			}
		}
		source := observed[ed]
		shutdownReady := source.revision != 0 && source.revision == ed.DocumentState().Revision && source.owner == state.owner
		if state.sync || !state.topicReady && !shutdownReady && state.undo == nil {
			continue
		}
		if state.err != nil {
			continue
		}
		if !state.sync {
			if err := ed.BindDocumentOwner(live.DocumentOwner()); err != nil {
				m.liveEditorFailure(state, err)
				continue
			}
		}
		if !state.sync {
			ed.DrainDocumentUndo()
		}
		ds := ed.DocumentState()
		if ds.Conflict != nil && !errors.Is(ds.Conflict, editor.ErrDocumentPending) {
			continue
		}
		reloadPrompt := m.editor.reload != nil && m.editor.reload.editor.Primary() == ed.Primary()
		// A file that changed on disk waits for the user's choice: autosave
		// would only fail again.
		if !reloadPrompt && !state.reload && !ed.DiskConflict() && ed.FilePath() != "" && m.editor.settings.AutoSave == setting.AutoSaveAfterDelay && !state.due.IsZero() && !time.Now().Before(state.due) && m.editor.dirtyPromptPath != ed.FilePath() {
			state.save, state.reason = true, docsave.AfterDelay
			state.due = time.Time{}
		}
		msg := liveEditorResult{owner: m.ws, generation: m.workspaces.switchGen.Load(), ed: ed, state: state}
		var operation func(context.Context)
		switch {
		case ds.PendingEdits > 0 && !ds.InFlight && !ds.UndoPending:
			id := fmt.Sprintf("edit-%x", rand.Uint64())
			msg.requestID = id
			change, err := ed.CaptureDocumentEdits(live.DocumentOwner(), id, id)
			if err != nil {
				m.liveEditorFailure(state, err)
				continue
			}
			if change.DocumentID == "" {
				continue
			}
			msg.kind = "edit"
			operation = func(ctx context.Context) { msg.receipt, msg.err = live.EditDocument(ctx, change) }
		case state.undo != nil:
			intent := *state.undo
			state.undo = nil
			msg.kind, msg.undo = "undo", &intent
			id := fmt.Sprintf("undo-%x", rand.Uint64())
			msg.requestID = id
			operation = func(ctx context.Context) {
				msg.receipt, msg.err = live.UndoDocument(ctx, ds.DocumentID, id, intent.ExpectedRevision, intent.Redo)
			}
		case state.reload && !ds.InFlight && !ds.UndoPending && !ds.HistoryQueued:
			reloader, ok := m.ws.(shellport.DocumentEncodingSaver)
			resolve, expected := state.resolve, state.resolveRevision
			state.reload, state.resolve, state.resolveRevision = false, nil, 0
			if !ok {
				m.liveEditorFailure(state, errors.New("reloading is unavailable"))
				continue
			}
			if expected != 0 && ed.Revision() != expected {
				// The resolution was chosen for older text; never replace
				// edits the user made after it.
				state.save, state.closeAfter, state.closeView = false, false, false
				m.Feedback.NotifyInfo("Your text changed after the comparison. Compare again.")
				continue
			}
			msg.kind, msg.requestID = "reload", fmt.Sprintf("reload-%x", rand.Uint64())
			operation = func(ctx context.Context) {
				msg.snapshot, msg.err = reloader.ReloadDocumentRequest(ctx, ds.DocumentID, ds.Revision, msg.requestID, resolve)
			}
		case state.formatOnly && !ds.InFlight && !ds.UndoPending && !ds.HistoryQueued:
			formatter, ok := m.ws.(shellport.LiveDocumentFormatter)
			if !ok {
				state.formatOnly, state.notifyFormat = false, false
				m.liveEditorFailure(state, errors.New("core formatter unavailable"))
				continue
			}
			state.formatOnly = false
			msg.kind = "format"
			msg.requestID = fmt.Sprintf("format-%x", rand.Uint64())
			snapshotCommands, _ := msg.owner.(shellport.LiveDocumentCommands)
			operation = func(ctx context.Context) {
				if snapshotCommands != nil {
					msg.snapshot, msg.err = snapshotCommands.FormatDocumentRequest(ctx, ds.DocumentID, ds.Revision, msg.requestID)
				} else {
					msg.snapshot, msg.err = formatter.FormatDocument(ctx, ds.DocumentID, ds.Revision)
				}
			}
		case state.save && state.format && !ds.InFlight && !ds.UndoPending && !ds.HistoryQueued:
			formatter, ok := m.ws.(shellport.LiveDocumentFormatter)
			if !ok {
				m.liveEditorFailure(state, errors.New("core formatter unavailable"))
				continue
			}
			state.format = false
			msg.kind = "format"
			msg.requestID = fmt.Sprintf("format-%x", rand.Uint64())
			snapshotCommands, _ := msg.owner.(shellport.LiveDocumentCommands)
			operation = func(ctx context.Context) {
				if snapshotCommands != nil {
					msg.snapshot, msg.err = snapshotCommands.FormatDocumentRequest(ctx, ds.DocumentID, ds.Revision, msg.requestID)
				} else {
					msg.snapshot, msg.err = formatter.FormatDocument(ctx, ds.DocumentID, ds.Revision)
				}
			}
		case state.save && !ds.InFlight && !ds.UndoPending && !ds.HistoryQueued:
			state.save = false
			msg.kind = "save"
			msg.requestID = fmt.Sprintf("save-%x", rand.Uint64())
			reason := state.reason
			msg.reason = reason
			msg.saveRevision, msg.localRevision = ds.Revision, ed.Revision()
			snapshotCommands, _ := msg.owner.(shellport.LiveDocumentCommands)
			directory, name, encoding := state.saveDirectory, state.saveName, state.saveEncoding
			state.saveDirectory, state.saveName = "", ""
			if retry := state.permission; retry != nil {
				state.permission = nil
				if !m.currentSaveRetry(retry) || reason != retry.reason {
					m.rejectStaleSave(retry)
					continue
				}
				msg.protected = true
				if directory != "" {
					msg.kind = "save-untitled"
				}
				operation = func(ctx context.Context) {
					msg.snapshot, msg.err = retry.port.SaveWithPermission(ctx, ds.DocumentID, ds.Revision, reason, directory, name, encoding, retry.refusal, msg.requestID)
				}
				break
			}
			if directory != "" {
				saver, ok := msg.owner.(shellport.UntitledDocumentSaver)
				if !ok {
					m.failUntitledSave(ed, "Cannot save in this workspace.")
					continue
				}
				msg.kind = "save-untitled"
				operation = func(ctx context.Context) {
					msg.snapshot, msg.err = saver.SaveUntitledDocument(ctx, ds.DocumentID, ds.Revision, directory, name, encoding, msg.requestID)
				}
				break
			}
			if selected := state.convertEncoding; selected != nil {
				saver, ok := msg.owner.(shellport.DocumentEncodingSaver)
				state.convertEncoding = nil
				if !ok {
					m.liveEditorFailure(state, errors.New("encoding conversion is unavailable"))
					continue
				}
				encoding := *selected
				operation = func(ctx context.Context) {
					msg.snapshot, msg.err = saver.SaveDocumentEncodingRequest(ctx, ds.DocumentID, ds.Revision, encoding, msg.requestID)
				}
				break
			}
			operation = func(ctx context.Context) {
				if snapshotCommands != nil {
					msg.snapshot, msg.err = snapshotCommands.SaveDocumentRequest(ctx, ds.DocumentID, ds.Revision, reason, msg.requestID)
				} else {
					msg.snapshot, msg.err = live.SaveDocument(ctx, ds.DocumentID, ds.Revision, reason)
				}
			}
		case state.closeView && !ds.InFlight && !ds.UndoPending && !ds.HistoryQueued:
			m.closeEditorTabForce(editorDocumentKey(ed))
			m.continuePendingTabClose()
			continue
		}
		if operation != nil {
			msg.resend = func(ctx context.Context) liveEditorResult {
				operation(ctx)
				return msg
			}
			state.busy = true
			state.done = make(chan liveEditorResult, 1)
			done := state.done
			var once sync.Once
			state.start = func() tea.Msg {
				once.Do(func() {
					limit := 30 * time.Second
					if msg.protected {
						limit = 2 * time.Minute
					}
					ctx, cancel := context.WithTimeout(context.Background(), limit)
					defer cancel()
					operation(ctx)
					done <- msg
				})
				return msg
			}
			commands = append(commands, state.start)
		}
	}
	return tea.Batch(commands...)
}

// applyDocumentTopic commits on Update and only then releases the network ACK.
// Batches arriving before their command receipts remain unacknowledged, not
// projected over an unknown in-flight edit or undo request.
func (m *App) applyDocumentTopic(msg shellport.LiveDocumentsChangedMsg) tea.Cmd {
	finish := func(err error) {
		if msg.Done != nil {
			msg.Done(err)
		}
	}
	if msg.Owner != m.ws || msg.Valid != nil && !msg.Valid() {
		finish(document.ErrOwner)
		return nil
	}
	var targets []*editor.Editor
	for ed, state := range m.editor.live {
		if !ed.IsOpen() || ed.DocumentState().DocumentID != msg.DocumentID {
			continue
		}
		targets = append(targets, ed)
		ds := ed.DocumentState()
		if ds.InFlight || ds.UndoPending {
			state.topic = &msg
			return nil
		}
	}
	if len(targets) == 0 {
		if m.editor.pendingTopics == nil {
			m.editor.pendingTopics = make(map[string]shellport.LiveDocumentsChangedMsg)
		}
		m.editor.pendingTopics[msg.DocumentID] = msg
		return nil
	}
	u := msg.Update
	owner := m.ws.(shellport.LiveDocuments).DocumentOwner()
	plans := make([]*editor.PreparedDocumentUpdate, len(targets))
	var failure error
	if u.Fault != nil {
		failure = u.Fault
	}
	if msg.Header.Seq == 0 || msg.Header.Reset != (u.Snapshot != nil) || u.State.ID != msg.DocumentID {
		failure = document.ErrRevision
	}
	// All owner/path/canonical/optimistic preconditions precede every mutation.
	for i, ed := range targets {
		if failure != nil {
			break
		}
		if failure = m.preflightLiveEditorPath(ed, u.State.Path); failure != nil {
			break
		}
		plans[i], failure = ed.PrepareDocumentUpdate(owner, u.Base, u.Changes, u.State, u.Snapshot, u.Savepoint)
	}
	if failure != nil {
		for _, ed := range targets {
			m.liveEditorFailure(m.editor.live[ed.Primary()], failure)
		}
		finish(failure)
		return nil
	}
	diskChange := slices.ContainsFunc(u.Changes, func(c document.Change) bool { return c.RequestID == document.DiskRequestID })
	for i, ed := range targets {
		state := m.editor.live[ed.Primary()]
		wasConflict := ed.DiskConflict()
		if failure = ed.CommitDocumentUpdate(plans[i]); failure != nil {
			m.liveEditorFailure(state, failure)
			finish(failure)
			return nil
		}
		state.topic = nil
		state.topicReady, state.pushedRevision = true, max(state.pushedRevision, u.State.Revision)
		state.sync = state.pushedRevision < ed.DocumentState().Revision
		state.owner = owner
		// Both operations are preflighted, and Update owns all indexes throughout.
		if failure = m.retargetLiveEditor(ed); failure != nil {
			m.liveEditorFailure(state, failure)
			finish(failure)
			return nil
		}
		if !state.sync {
			ed.CompleteDocumentHistorySync()
		}
		if state.firstSavePath != "" && ed.FilePath() == state.firstSavePath {
			m.finishUntitledSave(ed)
		}
		if !ed.IsOpen() {
			continue
		}
		if i == 0 {
			m.observeDiskState(ed, diskChange, wasConflict)
		}
		if state.closeAfter && !state.save && !ed.Modified() && !ed.DiskConflict() {
			m.overlayHost.Close(ui.OverlayDirtyClose)
			m.closeEditorTabForce(editorDocumentKey(ed))
			m.continuePendingTabClose()
		}
	}
	finish(nil)
	return nil
}

// keepUncertain retains a request whose outcome this shell does not know, such
// as a call that outlived its deadline while the link reconnected. The text
// stays in the editor and the request is re-attached by its identity on a
// later pass, without a question: only an outcome that the core itself lost
// (it stopped while it ran the request) needs the user's decision.
func (m *App) keepUncertain(state *liveEditorState, msg liveEditorResult) {
	retained := msg
	state.uncertain = &retained
	state.recoverDue = time.Now().Add(time.Second)
	var fault *coreprotocol.Fault
	if errors.As(msg.err, &fault) && fault.Code == "outcome_uncertain" {
		retained.resend = nil // only the user may resolve a core-declared unknown outcome
		m.liveEditorFailure(state, msg.err)
	}
}

func (m *App) liveEditorFailure(state *liveEditorState, err error) {
	state.err = err
	for ed, candidate := range m.editor.live {
		if candidate == state {
			if cmd := m.OpenLiveEditorConflict(ed); cmd != nil {
				m.editor.commands = append(m.editor.commands, cmd)
			}
			return
		}
	}
	title := "Could not apply the edits"
	var fault *coreprotocol.Fault
	if errors.As(err, &fault) && fault.Code == "outcome_uncertain" {
		title = "Could not confirm the edits"
	}
	m.presentOperationIssueWithEvidence(statuscenter.OperationIssue{Title: title, Summary: usertext.Reason(err)}, err.Error())
}

func (m *App) applyLiveEditorResult(msg liveEditorResult) {
	if msg.owner != m.ws || msg.generation != m.workspaces.switchGen.Load() || m.editor.live[msg.ed.Primary()] != msg.state || !msg.ed.IsOpen() {
		return
	}
	ed, state := msg.ed, msg.state
	state.busy = false
	state.done = nil
	state.start = nil
	if state.uncertain != nil && state.uncertain.requestID == msg.requestID {
		// The core answered for the retained identity.
		state.uncertain, state.err = nil, nil
	}
	if msg.err != nil {
		if msg.kind == "format" {
			// The failure is the outcome; a later save format is not this request.
			state.notifyFormat = false
		}
		// An edit/undo may have committed even though its response was lost.
		// Keep the exact outstanding projection; never replay under a fresh ID.
		// A pending or unknown core outcome is not a refusal.
		var fault *coreprotocol.Fault
		definitive := (errors.As(msg.err, &fault) && fault.Code != "outcome_uncertain" && fault.Code != "outcome_pending") || errors.Is(msg.err, document.ErrOwner) || errors.Is(msg.err, document.ErrRequest)
		if !definitive && (msg.kind == "save" || msg.kind == "save-untitled" || msg.kind == "format" || msg.kind == "reload") {
			m.keepUncertain(state, msg)
			if msg.kind == "save-untitled" {
				m.pendingUntitledSave(ed)
			}
			return
		}
		if fault != nil && fault.Code == coreprotocol.FaultSavePermission && msg.reason.Explicit() && !msg.protected && (msg.kind == "save" || msg.kind == "save-untitled") {
			m.offerSavePermission(msg, fault.Message)
			return
		}
		switch msg.kind {
		case "edit", "undo":
			if !definitive {
				m.keepUncertain(state, msg)
				return
			}
			msg.receipt = document.Receipt{DocumentID: ed.DocumentState().DocumentID, RequestID: msg.requestID, Error: msg.err.Error()}
		case "save", "reload":
			// A definitive save or reload failure leaves the document as it
			// was: tell the user and keep editing, never block the view.
			closeAfter := state.closeAfter
			state.save, state.closeAfter, state.closeView = false, false, false
			m.panes.abortTabClose()
			if msg.reason == docsave.Recreate {
				m.overlayHost.Close(ui.OverlayDirtyClose)
				if fault != nil && fault.Code == coreprotocol.FaultDocumentConflict {
					m.Feedback.NotifyInfo("The file changed. Review it before saving again.")
				} else {
					m.Feedback.NotifyFailure("Could not recreate the file", msg.err)
				}
				return
			}
			if fault != nil && fault.Code == coreprotocol.FaultDocumentConflict {
				if msg.kind == "save" && msg.reason != docsave.Manual {
					// An autosave met an outside edit: the document update
					// carries the conflict, and the disk-awareness policy
					// shows it. Nobody asked, so nothing opens.
					return
				}
				m.openDiskConflict(ed, closeAfter)
				return
			}
			reason := msg.err.Error()
			if fault != nil {
				reason = fault.Message
			}
			summary := "Could not save the file"
			if msg.kind == "reload" {
				summary = "Could not load the file"
			}
			if strings.Contains(reason, document.ErrRevision.Error()) {
				m.Feedback.NotifyError(summary + ". The text changed at the same time. Try again.")
				return
			}
			m.Feedback.NotifyErrorDetail(usertext.Failure(summary, msg.err), reason)
			return
		case "save-untitled":
			message := "Could not save. Check the folder and file name."
			if fault != nil && fault.Code == coreprotocol.FaultDiskFull {
				message = fault.UserText()
			} else if msg.protected && fault != nil {
				message = fault.Message
			}
			if fault != nil && fault.Code == "destination_exists" {
				if m.prepareUntitledOverwrite(ed, msg.saveRevision) {
					return
				}
				message = "Cannot replace this file safely. Choose a new name."
			}
			m.failUntitledSave(ed, message)
			return
		default:
			m.liveEditorFailure(state, msg.err)
			return
		}
	}
	switch msg.kind {
	case "edit":
		err := ed.AcceptDocumentReceipt(msg.receipt)
		if errors.Is(err, editor.ErrHeldEditRefused) {
			// The guarded insertion already left the view; fetch the change
			// that reached the document first.
			state.sync = state.pushedRevision < max(msg.receipt.Revision, ed.DocumentState().Revision)
		} else if err != nil {
			if !msg.receipt.Accepted && strings.Contains(msg.receipt.Error, document.ErrRevision.Error()) {
				ed.ReconcileDocumentRevision()
				state.sync = state.pushedRevision < max(msg.receipt.Revision, ed.DocumentState().Revision)
			} else {
				m.liveEditorFailure(state, err)
			}
		}
		if msg.receipt.Accepted {
			state.sync = state.pushedRevision < msg.receipt.Revision
		}
	case "undo":
		var err error
		if !msg.receipt.Accepted {
			err = errors.New(msg.receipt.Error)
		}
		if complete := ed.CompleteDocumentUndoReceipt(*msg.undo, msg.receipt, err); complete != nil {
			err = complete
		}
		if err != nil {
			action := "undo"
			if msg.undo.Redo {
				action = "redo"
			}
			m.Feedback.NotifyFailure("Could not "+action, err)
		}
		state.sync = true
		if state.pushedRevision >= msg.receipt.Revision {
			state.sync = false
			ed.CompleteDocumentHistorySync()
		}
	case "format", "reload":
		// Fetch the authoritative change group and rebase any typing that
		// arrived while formatting. A snapshot replacement would lose it.
		if state.notifyFormat {
			state.notifyFormat = false
			if m.Feedback != nil {
				m.Feedback.NotifyInfo("Formatted")
			}
		}
		state.sync = true
		if state.pushedRevision >= msg.snapshot.Revision {
			state.sync = false
		}
	case "sync":
		state.owner = m.ws.(shellport.LiveDocuments).DocumentOwner()
		if err := ed.BindDocumentOwner(state.owner); err != nil {
			m.liveEditorFailure(state, err)
			return
		}
		var err error
		if msg.sync.Reset {
			err = ed.ResetDocument(msg.sync.Snapshot)
		} else {
			for _, change := range msg.sync.Changes {
				s := ed.DocumentSnapshot()
				s.Text, _, err = document.Apply(s.Text, change.Edits)
				if err != nil {
					break
				}
				s.Revision = change.BaseRevision + 1
				err = ed.ApplyDocumentDelta(change, s)
				if err != nil {
					break
				}
			}
			if err == nil {
				err = ed.AcceptDocumentSnapshot(msg.sync.Snapshot)
			}
		}
		if err != nil {
			m.liveEditorFailure(state, err)
		} else {
			ed.CompleteDocumentHistorySync()
			if err := m.retargetLiveEditor(ed); err != nil {
				m.liveEditorFailure(state, err)
			}
		}
	case "save", "save-untitled":
		if msg.snapshot.Revision < ed.DocumentState().Revision {
			if msg.kind == "save-untitled" {
				state.firstSavePath = msg.snapshot.Path
				if ed.FilePath() == state.firstSavePath {
					m.finishUntitledSave(ed)
				}
			}
			break
		}
		if err := ed.AcceptDocumentSnapshot(msg.snapshot); err != nil {
			m.liveEditorFailure(state, err)
			return
		}
		if err := m.retargetLiveEditor(ed); err != nil {
			m.liveEditorFailure(state, err)
			return
		}
		if msg.protected {
			m.Feedback.NotifyInfo(protectedSaveNotice)
		}
		if msg.kind == "save-untitled" {
			m.finishUntitledSave(ed)
			break
		}
		if state.closeAfter && !ed.Modified() {
			m.overlayHost.Close(ui.OverlayDirtyClose)
			m.closeEditorTabForce(editorDocumentKey(ed))
			m.continuePendingTabClose()
		} else if state.closeAfter {
			// Typing after the save capture belongs to a later revision.
			state.reason = docsave.Manual
			state.save = true
		}
	}
	if pending := state.topic; pending != nil {
		state.topic = nil
		m.applyDocumentTopic(*pending)
	}
}

// FlushLiveEditors is the post-program shutdown barrier, never an Update
// callback. Call before invalidating the workspace generation or closing editor
// projections/attachment. The caller must have exclusive App ownership after
// Bubble Tea exits. Already admitted commands are observed, not replayed.
func (m *App) FlushLiveEditors() error {
	live, ok := m.ws.(shellport.LiveDocuments)
	if !ok {
		return nil
	}
	observed := make(map[*editor.Editor]liveEditorObservedSource)
	deadline := time.Now().Add(35 * time.Second)
	var execute func(tea.Cmd)
	execute = func(cmd tea.Cmd) {
		if cmd == nil {
			return
		}
		switch msg := cmd().(type) {
		case tea.BatchMsg:
			for _, child := range msg {
				execute(child)
			}
		case liveEditorResult:
			m.applyLiveEditorResult(msg)
		case paneFilesOpenedMsg:
			// An open not painted before detach has no mounted consumer.
			execute(releasePaneDocuments(msg))
		}
	}
	queued := m.editor.commands
	m.editor.commands = nil
	for _, cmd := range queued {
		execute(cmd)
	}
	for time.Now().Before(deadline) {
		pending := false
		for ed, state := range m.editor.live {
			if !ed.IsOpen() {
				continue
			}
			if state.busy && state.done != nil {
				// The runtime may have queued but not started this exact command.
				// Once admission executes it exactly once or joins its active call.
				if state.start != nil {
					execute(state.start)
				} else {
					select {
					case result := <-state.done:
						m.applyLiveEditorResult(result)
					case <-time.After(time.Until(deadline)):
						return errors.New("shared editor shutdown acknowledgement timed out; draft retained")
					}
				}
			}
			if state.uncertain != nil {
				state.recoverDue = time.Time{}
			}
			// Bubble Tea is no longer consuming topic messages. The explicit
			// shutdown barrier may read canonical history to settle already
			// accepted commands; normal Update never takes this recovery path.
			if (state.sync || !state.topicReady) && !state.busy {
				ctx, cancel := context.WithDeadline(context.Background(), deadline)
				owner := live.DocumentOwner()
				result, err := live.SyncDocument(ctx, ed.DocumentState().DocumentID, ed.DocumentState().Revision)
				cancel()
				state.sync = false
				m.applyLiveEditorResult(liveEditorResult{owner: m.ws, generation: m.workspaces.switchGen.Load(), ed: ed, state: state, kind: "sync", sync: result, err: err})
				if err == nil && state.err == nil && state.owner == owner && live.DocumentOwner() == owner &&
					ed.DocumentState().Revision == result.Snapshot.Revision {
					// Topics are fenced after program exit. The exact canonical read,
					// not an invented topic ACK, admits this revision to the same
					// command capturer. An accepted edit invalidates it immediately.
					observed[ed] = liveEditorObservedSource{owner: owner, revision: result.Snapshot.Revision}
				}
			}
			if state.err != nil && state.uncertain == nil {
				return state.err
			}
			ds := ed.DocumentState()
			if ds.Conflict != nil && !errors.Is(ds.Conflict, editor.ErrDocumentPending) {
				return ds.Conflict
			}
			pending = pending || ds.PendingEdits > 0 || ds.InFlight || ds.UndoPending || ds.HistoryQueued || state.sync || state.uncertain != nil || state.undo != nil || state.save
		}
		if !pending {
			return nil
		}
		execute(m.captureLiveEditorCommands(observed))
		for _, state := range m.editor.live {
			if state.uncertain != nil {
				return errors.New("shared document outcome remains uncertain; draft retained")
			}
		}
	}
	return errors.New("shared editor shutdown flush timed out; draft retained")
}
