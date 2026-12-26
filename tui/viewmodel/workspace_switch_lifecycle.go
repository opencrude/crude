package viewmodel

import (
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"crude/tui/agentnav"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/tui/editor"
	"crude/tui/filetree"
	"crude/tui/screens/gitpanel"
	"crude/tui/screens/shellchat"
	"crude/tui/screens/termdock"
	"crude/tui/ui"
	captypes "crude/types/capability"
	"crude/types/setting"
	"crude/workspace"
)

// workspaceSwitchState retains only the old projections needed to finish a
// successful switch or restore the old file watcher after validation fails.
type workspaceSwitchState struct {
	tree             *filetree.Model
	workspaceGen     uint64
	gitGen           uint64
	editorGitGen     uint64
	launcherGen      uint64
	gitReads         int
	gitBoundary      uint64
	comparisonReflow bool
}

type workspaceTreeReadyMsg struct {
	generation uint64
	rootPath   string
	model      *filetree.Model
}

func sameWorkspaceRoot(current, candidate string) bool {
	if current == "" || candidate == "" {
		return false
	}
	currentAbs, currentErr := filepath.Abs(current)
	candidateAbs, candidateErr := filepath.Abs(candidate)
	if currentErr != nil || candidateErr != nil {
		return filepath.Clean(current) == filepath.Clean(candidate)
	}
	if runtime.GOOS == "windows" {
		return strings.EqualFold(filepath.Clean(currentAbs), filepath.Clean(candidateAbs))
	}
	return filepath.Clean(currentAbs) == filepath.Clean(candidateAbs)
}

// beginWorkspaceSwitch establishes the async generation boundary before the
// domain starts tearing down. The old tree watcher is stopped synchronously,
// while git and launcher work already in flight becomes stale immediately.
func (m *App) beginWorkspaceSwitch() workspaceSwitchState {
	m.stopVoice()
	m.cancelDesktopDrop()
	m.stopOutgoing()
	m.viewer.handoff, m.viewer.ready = nil, nil
	m.resetHeaderUsage()
	m.closeProjectTools()
	m.closeEditorGhost()
	m.clearConnectionHover()
	m.cancelRemoteSettings()
	m.cancelRemoteFlows()
	m.fenceLiveDocumentTopics()
	m.setWheelHost(nil)
	comparisonReflow := m.comparison.reflow || m.comparison.reflowCancel != nil
	m.comparison.cancelLocalDiffs()
	m.git.cancelPreparation()
	m.git.cancelExplorerReview()
	m.git.lineHistory.cancelRead()
	m.git.resetRepositoryCatalog()
	m.git.cancelLog()
	m.comparison.cancelGeometry()
	m.cancelComparisonSearch()
	m.overlayHost.Close(ui.OverlayCapabilityPicker)
	m.overlayHost.Close(ui.OverlayWorkspaceDelete)
	m.cancelCapabilityOperations()
	m.closeMemoryBrowser()
	m.cancelTreeReveal()
	m.invalidateTreePathSearch()
	state := workspaceSwitchState{
		workspaceGen:     m.workspaces.switchGen.Load(),
		gitGen:           m.git.refreshGen.Load(),
		editorGitGen:     m.editor.gitGen.Load(),
		launcherGen:      m.launcher.loadGen.Load(),
		gitReads:         m.git.readsInFlight,
		gitBoundary:      m.git.readsBoundary,
		comparisonReflow: comparisonReflow,
	}
	if m.Tree != nil {
		state.tree = m.Tree.Model
	}
	m.workspaces.switchGen.Add(1)
	m.supersedeSSHPaste()
	m.workspaces.cancelActivity()
	m.composer.cancelAttachmentOpen()
	m.images.cancelLoad()
	if m.subPaneProjections != nil {
		for _, p := range m.subPaneProjections.projections {
			if p.review != nil && p.review.cancel != nil {
				p.clearTurnReview()
			}
		}
	}
	m.cancelClientIOOperations()
	m.resetLSPRequestContext()
	m.git.refreshGen.Add(1)
	// Reads started for the old project are abandoned by that generation bump:
	// their results settle without occupying a slot for the new project.
	m.git.readsInFlight = 0
	m.git.readsBoundary = m.git.refreshGen.Load()
	m.git.cancelRemote()
	m.editor.gitGen.Add(1)
	if m.editor.gitCancel != nil {
		m.editor.gitCancel()
		m.editor.gitCancel = nil
	}
	m.launcher.loadGen.Add(1)
	if m.rootHost != nil {
		m.rootHost.CancelPointerCapture()
	}
	if state.tree != nil {
		state.tree.SetOnFileChanged(nil)
		state.tree.SetOnGitChanged(nil)
		state.tree.StopWatcher()
	}
	return state
}

func (state workspaceSwitchState) restore(m *App) {
	if m == nil {
		return
	}
	m.resumeLiveDocumentTopics()
	// Bubble Tea cannot apply background completions while SwitchProject is
	// running synchronously. Restoring these generations lets old-workspace
	// Git/launcher work that was already queued remain valid after validation
	// rejects the candidate project.
	m.workspaces.switchGen.Store(state.workspaceGen)
	m.resetLSPRequestContext()
	m.git.refreshGen.Store(state.gitGen)
	m.editor.gitGen.Store(state.editorGitGen)
	m.launcher.loadGen.Store(state.launcherGen)
	// The rewound Git generation makes the old project's in-flight reads valid
	// again, so their slots come back with it.
	m.git.readsInFlight = state.gitReads
	m.git.readsBoundary = state.gitBoundary
	// The abandoned comparison pass was cancelled, not paused. The retained
	// readers may still have pending calibration geometry, so restart only that
	// derivation when a failed switch restores the same workspace.
	m.comparison.reflow = state.comparisonReflow
	m.wireLSPDiagnostics()
	if state.tree != nil {
		m.wireAndStartWorkspaceTreeWatcher(state.tree)
	}
}

// finishWorkspaceSwitch releases every project-owned TUI projection before
// constructing replacements. Theme, compositor, root Host, action registry,
// history, and application-global overlays stay alive.
func (m *App) finishWorkspaceSwitch() {
	m.settings.window = settingsWindow{}
	m.settings.pages, m.settings.tabs, m.settings.last, m.settings.saves = nil, nil, nil, nil
	m.settings.surfaceCommands, m.settings.nav, m.settings.recipients = nil, nil, nil
	m.settings.scope, m.settings.scopeAfterWrite = setting.ScopeApplication, ""
	m.clearFramePreview()
	m.settings.lspHealth = nil
	m.FocusStack = NewFocusStack()
	m.ActiveSession = nil
	m.agents.stopping = nil
	m.agents.closing = nil
	m.agents.privacyPending = ""
	for len(m.agents.prompts) > 0 {
		m.removeAgentPrompt(m.agents.prompts[0])
	}
	m.resetMemoryBrowser()
	m.discardTerminalUI()
	m.closeWorkspaceBoundOverlays()
	m.closeWorkspaceEditors()

	if m.Win != nil {
		m.Win.CloseAll()
	}
	m.AgentView = agentnav.New(m.ws.AgentMgr())
	m.thinking.presentations = nil
	m.resetImageResidency()
	m.panes.closeRenderingViews()
	m.panes.layout = nil
	m.panes.closedFiles = nil
	m.panes.filePicker = nil
	if m.sessions.projections != nil {
		m.sessions.projections.items = nil
	}
	if m.subPaneProjections != nil {
		m.subPaneProjections.projections = nil
	}
	m.sessions.projections = newSessionProjectionRegistry(m.Theme, m.clipboardCopyCommand)
	m.subPaneProjections = newSubPaneProjectionRegistry(m.Theme)
	m.subPaneProjections.SetProjectRoot(m.ws.RootPath())
	// Pictures read the new workspace's files; the old work stops.
	m.resetPictures()

	if m.chat.screen != nil {
		m.chat.screen.CancelPointerCapture()
		m.chat.screen.SetMessages(nil, shellchat.PaintParams{})
		scroll := m.chat.screen.ScrollModel()
		scroll.SetAutoScroll(true)
		scroll.ScrollTo(0)
	}
	m.composer.input.SetReferenceStore(nil)
	m.composer.input.ClearInput()
	m.composer.hydratedFor = nil
	m.composer.draftOwners = nil
	m.workspaces.resumeID = ""
	m.composer.draftEpoch++

	m.editor.buffers = editor.NewBufferManager()
	m.EditorState = NewEditorState()
	m.EditorState.Editor = editor.New(m.Theme)
	m.bindEditorClipboard(m.EditorState.Editor)
	m.composer.input.PromptClipboard().Clear()
	if m.editor.screen != nil {
		m.editor.screen.Bind(m.EditorState.Editor)
	}

	// A real tree constructs its Git resolver and reads the root directory.
	// Build it off the Bubble Tea goroutine; the placeholder keeps every
	// projection non-nil while that project-bound I/O is pending.
	m.tree.hiddenSetting = m.ws.LoadAppSettings().UI.ShowHiddenFilesOrDefault()
	treeModel := newClientFileTree(m)
	m.Tree = NewTreeState(treeModel, m.Theme.Tree.Config.DefaultWidth)
	if m.tree.screen != nil {
		m.tree.screen.SetModel(treeModel)
	}
	m.beginWorkspaceTreeLoad(m.ws.RootPath())

	m.wireLSPDiagnostics()
	m.syncFileTreeDiagnosticsFromLSP()

	if m.git.panel != nil {
		m.git.panel.SetSnapshot(gitrepo.Snapshot{})
		m.git.panel.SetPrepared(nil)
		m.git.panel.SetMessage("")
		m.git.panel.SetRemoteBusy("")
		m.git.panel.SetRemoteError("")
	}
	m.git.changes.reset("")
	m.git.syntaxBusy = false
	m.git.stopCommitMessageWriter()
	m.git.commitWriteSequence++
	m.git.evidenceSequence++
	m.git.reviews = nil
	m.comparison.localDiffs = nil
	m.boardBrowser = nil
	m.hub = hubFeature{}
	m.hub.screen = m.newWorkspaceHub()
	m.terminals.dock.SetPanel(termdock.PanelWorkspace, m.hub.screen)
	m.issues.pending = nil
	m.capabilities.snapshot = captypes.Snapshot{}
	m.capabilities.activity = toolActivity{}
	m.resetWorkspaceNavigation()
	// This client's own choices for the destination; a switch without a
	// prepared arrival (a local project switch) starts from the default view.
	arrival := m.savedViews.incoming
	m.savedViews.incoming = nil
	if arrival == nil {
		arrival = &viewMemoryArrival{}
	}
	m.savedViews.store, m.savedViews.loadErr = arrival.store, arrival.err
	m.workspaces.openingEntry = nil
	m.SetLaunchFile("", false)
	m.installViewMemory(arrival.memory)
	m.showEntryFolderNotice()
	// Surfaces moved out of the dock belong to the old project's layout.
	for id := range m.panes.placements {
		m.releasePlacement(id)
	}
	if m.activity.bar != nil {
		m.activity.bar.SetBadge(activityAgents, 0)
	}
	m.refreshActivityList()

	// A session may have unmounted home. A new tabless workspace must recreate
	// the launcher, not accidentally fall through to a split-pane empty state.
	m.openLauncher()
	m.launcher.screen.SyncFocus()
	m.framePresented = false
	m.tree.gitRefreshAt = time.Time{}
	// The header identity belongs to the new project: drop the old pacing and
	// reconcile the replacement repository as soon as the switch settles
	// instead of waiting for the user to open the Git panel.
	m.git.snapshotEventAt = time.Time{}
	m.git.snapshotBurstAt = time.Time{}
	m.git.snapshotAt = time.Time{}
	m.git.readsInFlight = 0
	m.git.repository, m.git.repositoryService = "", nil
	m.git.repositoryGen++
	if m.git.panel != nil {
		m.git.panel.SetLog(nil, gitpanel.HistoryGraph{}, "", false)
		m.git.panel.SetLogStatus(false, false, nil)
	}
	m.git.readsBoundary = m.git.refreshGen.Load()
	m.requestGitSnapshot(time.Now())
	m.runDetachedAsyncCmd(m.capabilitySnapshotCmd())
}

func (m *App) beginWorkspaceTreeLoad(rootPath string) {
	if m == nil || rootPath == "" {
		return
	}
	if cmd := m.beginClientFileTreeLoad(); cmd != nil {
		m.runDetachedAsyncCmd(cmd)
		return
	}
	generation := m.workspaces.switchGen.Load()
	m.runDetachedAsyncCmd(func() tea.Msg {
		return workspaceTreeReadyMsg{
			generation: generation,
			rootPath:   rootPath,
			model:      filetree.NewFileTreeModel(rootPath),
		}
	})
}

func (m *App) applyWorkspaceTreeReady(msg workspaceTreeReadyMsg) {
	if m == nil || msg.model == nil ||
		m.asyncIOStopped.Load() ||
		msg.generation != m.workspaces.switchGen.Load() ||
		!sameWorkspaceRoot(m.ws.RootPath(), msg.rootPath) {
		if msg.model != nil {
			msg.model.StopWatcher()
		}
		return
	}
	if m.Tree != nil && m.Tree.Model != nil && m.Tree.Model != msg.model {
		msg.model.SetShowHidden(m.Tree.Model.ShowHidden())
		m.Tree.Model.SetOnFileChanged(nil)
		m.Tree.Model.SetOnGitChanged(nil)
		m.Tree.Model.StopWatcher()
	}
	m.Tree = NewTreeState(msg.model, m.Theme.Tree.Config.DefaultWidth)
	if m.tree.screen != nil {
		m.tree.screen.SetModel(msg.model)
	}
	m.wireAndStartWorkspaceTreeWatcherAsync(msg.model, msg.generation)
	m.syncFileTreeDiagnosticsFromLSP()
}

// wireAndStartWorkspaceTreeWatcherAsync keeps the recursive watcher walk off
// the update goroutine. A generation change during startup stops the newly
// created watcher before it can outlive its project.
func (m *App) wireAndStartWorkspaceTreeWatcherAsync(model *filetree.Model, generation uint64) {
	if m == nil || model == nil {
		return
	}
	m.tree.watcherLifeMu.Lock()
	if m.asyncIOStopped.Load() {
		m.tree.watcherLifeMu.Unlock()
		return
	}
	m.tree.watcherStarts.Add(1)
	m.tree.watcherLifeMu.Unlock()
	bus := m.eventBus
	model.SetOnFileChanged(func(filePath string, changeType int) {
		if m.workspaces.switchGen.Load() != generation || bus == nil {
			return
		}
		bus.Send(workspace.FileWatcherMsg{FilePath: filePath, ChangeType: changeType})
	})
	model.SetOnGitChanged(func() {
		if m.workspaces.switchGen.Load() != generation || bus == nil {
			return
		}
		bus.Send(filetree.TreeGitChangedMsg{Model: model})
	})
	go func() {
		defer m.tree.watcherStarts.Done()
		err := model.StartWatcher()
		if m.asyncIOStopped.Load() || m.workspaces.switchGen.Load() != generation {
			model.SetOnFileChanged(nil)
			model.SetOnGitChanged(nil)
			model.StopWatcher()
			return
		}
		if err != nil && m.ws.Logger() != nil {
			m.ws.Logger().Warn("FILETREE", "watcher_start_failed", "error", err.Error())
		}
	}()
}

// wireAndStartWorkspaceTreeWatcher is the single startup path used by Init and
// project switching. The captured generation prevents a stopped old model from
// publishing a late callback into the new workspace.
func (m *App) wireAndStartWorkspaceTreeWatcher(model *filetree.Model) {
	if m == nil || model == nil {
		return
	}
	m.tree.watcherLifeMu.Lock()
	defer m.tree.watcherLifeMu.Unlock()
	if m.asyncIOStopped.Load() {
		return
	}
	generation := m.workspaces.switchGen.Load()
	bus := m.eventBus
	model.SetOnFileChanged(func(filePath string, changeType int) {
		if m.workspaces.switchGen.Load() != generation || bus == nil {
			return
		}
		bus.Send(workspace.FileWatcherMsg{FilePath: filePath, ChangeType: changeType})
	})
	model.SetOnGitChanged(func() {
		if m.workspaces.switchGen.Load() != generation || bus == nil {
			return
		}
		bus.Send(filetree.TreeGitChangedMsg{Model: model})
	})
	if err := model.StartWatcher(); err != nil && m.ws.Logger() != nil {
		m.ws.Logger().Warn("FILETREE", "watcher_start_failed", "error", err.Error())
	}
}

// closeWorkspaceEditors closes each editor projection exactly once. The active
// editor is normally also present in Tabs, but tests and transitional states
// may leave a distinct active projection outside the map.
func (m *App) closeWorkspaceEditors() {
	if m == nil || m.EditorState == nil {
		return
	}
	if m.overlayHost != nil {
		m.overlayHost.Close(editorChangesOverlay)
	}
	seen := make(map[*editor.Editor]struct{}, len(m.EditorState.Tabs)+1)
	closeEditor := func(ed *editor.Editor) {
		if ed == nil {
			return
		}
		if _, ok := seen[ed]; ok {
			return
		}
		seen[ed] = struct{}{}
		ed.SetOnContentChanged(nil)
		ed.SetOnTyping(nil)
		ed.SetOnGhostOutcome(nil)
		ed.Close()
	}
	for _, view := range m.EditorState.Views {
		closeEditor(view.Editor)
	}
	for _, tab := range m.EditorState.Tabs {
		if tab != nil {
			closeEditor(tab.Editor)
		}
	}
	closeEditor(m.EditorState.Editor)
}

// closeWorkspaceBoundOverlays closes project/session/editor surfaces while
// preserving the application-global Command Palette.
func (m *App) closeWorkspaceBoundOverlays() {
	m.closeCompletionPopup()
	search := m.find.inFiles
	if m.overlayHost != nil {
		for _, entry := range m.overlayHost.All() {
			if entry == nil {
				continue
			}
			if entry.ID == ui.OverlayCommandPalette {
				continue
			}
			m.stopReveal(string(entry.ID))
			m.overlayHost.Close(entry.ID)
		}
	}
	m.ws.CancelProjectSearch()
	if search != nil && m.find.inFiles == search {
		search.Close()
	}
	m.find.inFiles = nil
	m.find.inFilesRequest = 0
	m.find.inFilesGen = 0
	m.find.searchDraft = projectSearchDraft{}

	m.find.replace, m.find.target = nil, nil
	m.LastContextMenu = nil
	m.ContextMenuOpenedAt = time.Time{}
	m.TextPrompt = nil
	m.tree.deletePending = ""
	m.tree.deleteChoice = 0
	m.git.discardPending = nil
	m.editor.dirtyPromptPath = ""
	m.editor.dirtyPromptChoice = 0
	m.panes.tabClose = nil
	m.problems.detail = nil
	m.problems.hover = nil
	m.memoryBrowser = nil
	m.lsp.popup = NewLSPPopupState()
	m.OverlayState = NewOverlayState()

	for id := range m.reveals {
		if id != string(ui.OverlayCommandPalette) {
			delete(m.reveals, id)
		}
	}
}
