package viewmodel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"reflect"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/editor"
	"crude/tui/screens/navigation"
	"crude/tui/ui"
	"crude/tui/window"
	"crude/types/insight"
	"crude/workspace/document"
	"crude/workspace/langserver"
)

const navigationOverlay = ui.OverlayNavigation

type navigationState struct {
	workspace            shellport.Workspace
	editor               *editor.Editor
	source               insight.Source
	selection            codeActionSelection
	path, kind           string
	group                window.GroupID // the pane that asked; the target opens there
	line, col            int
	revision, generation uint64
	port                 shellport.Navigation
	screen               *navigation.Screen
	ctx                  context.Context
	cancel               context.CancelFunc
	deadline             time.Time
	result               *insight.LSPNavigation
	shown, reading       bool
	landing              bool
	// direct is a Ctrl+click navigation: no chooser opens unless the answer
	// has several places, so one destination is reached without a popup.
	direct, popup bool
	selected      int
	focus         FocusTarget
}

type navigationResultMsg struct {
	owner  *navigationState
	result insight.LSPNavigation
	err    error
}

type navigationTargetMsg struct {
	owner   *navigationState
	index   int
	landing insight.LSPNavigationLanding
	err     error
}

// paneNavigation retains the explicit invocation through the existing async
// file-open owner. A retired result cannot create a tab or move the old editor.
type paneNavigation struct {
	owner   *navigationState
	landing insight.LSPNavigationLanding
	hash    string // computed off Update from the actually opened snapshot
}

func (m *App) closeNavigation() {
	if s := m.lsp.navigation; s != nil {
		m.lsp.navigation = nil
		s.cancel()
	}
	if m.overlayHost != nil {
		m.overlayHost.Close(navigationOverlay)
	}
}

func navigationTitle(kind string) string {
	switch kind {
	case insight.LSPNavigationDefinition:
		return "Go to definition"
	case insight.LSPNavigationTypeDefinition:
		return "Go to type definition"
	case insight.LSPNavigationImplementation:
		return "Go to implementation"
	case insight.LSPNavigationReferences:
		return "Find references"
	default:
		return "Navigation"
	}
}

func (m *App) requestNavigationCmd(kind string) tea.Cmd {
	return m.startNavigation(kind, false)
}

// navigateAt runs a Ctrl+click navigation from the clicked view, whose caret
// the click placed on the symbol. The result opens in that view's pane.
func (m *App) navigateAt(msg editor.NavigateAtMsg) tea.Cmd {
	view := m.editorViewOf(msg.Editor)
	if view == nil || !msg.Editor.IsOpen() {
		return nil
	}
	if m.EditorState.ActiveTab != view.Tab {
		m.Win.SwitchTo(m.Win.IndexOf(view.Tab))
		m.handleTabSwitch()
	}
	if m.EditorState.Editor != msg.Editor {
		return nil
	}
	if msg.URL != "" {
		return m.openWebLink(msg.URL)
	}
	m.recordNavigationOrigin()
	kind := insight.LSPNavigationDefinition
	if msg.Implementation {
		kind = insight.LSPNavigationImplementation
	}
	return m.startNavigation(kind, true)
}

// navigationSyncWait is how long a navigation waits for its file to sync
// with the language server, as just after Crude opened the file, before it
// says that the file is still syncing.
const navigationSyncWait = 2 * time.Second

// navigationWaitMsg tries a navigation again once its file may have synced.
type navigationWaitMsg struct {
	sequence  uint64
	kind      string
	direct    bool
	editor    *editor.Editor
	revision  uint64
	line, col int
	until     time.Time
}

func (m *App) startNavigation(kind string, direct bool) tea.Cmd {
	m.lsp.navigationWait++
	return m.startNavigationUntil(kind, direct, m.lsp.navigationWait, time.Now().Add(navigationSyncWait))
}

// retryNavigation runs a navigation that waited for its file to sync. It
// runs only while the person is still at the same place in the same file
// and started no other navigation.
func (m *App) retryNavigation(msg navigationWaitMsg) tea.Cmd {
	ed := m.EditorState.Editor
	if msg.sequence != m.lsp.navigationWait || ed != msg.editor || ed == nil || !ed.IsOpen() || ed.Revision() != msg.revision {
		return nil
	}
	if line, col := ed.LSPCursorPosition(); line != msg.line || col != msg.col {
		return nil
	}
	return m.startNavigationUntil(msg.kind, msg.direct, msg.sequence, msg.until)
}

func (m *App) startNavigationUntil(kind string, direct bool, sequence uint64, until time.Time) tea.Cmd {
	m.closeNavigation()
	m.closeSignatureHelp()
	m.closeCodeActions()
	ed := m.EditorState.Editor
	port, ok := m.ws.(shellport.Navigation)
	if !ok || ed == nil || !ed.IsOpen() || !m.manualLSPAvailable() {
		m.Feedback.NotifyInfo("No language server runs for this file. Open Language Tools in Settings to set one up.")
		return nil
	}
	source, current := ed.CurrentInsightSource()
	if !current || source.Kind != "canonical" {
		if time.Now().Before(until) {
			line, col := ed.LSPCursorPosition()
			wait := navigationWaitMsg{sequence: sequence, kind: kind, direct: direct, editor: ed,
				revision: ed.Revision(), line: line, col: col, until: until}
			return tea.Tick(50*time.Millisecond, func(time.Time) tea.Msg { return wait })
		}
		m.Feedback.NotifyInfo("The file is still syncing. Try again in a moment.")
		return nil
	}
	base, generation := m.lspRequestContext()
	ctx, cancel := context.WithCancel(base)
	line, col := ed.LSPCursorPosition()
	s := &navigationState{
		workspace: m.ws, editor: ed, source: source, selection: currentCodeActionSelection(ed),
		path: ed.FilePath(), kind: kind, group: m.Win.ActiveGroup(), line: line, col: col, revision: ed.Revision(),
		generation: generation, port: port, screen: navigation.New(m.Theme), ctx: ctx, cancel: cancel,
		deadline: time.Now().Add(langserver.ManualRequestTimeout + 5*time.Second), selected: -1,
		direct: direct,
	}
	if m.FocusStack != nil {
		s.focus = m.FocusStack.Top()
	}
	s.screen.SetProjectPaths(m.fileLabels().Paths)
	s.screen.SetLoading(kind)
	m.lsp.navigation = s
	if !direct {
		m.openNavigationPopup(s)
	}
	return func() tea.Msg {
		request, stop := context.WithTimeout(s.ctx, langserver.ManualRequestTimeout)
		defer stop()
		result, err := port.RequestLSPNavigation(request, source, kind, line, col, kind == insight.LSPNavigationReferences)
		return navigationResultMsg{owner: s, result: result, err: err}
	}
}

// openNavigationPopup shows the chooser for s at the editor caret.
func (m *App) openNavigationPopup(s *navigationState) {
	s.popup = true
	ed := s.editor
	w, h := min(104, max(1, m.width-4)), min(28, max(1, m.height-4))
	frame, fw := m.newEditorPopover(navigationOverlay, navigationTitle(s.kind), s.screen, s.screen.DefaultFocus(), ui.Rect{W: w, H: h})
	if !m.placeEditorPicker(fw, frame, ed) {
		m.closeNavigation()
		return
	}
	m.overlayHost.Open(navigationOverlay, fw, ui.PopoverPolicy(true), func() {
		if m.lsp.navigation == s && !s.landing {
			m.lsp.navigation = nil
			s.cancel()
		}
	})
}

// failNavigation reports a problem: in the chooser when one is open, else in
// the status line, because a Ctrl+click has no popup to show it.
func (m *App) failNavigation(s *navigationState, text string) {
	s.deadline = time.Time{}
	if !s.popup {
		m.closeNavigation()
		m.Feedback.NotifyInfo(text)
		return
	}
	s.screen.SetError(text)
	m.markNavigationDirty(s)
}

func (m *App) navigationCurrent(s *navigationState) bool {
	if s == nil || m.lsp.navigation != s || m.ws != s.workspace || m.asyncIOStopped.Load() ||
		!m.acceptsLSPDocument(s.generation, s.path, s.editor, s.revision) ||
		!s.editor.MatchesInsightSource(s.source) || currentCodeActionSelection(s.editor) != s.selection ||
		m.ws.LSPMgr() == nil {
		return false
	}
	if m.terminals.dockFocused || m.sessionDeckCapturesInput() || m.FocusStack != nil && m.FocusStack.Top() != s.focus {
		return false
	}
	if !s.popup && !s.landing {
		// A Ctrl+click is current while the user stays in the clicked view.
		return m.EditorState.Editor == s.editor && m.focusTarget() == FocusEditor
	}
	if s.landing {
		// Opening a target changes the aggregate active-file status. The source
		// provider must still be the exact instance that qualified the selected
		// target, even while a different destination server starts.
		if s.result == nil || s.result.Boundary.Producer.InstanceID == "" {
			return false
		}
		owner, _ := m.ws.LSPMgr().ContextCursor(s.source.Path)
		if owner != s.source.WorkspaceGeneration {
			return false
		}
		found := false
		for _, health := range m.ws.LSPMgr().ServerHealthSnapshots() {
			if health.InstanceID == s.result.Boundary.Producer.InstanceID && health.Connected {
				found = true
				break
			}
		}
		if !found {
			return false
		}
		return m.focusTarget() == FocusEditor && !m.termDockOwnsKeys() && !m.sessionDeckCapturesInput()
	}
	if s.shown && (s.result == nil || !m.lspProducerConnected(s.result.Boundary.Producer.InstanceID)) {
		return false
	}
	if m.overlayHost == nil {
		return false
	}
	fw := m.overlayHost.Window(navigationOverlay)
	if fw == nil || m.focusedPopup() != fw {
		return false
	}
	frame, ok := fw.Content.(*ui.WindowFrameWidget)
	return ok && frame.Body() == s.screen
}

func (m *App) markNavigationDirty(s *navigationState) {
	if m.lsp.navigation != s || m.overlayHost == nil {
		return
	}
	if fw := m.overlayHost.Window(navigationOverlay); fw != nil {
		frame := fw.Content.(*ui.WindowFrameWidget)
		title := s.screen.Title()
		if title == "" {
			title = navigationTitle(s.kind)
		}
		frame.Frame().SetTitle(title)
		m.placeEditorPicker(fw, frame, s.editor)
		frame.Host().MarkLayout()
		frame.Host().Layout()
		frame.Focus(s.screen.DefaultFocus())
		fw.MarkContentDirty()
		m.forceFrame()
	}
}

func (m *App) handleNavigationResult(msg navigationResultMsg) {
	m.syncNavigation()
	s := msg.owner
	if !m.navigationCurrent(s) || s.ctx.Err() != nil {
		return
	}
	if msg.err != nil {
		m.logLSPFailure("navigation", msg.err)
		m.failNavigation(s, "Could not search. The language server returned an error. Try again.")
		return
	}
	if msg.result.Kind != s.kind || msg.result.Line != s.line || msg.result.Col != s.col ||
		msg.result.IncludeDeclaration != (s.kind == insight.LSPNavigationReferences) {
		m.failNavigation(s, "The answer does not match this search. Search again.")
		return
	}
	s.result = &msg.result
	m.syncNavigation()
}

func (m *App) syncNavigation() {
	s := m.lsp.navigation
	if s == nil {
		return
	}
	if !m.navigationCurrent(s) {
		m.closeNavigation()
		return
	}
	if !s.deadline.IsZero() && time.Now().After(s.deadline) {
		if s.landing {
			m.closeNavigation()
			m.Feedback.NotifyInfo("Opening the file took too long. Search again.")
			return
		}
		s.cancel()
		s.result = nil
		m.failNavigation(s, "The language server did not answer in time. It may still be loading the project. Try again in a moment.")
		return
	}
	if s.result == nil || s.landing {
		return
	}
	owner, generation := m.ws.LSPMgr().ContextCursor(s.source.Path)
	boundary := s.result.Boundary
	if owner == "" || owner != boundary.Source.WorkspaceGeneration ||
		generation > boundary.Context.Generation || boundary.Source != s.source {
		m.closeNavigation()
		return
	}
	if generation < boundary.Context.Generation || s.shown {
		return
	}
	// The context can be published while its replacement server is still
	// starting. Wait for that exact producer's connected publication too; do
	// not show an answer and retire it on the next Update's older readiness.
	if !m.lspProducerConnected(boundary.Producer.InstanceID) {
		return
	}
	s.shown, s.deadline = true, time.Time{}
	s.screen.SetResult(*s.result)
	targets := s.result.Targets
	single := s.kind != insight.LSPNavigationReferences && len(targets) == 1 &&
		targets[0].Path != "" && targets[0].UnavailableReason == "" && !targets[0].External
	if s.direct && !s.popup {
		switch {
		case single && s.kind == insight.LSPNavigationDefinition && targets[0].Path == s.path && navigationRangeContains(targets[0].Selection, s.line, s.col):
			// Ctrl+click on a declaration shows its uses, as established
			// editors do; going to the place already shown does nothing.
			m.runDetachedAsyncCmd(m.startNavigation(insight.LSPNavigationReferences, true))
			return
		case len(targets) == 0:
			m.closeNavigation()
			m.Feedback.NotifyInfo(navigationEmptyText(s.kind))
			return
		case !single:
			m.openNavigationPopup(s)
		}
	}
	m.markNavigationDirty(s)
	// A single in-project destination is the normal direct-jump case. Multiple
	// and external destinations always need an explicit native chooser action.
	if single {
		m.runDetachedAsyncCmd(m.openNavigationTarget(navigation.OpenMsg{Target: s.screen, Index: 0}))
	}
}

// navigationRangeContains reports whether an LSP position is inside r.
func navigationRangeContains(r insight.LSPNavigationRange, line, col int) bool {
	before := func(a, b insight.LSPNavigationPosition) bool {
		return a.Line < b.Line || a.Line == b.Line && a.Character <= b.Character
	}
	at := insight.LSPNavigationPosition{Line: line, Character: col}
	return before(r.Start, at) && before(at, r.End)
}

func navigationEmptyText(kind string) string {
	switch kind {
	case insight.LSPNavigationImplementation:
		return "No implementation found."
	case insight.LSPNavigationReferences:
		return "No references found."
	case insight.LSPNavigationTypeDefinition:
		return "No type definition found."
	default:
		return "No definition found."
	}
}

func (m *App) openNavigationTarget(msg navigation.OpenMsg) tea.Cmd {
	s := m.lsp.navigation
	if !m.navigationCurrent(s) || s.ctx.Err() != nil || !s.shown || s.result == nil || s.reading ||
		msg.Target != s.screen || msg.Index < 0 || msg.Index >= len(s.result.Targets) {
		return nil
	}
	target := s.result.Targets[msg.Index]
	if target.Path == "" || target.UnavailableReason != "" {
		return nil
	}
	s.reading, s.selected, s.deadline = true, msg.Index, time.Now().Add(10*time.Second)
	s.screen.SetBusy(true)
	m.markNavigationDirty(s)
	result := *s.result
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
		defer cancel()
		landing, err := s.port.InspectLSPNavigationTarget(ctx, result.Boundary, result.WireVersion, result.Kind, target)
		return navigationTargetMsg{owner: s, index: msg.Index, landing: landing, err: err}
	}
}

func (m *App) handleNavigationTarget(msg navigationTargetMsg) tea.Cmd {
	m.syncNavigation()
	s := msg.owner
	if !m.navigationCurrent(s) || !s.reading || s.ctx.Err() != nil || msg.index != s.selected {
		return nil
	}
	s.reading, s.deadline = false, time.Time{}
	if msg.err != nil {
		m.logLSPFailure("navigation-open", msg.err)
		m.failNavigation(s, "Could not open the file. It may have moved or changed. Search again.")
		return nil
	}
	if !reflect.DeepEqual(msg.landing.Boundary, s.result.Boundary) ||
		!reflect.DeepEqual(msg.landing.Target, s.result.Targets[msg.index]) || len(msg.landing.TextHash) != 64 {
		m.failNavigation(s, "That place changed while it was opened. Search again.")
		return nil
	}
	if !s.direct {
		m.recordNavigationOrigin()
	}
	s.landing = true
	s.deadline = time.Now().Add(10 * time.Second)
	m.overlayHost.Close(navigationOverlay) // keep the owner until async open settles
	openCtx, stop := context.WithTimeout(s.ctx, 10*time.Second)
	group := s.group
	if !m.Win.HasGroup(group) {
		group = m.Win.ActiveGroup()
	}
	cmd := m.openPaneFilesContext(openCtx, []string{msg.landing.Target.Path}, group)
	if cmd == nil {
		stop()
		m.closeNavigation()
		return nil
	}
	return func() tea.Msg {
		defer stop()
		if s.ctx.Err() != nil {
			return nil
		}
		opened := cmd().(paneFilesOpenedMsg)
		n := &paneNavigation{owner: s, landing: msg.landing}
		if len(opened.files) == 1 && opened.files[0].snapshot != nil && opened.files[0].err == nil {
			sum := sha256.Sum256(opened.files[0].snapshot.Text)
			n.hash = hex.EncodeToString(sum[:])
		}
		opened.navigation = n
		return opened
	}
}

func navigationOpenedSource(s document.Snapshot) insight.Source {
	return insight.Source{Kind: "canonical", WorkspaceGeneration: s.AnalysisGeneration,
		DocumentID: s.ID, Lifetime: s.AnalysisLifetime, Path: s.Path, Revision: s.Revision}
}

// Refuse a changed target before installing or activating any tab. The hash is
// computed in the async open command, never by exporting source on Update.
func (m *App) navigationLandingMatches(msg paneFilesOpenedMsg) bool {
	n := msg.navigation
	if len(msg.files) != 1 || msg.files[0].err != nil || msg.files[0].snapshot == nil {
		return false
	}
	snapshot := *msg.files[0].snapshot
	source := navigationOpenedSource(snapshot)
	if snapshot.Conflict || snapshot.Path != n.landing.Target.Path || n.hash != n.landing.TextHash ||
		n.landing.Source.Kind == "canonical" && source != n.landing.Source {
		return false
	}
	if tab := m.EditorState.Tabs[snapshot.Path]; tab != nil {
		if !tab.Editor.MatchesInsightSource(source) {
			return false
		}
		if state := m.editor.live[tab.Editor.Primary()]; state != nil && state.refs != nil {
			return true // An already installed, settled private view wins.
		}
	}
	// Ordinary file-open is allowed to restore a private recovery over the
	// canonical snapshot. Navigation must not install that tab before discovering
	// its observed target is no longer the actual editable source. Leave recovery
	// untouched and let the ordinary open/recovery flow resolve it explicitly.
	return msg.files[0].recoveryErr == nil && len(msg.files[0].recovery.Payload) == 0
}

func (m *App) applyNavigationLanding(msg paneFilesOpenedMsg) {
	n := msg.navigation
	defer m.closeNavigation()
	ed := m.EditorState.Editor
	if ed == nil || len(msg.files) != 1 || msg.files[0].snapshot == nil {
		return
	}
	source := navigationOpenedSource(*msg.files[0].snapshot)
	if n.hash != n.landing.TextHash || !ed.MatchesInsightSource(source) ||
		(n.landing.Source.Kind == "canonical" && !ed.MatchesInsightSource(n.landing.Source)) {
		m.Feedback.NotifyInfo("The file changed. Search again.")
		return
	}
	r := n.landing.Target.Selection
	if err := ed.SetLSPNavigationRange(r); err != nil {
		m.Feedback.NotifyFailure("Could not go to the location", err)
		return
	}
	ed.ScrollToCursor()
	m.recordNavigationLanding()
}
