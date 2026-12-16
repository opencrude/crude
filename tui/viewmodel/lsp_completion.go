package viewmodel

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/internal/retry"
	"crude/tui/editor"
	"crude/tui/screens/completion"
	"crude/tui/ui"
	"crude/tui/wm"
	"crude/types/insight"
)

const completionPopupID = "completion-popup"
const completionViewID = "editor-completion"

// The native List owns selection and scrolling. This state retains only the
// exact invocation and asynchronous observations; labels/cursors are not IDs.
type completionState struct {
	workspace                               shellport.Workspace
	editor                                  *editor.Editor
	source                                  insight.Source
	selection                               codeActionSelection
	focus                                   FocusTarget
	revision, generation, feature, sequence uint64
	contextGeneration                       uint64
	line, col                               int
	automatic, released                     bool
	// shown: this result set is presented (rows and/or inline text). stale:
	// typing continued; the rows remain on screen only until the next result
	// replaces them and cannot be accepted.
	shown, stale bool
	typed        string // identifier before the caret of an automatic request
	// inlineID is the row shown as inline text; inlineLiteral reports that
	// accepting it only inserts that text.
	inlineID      string
	inlineLiteral bool
	port          shellport.Completions
	ctx           context.Context
	cancel        context.CancelFunc
	deadline      time.Time
	set           *insight.LSPCompletionSet
	screen        *completion.Screen
	pending       *completionRead
	observed      map[string]bool
	requestErr    error
	requesting    bool
	busyAttempts  int
	trigger       insight.LSPCompletionContext
}

type completionRead struct {
	owner  *completionState
	itemID string
	accept bool
	cancel context.CancelFunc
	// hold queues later editor input behind an acceptance until its row read
	// returns and the inserted text commits, so keys keep their order.
	hold editor.DocumentHold
}

// stop cancels the read and releases its input hold unless the suggestion was
// applied; the document owner's receipt then settles the hold.
func (r *completionRead) stop() {
	r.cancel()
	if r.accept {
		r.owner.editor.ReleaseDocumentHold(r.hold)
	}
}

type completionRetryDueMsg struct{ owner *completionState }

type completionResultMsg struct {
	owner *completionState
	set   insight.LSPCompletionSet
	err   error
}

type completionReadMsg struct {
	read   *completionRead
	result insight.LSPCompletionInspection
	err    error
}

type completionReleasedMsg struct {
	owner *completionState
	err   error
}

func (m *App) retireCompletion(s *completionState) {
	if s == nil || s.released {
		return
	}
	s.released = true
	s.cancel()
	if s.pending != nil {
		s.pending.stop()
	}
	m.runDetachedAsyncCmd(func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return completionReleasedMsg{owner: s, err: s.port.ReleaseLSPCompletions(ctx, completionViewID, s.sequence)}
	})
}

func (m *App) closeCompletionPopup() {
	m.lsp.cancelCompletionIntent()
	s := m.lsp.completion
	m.lsp.completion = nil
	m.retireCompletion(s)
	if s != nil {
		dismissCompletionGhost(s.editor)
	}
	if m.overlayHost != nil {
		m.overlayHost.Close(ui.OverlayCompletion)
	}
}

func (m *App) requestCompletionCmd() tea.Cmd {
	if m.openSnippetChoices() {
		return nil
	}
	return m.requestCompletion(false, insight.LSPCompletionContext{})
}

func (m *App) requestCompletion(automatic bool, trigger insight.LSPCompletionContext) tea.Cmd {
	// A list kept on screen while typing stays until this request's result
	// replaces it, so the list does not blink on every key.
	old := m.lsp.completion
	ed := m.EditorState.Editor
	carry := automatic && old != nil && old.stale && old.editor == ed &&
		(old.screen == nil || m.overlayHost != nil && m.overlayHost.IsOpen(ui.OverlayCompletion))
	if !carry {
		m.closeCompletionPopup()
	}
	if !automatic {
		m.closeEditorGhost()
	}
	if ed != nil && ed.HasMultipleCarets() {
		m.closeCompletionPopup()
		if !automatic {
			m.Feedback.NotifyInfo("Press Esc to use one caret for suggestions.")
		}
		return nil
	}
	port, connected := m.ws.(shellport.Completions)
	if ed == nil || !ed.IsOpen() || !connected || m.ws.LSPMgr() == nil || automatic && !m.ws.LSPMgr().AssistanceCapabilities(ed.FilePath()).Completion {
		if !automatic {
			m.Feedback.NotifyInfo("Completions are not available for this file.")
		}
		m.closeCompletionPopup()
		return nil
	}
	enabled, feature := m.ws.LSPMgr().CompletionsState()
	source, current := ed.CurrentInsightSource()
	if !automatic && enabled && !current && source.Kind == "canonical" && source.DocumentID != "" && source.Lifetime != "" && source.WorkspaceGeneration != "" {
		trigger.Producer = m.ws.LSPMgr().FileProducer(ed.FilePath())
		m.retainCompletionIntent(ed, source, feature, trigger, "", false, true, time.Now())
		return nil
	}
	if !enabled || !current || source.Kind != "canonical" || automatic && editorRetainsCompletionKeys(ed) {
		if !automatic {
			switch {
			case !enabled:
				m.Feedback.NotifyInfo("Enable completions in Code Intelligence settings.")
			case !current:
				m.Feedback.NotifyInfo("The language server does not have the latest text. Try again.")
			default:
				m.Feedback.NotifyInfo("Open the source file to get completions.")
			}
		}
		m.closeCompletionPopup()
		return nil
	}
	if carry {
		m.lsp.completion = nil
		m.retireCompletion(old)
	}
	if state := m.lsp.signature; state != nil && !state.automatic {
		m.closeSignatureHelp()
	}
	base, generation := m.lspRequestContext()
	ctx, cancel := context.WithCancel(base)
	line, col := ed.LSPCursorPosition()
	m.lsp.completionSequence++
	s := &completionState{workspace: m.ws, editor: ed, source: source, selection: currentCodeActionSelection(ed),
		revision: ed.Revision(), generation: generation, feature: feature, sequence: m.lsp.completionSequence,
		line: line, col: col, automatic: automatic, trigger: trigger, port: port, ctx: ctx, cancel: cancel,
		deadline: time.Now().Add(10 * time.Second), observed: make(map[string]bool)}
	if m.FocusStack != nil {
		s.focus = m.FocusStack.Top()
	}
	contextOwner, contextGeneration := m.ws.LSPMgr().ContextCursor(s.source.Path)
	if contextOwner == source.WorkspaceGeneration {
		s.contextGeneration = contextGeneration
	}
	if carry {
		s.screen = old.screen
	}
	if automatic {
		s.typed = editorTypedWord(ed)
	}
	m.lsp.completion = s
	return m.startCompletionRequest(s)
}

func (m *App) startCompletionRequest(s *completionState) tea.Cmd {
	if !m.completionCurrent(s) || s.stale || s.requesting {
		return nil
	}
	if s.busyAttempts > 0 {
		owner, generation := m.ws.LSPMgr().ContextCursor(s.source.Path)
		if owner != "" && owner != s.source.WorkspaceGeneration || s.contextGeneration > 0 && generation > s.contextGeneration {
			m.closeCompletionPopup()
			return nil
		}
	}
	s.requesting = true
	s.deadline = time.Now().Add(10 * time.Second)
	return m.clientIOCommand(s.ctx, func(parent context.Context) tea.Msg {
		request, stop := context.WithTimeout(parent, 10*time.Second)
		defer stop()
		set, err := s.port.RequestLSPCompletions(request, s.source, completionViewID, s.sequence, s.line, s.col, s.trigger)
		if cancelled := request.Err(); cancelled != nil {
			set, err = insight.LSPCompletionSet{}, errors.Join(err, cancelled)
		}
		return completionResultMsg{owner: s, set: set, err: err}
	})
}

func (m *App) completionCurrent(s *completionState) bool {
	if s != nil && s.editor != nil && s.editor.HasMultipleCarets() {
		return false
	}
	if s != nil && s.stale {
		// Kept on screen only while the typing intent that will replace it lives.
		intent := m.lsp.completionIntent
		return m.lsp.completion == s && m.ws == s.workspace && intent != nil && intent.editor == s.editor &&
			m.EditorState != nil && m.EditorState.Editor == s.editor && m.focusTarget() == FocusEditor && m.focusedPopup() == nil
	}
	if s == nil || m.lsp.completion != s || s.released || s.ctx.Err() != nil || m.ws != s.workspace ||
		m.asyncIOStopped.Load() || !m.acceptsLSPDocument(s.generation, s.source.Path, s.editor, s.revision) ||
		!s.editor.MatchesInsightSource(s.source) || currentCodeActionSelection(s.editor) != s.selection ||
		m.ws.LSPMgr() == nil || s.automatic && !m.ws.LSPMgr().AssistanceCapabilities(s.source.Path).Completion ||
		m.sessionDeckCapturesInput() || m.terminals.dockFocused || m.FocusStack != nil && m.FocusStack.Top() != s.focus {
		return false
	}
	enabled, feature := m.ws.LSPMgr().CompletionsState()
	if !enabled || feature != s.feature || s.automatic && (!m.ws.LSPMgr().Settings().AutoComplete || editorRetainsCompletionKeys(s.editor)) {
		return false
	}
	line, col := s.editor.LSPCursorPosition()
	if line != s.line || col != s.col {
		return false
	}
	editorOwnsKeys := m.focusTarget() == FocusEditor && m.focusedPopup() == nil
	if !s.shown {
		return editorOwnsKeys
	}
	owner, generation := m.ws.LSPMgr().ContextCursor(s.source.Path)
	if s.set == nil || owner != s.source.WorkspaceGeneration || generation != s.set.Boundary.Context.Generation ||
		time.Now().After(s.set.ExpiresAt) {
		return false
	}
	if s.screen == nil { // inline text only
		return editorOwnsKeys
	}
	// The list is passive: the editor keeps keys and caret. A click on the
	// list may focus it instead.
	fw := m.overlayHost.Window(ui.OverlayCompletion)
	if fw == nil || !editorOwnsKeys && m.focusedPopup() != fw {
		return false
	}
	frame, ok := fw.Content.(*ui.WindowFrameWidget)
	return ok && frame.Body() == s.screen
}

func (m *App) handleCompletionResult(msg completionResultMsg) tea.Cmd {
	s := msg.owner
	if !m.completionCurrent(s) {
		return nil
	}
	wasRequesting := s.requesting
	s.requesting = false
	if msg.err != nil {
		if wasRequesting && knownLSPBusy(msg.err) {
			s.deadline = time.Time{}
			s.busyAttempts++
			delay := retry.Jitter(s.busyAttempts, 250*time.Millisecond, 5*time.Second)
			return tea.Tick(delay, func(time.Time) tea.Msg { return completionRetryDueMsg{owner: s} })
		}
		s.requestErr = msg.err
		return nil
	}
	set := msg.set
	if set.ID == "" || len(set.Digest) != 64 || set.ViewID != completionViewID || set.Sequence != s.sequence ||
		set.Line != s.line || set.Col != s.col || set.Boundary.Source != s.source || set.FeatureGeneration != s.feature {
		m.closeCompletionPopup()
		return nil
	}
	s.set = &set
	return nil
}

// Only memory clocks and mounted identities are observed on Update. Publication
// must reach the original context before even a negative answer is presented.
func (m *App) syncCompletion() tea.Cmd {
	s := m.lsp.completion
	if s == nil {
		return nil
	}
	if !m.completionCurrent(s) {
		m.closeCompletionPopup()
		return nil
	}
	if s.stale {
		// The typed edit advances the context; the old rows stay only as a
		// read-only view until the pending request replaces them.
		return nil
	}
	if !s.deadline.IsZero() && time.Now().After(s.deadline) {
		if !s.automatic {
			m.Feedback.NotifyInfo("Completions took too long. Ask again.")
		}
		m.closeCompletionPopup()
		return nil
	}
	if s.requestErr != nil {
		owner, generation := m.ws.LSPMgr().ContextCursor(s.source.Path)
		if owner != "" && owner != s.source.WorkspaceGeneration || s.contextGeneration > 0 && generation > s.contextGeneration {
			m.closeCompletionPopup()
			return nil
		}
		if owner == "" || s.contextGeneration == 0 || generation < s.contextGeneration {
			return nil
		}
		if !s.automatic {
			m.Feedback.NotifyFailure("Could not get completions", s.requestErr)
		}
		m.closeCompletionPopup()
		return nil
	}
	if s.set == nil {
		return nil
	}
	set := s.set
	owner, generation := m.ws.LSPMgr().ContextCursor(s.source.Path)
	if owner != "" && owner != s.source.WorkspaceGeneration || generation > set.Boundary.Context.Generation || time.Now().After(set.ExpiresAt) {
		m.closeCompletionPopup()
		return nil
	}
	if s.shown {
		if s.screen != nil && s.screen.SetAcceptance(m.ws.LSPMgr().Settings().CompletionAcceptance()) {
			m.markCompletionDirty(s)
		}
		return nil
	}
	if owner == "" || generation < set.Boundary.Context.Generation {
		return nil
	}
	if len(set.Entries) == 0 {
		if !s.automatic {
			switch {
			case set.Answer == insight.LSPCompletionUnsupported:
				m.Feedback.NotifyInfo("This language server does not support completion.")
			case set.UnsupportedItems > 0:
				m.Feedback.NotifyInfo("These suggestions cannot be inserted. Continue typing to narrow the list.")
			default:
				m.Feedback.NotifyInfo("No suggestions at this position.")
			}
		}
		m.closeCompletionPopup()
		return nil
	}
	// Keep exact original row IDs. Matching and ranking are only a projection
	// of this acknowledged invocation, never a rebased insertion.
	rows := rankCompletions(set.Entries, s.typed)
	entries := make([]completion.Entry, 0, len(rows))
	for _, row := range rows {
		entries = append(entries, completion.Entry{ID: row.ID, Label: row.Insertion.Label, Kind: row.Insertion.Kind, Detail: row.Documentation.Detail,
			Documentation: row.Documentation.Value, Markdown: row.Documentation.Kind == "markdown"})
	}
	if len(entries) == 0 {
		if !s.automatic {
			m.Feedback.NotifyInfo("No suggestions match the text at the cursor.")
		}
		m.closeCompletionPopup()
		return nil
	}
	// Automatic suggestions refresh as the user types, so the hint to keep
	// typing would only take a row; an explicit request still shows it.
	caption := ""
	if set.Incomplete && !s.automatic {
		caption = "Continue typing to narrow the suggestions."
	} else if set.UnsupportedItems > 0 && !s.automatic {
		caption = "Some suggestions cannot be inserted."
	}
	s.shown = true
	s.deadline = time.Time{}
	// Typing shows the obvious suggestion as faded text at the caret (Tab
	// accepts it). The list appears only when there is a choice to make.
	inline := m.offerCompletionGhost(s, rows)
	if !inline {
		dismissCompletionGhost(s.editor)
	}
	// A single literal suggestion needs no list. A snippet or import row keeps
	// its list, which accepts it through the normal path.
	if inline && s.inlineLiteral && len(entries) == 1 && !set.Incomplete {
		if s.screen != nil {
			s.screen = nil
			m.overlayHost.Close(ui.OverlayCompletion)
		}
		return nil
	}
	if s.screen != nil {
		s.screen.SetEntries(set.ID, entries)
		s.screen.SetStatus(caption)
		s.screen.SetAcceptance(m.ws.LSPMgr().Settings().CompletionAcceptance())
		m.positionCompletion()
		m.markCompletionDirty(s)
		return nil
	}
	s.screen = completion.New(m.Theme, set.ID, entries, caption)
	s.screen.SetProjectPaths(m.fileLabels().Paths)
	s.screen.SetPictures(m.images.pictures.chat)
	s.screen.SetClipboardCopy(m.clipboardCopyCommand)
	s.screen.SetAcceptance(m.ws.LSPMgr().Settings().CompletionAcceptance())
	if s.automatic {
		s.screen.ClearSelection() // nothing is chosen until the user asks
	}
	frame, fw := m.newEditorPopover(ui.OverlayCompletion, "", s.screen, s.screen.DefaultFocus(), ui.Rect{W: 1, H: 1})
	bounds, visible := m.completionBounds(s, frame)
	if !visible || bounds.H < 3 {
		m.closeCompletionPopup()
		return nil
	}
	fw.SetPosition(bounds.X, bounds.Y)
	fw.SetSize(bounds.W, bounds.H)
	screen := s.screen
	policy := ui.PopoverPolicy(true)
	policy.Passive = true // the editor keeps the caret and the keys
	m.overlayHost.Open(ui.OverlayCompletion, fw, policy, func() {
		if c := m.lsp.completion; c != nil && c.screen == screen {
			m.lsp.completion = nil
			m.retireCompletion(c)
			dismissCompletionGhost(c.editor)
		}
	})
	if s.automatic {
		return nil
	}
	return m.readCompletion(s, s.screen.SelectedID(), false)
}

func (m *App) completionBounds(s *completionState, frame *ui.WindowFrameWidget) (ui.Rect, bool) {
	size := frame.Frame().Measure(ui.LayoutContext{}, ui.Constraints{
		MaxW: min(100, max(1, m.width-4)), MaxH: max(1, m.height-4),
	})
	return m.editorHelpBounds(s.editor, size.W, size.H)
}

func (m *App) positionCompletion() {
	s := m.lsp.completion
	if s == nil || s.screen == nil || m.overlayHost == nil {
		return
	}
	fw := m.overlayHost.Window(ui.OverlayCompletion)
	if fw == nil {
		return
	}
	frame, ok := fw.Content.(*ui.WindowFrameWidget)
	if !ok {
		m.closeCompletionPopup()
		return
	}
	b, ok := m.completionBounds(s, frame)
	if !ok || b.H < 3 {
		m.closeCompletionPopup()
		return
	}
	if x, y := fw.Position(); x != b.X || y != b.Y {
		fw.SetPosition(b.X, b.Y)
	}
	if w, h := fw.Size(); w != b.W || h != b.H {
		fw.SetSize(b.W, b.H)
	}
}

func (m *App) markCompletionDirty(s *completionState) {
	if s == nil || m.lsp.completion != s {
		return
	}
	if fw := m.overlayHost.Window(ui.OverlayCompletion); fw != nil {
		if frame, ok := fw.Content.(*ui.WindowFrameWidget); ok {
			frame.Host().MarkLayout()
		}
		fw.MarkContentDirty()
		m.forceFrame()
	}
}

func (m *App) readCompletion(s *completionState, itemID string, accept bool) tea.Cmd {
	if !m.completionCurrent(s) || s.set == nil || s.screen == nil || itemID != s.screen.SelectedID() {
		return nil
	}
	if s.pending != nil {
		s.pending.stop()
		s.pending = nil
	}
	var row *insight.LSPCompletionEntry
	for i := range s.set.Entries {
		if s.set.Entries[i].ID == itemID {
			row = &s.set.Entries[i]
			break
		}
	}
	if row == nil {
		return nil
	}
	if !accept && (s.observed[itemID] || !s.set.ResolveSupported) {
		return nil
	}
	read := &completionRead{owner: s, itemID: itemID, accept: accept}
	if accept {
		hold, ok := s.editor.HoldDocumentInput()
		if !ok {
			return nil
		}
		read.hold = hold
	}
	ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
	read.cancel = cancel
	s.pending = read
	status := "Loading documentation..."
	if accept {
		status = "Inserting suggestion..."
	}
	s.screen.SetDocumentation(s.set.ID, itemID, row.Documentation.Detail, row.Documentation.Value, row.Documentation.Kind == "markdown", status)
	m.markCompletionDirty(s)
	return func() tea.Msg {
		defer cancel()
		result, err := s.port.InspectLSPCompletion(ctx, s.set.ID, s.set.Digest, itemID, !accept)
		if cancelled := ctx.Err(); cancelled != nil {
			result, err = insight.LSPCompletionInspection{}, errors.Join(err, cancelled)
		}
		return completionReadMsg{read: read, result: result, err: err}
	}
}

func (m *App) handleCompletionRead(msg completionReadMsg) bool {
	read := msg.read
	if read == nil {
		return false
	}
	defer read.stop()
	if !m.completionCurrent(read.owner) || read.owner.pending != read {
		return false
	}
	s := read.owner
	s.pending = nil
	if s.screen.SelectedID() != read.itemID || s.set == nil {
		return false
	}
	var row *insight.LSPCompletionEntry
	for i := range s.set.Entries {
		if s.set.Entries[i].ID == read.itemID {
			row = &s.set.Entries[i]
			break
		}
	}
	if row == nil {
		return false
	}
	if msg.err != nil {
		status := "Could not load documentation. Select the suggestion again to retry."
		if read.accept {
			status = "Could not insert this suggestion. Try another suggestion."
		}
		s.screen.SetDocumentation(s.set.ID, read.itemID, row.Documentation.Detail, row.Documentation.Value, row.Documentation.Kind == "markdown", status)
		m.markCompletionDirty(s)
		return false
	}
	result := msg.result
	if result.SetID != s.set.ID || result.Digest != s.set.Digest || result.ItemID != read.itemID ||
		result.WireVersion != s.set.WireVersion || result.FeatureGeneration != s.set.FeatureGeneration ||
		!reflect.DeepEqual(result.Boundary, s.set.Boundary) {
		m.closeCompletionPopup()
		return false
	}
	if read.accept {
		insertion := row.Insertion
		if result.AdditionalEdits != nil {
			insertion.AdditionalTextEdits = result.AdditionalEdits
		}
		if err := s.editor.ApplyHeldCompletion(read.hold, insertion); err != nil {
			m.Feedback.NotifyErrorDetail("Could not insert this suggestion. Try another suggestion.", err.Error())
			return false
		}
		m.adoptEditorSnippet(s.editor)
		m.closeCompletionPopup()
		m.queueSignatureHelpAfterInsertion(s.editor)
		layout := m.computeLayout()
		s.editor.RefreshCursorHover(layout.SidebarW, layout.ChatAreaTop)
		return true
	}
	s.observed[read.itemID] = true
	s.screen.SetDocumentation(s.set.ID, read.itemID, result.Documentation.Detail, result.Documentation.Value, result.Documentation.Kind == "markdown", "")
	m.markCompletionDirty(s)
	return true
}

func (m *App) handleCompletionAction(action *ui.Action) (tea.Cmd, bool) {
	switch action.ID {
	case completion.ActionSelection, completion.ActionAccept, completion.ActionClose:
	default:
		return nil, false
	}
	payload, ok := action.Payload.(completion.Action)
	s := m.lsp.completion
	if action.ID == completion.ActionClose && s != nil && s.screen != nil {
		m.closeCompletionPopup()
		return nil, true
	}
	if !ok || !m.completionCurrent(s) || s.stale || s.set == nil || s.screen == nil || payload.Invocation != s.set.ID ||
		payload.ItemID != s.screen.SelectedID() {
		return nil, true
	}
	if action.ID == completion.ActionClose {
		m.closeCompletionPopup()
		return nil, true
	}
	// A chosen row replaces the inline preview of the top row.
	dismissCompletionGhost(s.editor)
	return m.readCompletion(s, payload.ItemID, action.ID == completion.ActionAccept), true
}

// routeCompletionKey gives the passive suggestion list the few keys that
// operate it while the editor keeps focus and caret. With no chosen row, Down
// chooses the first row and Tab accepts visible inline text or the sole visible
// supported row. Other keys edit the source as usual. Up, Enter and paging act on
// the list only after the user chose a row.
func (m *App) routeCompletionKey(msg tea.KeyPressMsg) (tea.Cmd, bool) {
	if cmd, held := m.routeHeldEditorKey(msg); held {
		return cmd, true
	}
	s := m.lsp.completion
	if s == nil || m.EditorState == nil || m.EditorState.Editor != s.editor {
		return nil, false
	}
	accept := m.ws.LSPMgr().Settings().CompletionAcceptance()
	chosen := s.screen != nil && s.screen.SelectedID() != ""
	inline := s.editor.GhostOwner() == completionGhostOwner
	if inline && !chosen && !s.inlineLiteral && !s.stale && msg.Mod == 0 && msg.Code == tea.KeyTab && accept != "enter" &&
		s.screen != nil && m.completionCurrent(s) && s.screen.Select(s.inlineID) {
		// The inline text previews a snippet or import row: accept the row.
		dismissCompletionGhost(s.editor)
		return m.readCompletion(s, s.inlineID, true), true
	}
	if inline && !chosen && (msg.Mod == 0 && msg.Code == tea.KeyTab || msg.Mod == tea.ModCtrl && msg.Code == tea.KeyRight) {
		cmd := s.editor.HandleEvent(msg) // the editor inserts exactly the shown text
		_, _, remaining := s.editor.GhostText()
		if !remaining {
			m.closeCompletionPopup()
			m.queueSignatureHelpAfterInsertion(s.editor)
		}
		return cmd, true
	}
	if cmd, committed := m.commitCompletion(msg); committed {
		return cmd, true
	}
	if !s.shown || s.stale || s.screen == nil || !m.completionCurrent(s) {
		return nil, false
	}
	fw := m.overlayHost.Window(ui.OverlayCompletion)
	if fw == nil {
		return nil, false
	}
	forward := func() (tea.Cmd, bool) { return m.forwardEventToWindowContent(fw, msg), true }
	if msg.Mod == tea.ModCtrl && (msg.Code == tea.KeyPgUp || msg.Code == tea.KeyPgDown) && chosen {
		return forward()
	}
	if msg.Mod != 0 {
		return nil, false
	}
	switch msg.Code {
	case tea.KeyEsc:
		m.closeCompletionPopup()
		return nil, true
	case tea.KeyDown:
		if !chosen {
			top := s.screen.TopID()
			if top == "" || !s.screen.Select(top) {
				return nil, false
			}
			dismissCompletionGhost(s.editor)
			m.markCompletionDirty(s)
			return m.readCompletion(s, top, false), true
		}
		return forward()
	case tea.KeyUp, tea.KeyPgUp, tea.KeyPgDown, tea.KeyHome, tea.KeyEnd:
		if chosen {
			return forward()
		}
	case tea.KeyTab:
		if accept == "enter" {
			return nil, false
		}
		if !chosen {
			if sole := s.screen.SoleID(); sole != "" && s.screen.Select(sole) {
				dismissCompletionGhost(s.editor)
				m.markCompletionDirty(s)
				return m.readCompletion(s, sole, true), true
			}
		}
		if chosen {
			return forward()
		}
	case tea.KeyEnter:
		if chosen && accept != "tab" {
			return forward()
		}
	}
	return nil, false
}

// editorTypingKey edits the source text without a command chord.
func editorTypingKey(msg tea.KeyPressMsg) bool {
	return msg.Mod&(tea.ModCtrl|tea.ModAlt|tea.ModSuper) == 0 &&
		(msg.Text != "" || msg.Code == tea.KeyBackspace || msg.Code == tea.KeyDelete)
}

// routeHeldEditorKey gives a plain key to the editor while an accepted
// suggestion is not yet committed. The editor queues it behind that insertion,
// so typing continues in order and the list cannot act on it. Esc and command
// chords keep their normal meaning.
func (m *App) routeHeldEditorKey(msg tea.KeyPressMsg) (tea.Cmd, bool) {
	ed := m.EditorState.Editor
	if ed == nil || !ed.HoldsDocumentInput() || msg.Code == tea.KeyEsc || msg.Mod&^tea.ModShift != 0 {
		return nil, false
	}
	return ed.HandleEvent(msg), true
}

// commitCompletion accepts a suggestion when its commit character is typed,
// then types that character after the insertion. The row is the chosen one, or
// the sole visible supported row when Tab could accept it and the typed word is
// not itself a suggestion. Otherwise the key is ordinary typing.
func (m *App) commitCompletion(msg tea.KeyPressMsg) (tea.Cmd, bool) {
	s := m.lsp.completion
	if s == nil || !s.shown || s.stale || s.screen == nil || s.set == nil || s.pending != nil && s.pending.accept ||
		msg.Mod&^tea.ModShift != 0 || utf8.RuneCountInString(msg.Text) != 1 || !m.completionCurrent(s) {
		return nil, false
	}
	id := s.screen.SelectedID()
	if id == "" {
		if m.ws.LSPMgr().Settings().CompletionAcceptance() == "enter" || completionTypedIsSuggestion(s.set.Entries) {
			return nil, false
		}
		id = s.screen.SoleID()
	}
	i := slices.IndexFunc(s.set.Entries, func(row insight.LSPCompletionEntry) bool { return row.ID == id })
	if id == "" || i < 0 || !slices.Contains(s.set.Entries[i].CommitCharacters, msg.Text) ||
		s.screen.SelectedID() != id && !s.screen.Select(id) {
		return nil, false
	}
	dismissCompletionGhost(s.editor)
	m.markCompletionDirty(s)
	read := m.readCompletion(s, id, true)
	if read == nil {
		return nil, false
	}
	// The editor holds input for the acceptance, so the character is queued
	// behind the insertion. If the insertion fails, it is typed alone.
	return tea.Batch(read, s.editor.HandleEvent(msg)), true
}

// completionTypedIsSuggestion: the typed word is itself a complete suggestion
// (its row is hidden because accepting it changes nothing). A commit character
// then must not replace it with a different sole row.
func completionTypedIsSuggestion(rows []insight.LSPCompletionEntry) bool {
	return slices.ContainsFunc(rows, func(row insight.LSPCompletionEntry) bool {
		return row.Prefix != "" && completionInsertText(row.Insertion) == row.Prefix
	})
}

func (m *App) handleCompletionKey(fw *wm.FloatingWindow, msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if cmd, held := m.routeHeldEditorKey(msg); held {
		return m, cmd
	}
	if cmd, committed := m.commitCompletion(msg); committed {
		return m, cmd
	}
	accept := m.ws.LSPMgr().Settings().CompletionAcceptance()
	native := false
	if msg.Mod == 0 {
		switch msg.Code {
		case tea.KeyUp, tea.KeyDown, tea.KeyPgUp, tea.KeyPgDown, tea.KeyHome, tea.KeyEnd, tea.KeyEnter, tea.KeyTab, tea.KeyEsc:
			native = true
		}
		if msg.Code == tea.KeyTab && accept == "enter" || msg.Code == tea.KeyEnter && accept == "tab" {
			native = false
		}
	}
	if msg.Mod == tea.ModCtrl && (msg.Code == tea.KeyPgUp || msg.Code == tea.KeyPgDown || msg.Code == 'a') || ui.IsCopyChord(msg) {
		native = true
	}
	if native {
		return m, m.forwardEventToWindowContent(fw, msg)
	}
	m.closeCompletionPopup()
	return m.dispatchEditorKey(msg)
}
