package viewmodel

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"crude/tui/placenav"
	"crude/tui/viewstate"

	"crude/workspace/eventbus"
	"crude/workspace/projectstore"
	"crude/workspace/subpane"

	"crude/tui/agentnav"

	"crude/workspace/gitrepo"

	"crude/workspace/terminalruntime"

	tea "charm.land/bubbletea/v2"

	"crude/agent/prompthistory"
	"crude/agent/provider"
	"crude/agent/session"
	"crude/agent/sessiondb"
	"crude/core/shellport"
	"crude/internal/buildinfo"
	"crude/tui/cell"
	"crude/tui/compositor"
	"crude/tui/editor"
	"crude/tui/filetree"
	"crude/tui/input"
	"crude/tui/rendering"
	"crude/tui/screens/activitybar"
	"crude/tui/screens/activitylist"
	"crude/tui/screens/boardbrowser"
	filepickerscreen "crude/tui/screens/filepicker"
	"crude/tui/screens/findinfiles"
	"crude/tui/screens/gitpanel"
	"crude/tui/screens/launcher"
	historyscreen "crude/tui/screens/localhistory"
	"crude/tui/screens/memorybrowser"
	"crude/tui/screens/problems"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/screens/shellchat"
	"crude/tui/screens/shelleditor"
	"crude/tui/screens/shellfooter"
	"crude/tui/screens/shellheader"
	"crude/tui/screens/shellinput"
	"crude/tui/screens/shelltabs"
	"crude/tui/screens/shellterm"
	"crude/tui/screens/shelltree"
	"crude/tui/screens/statusoverview"
	"crude/tui/screens/termdock"
	"crude/tui/screens/workspacehub"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/tui/ui/popup"
	"crude/tui/window"
	"crude/tui/wm"
	captypes "crude/types/capability"
	"crude/types/insight"
	"crude/types/inspect"
	"crude/types/setting"
	"crude/types/statuscenter"
	"crude/workspace"
)

const (
	ModeChat        = workspace.ModeChat
	ModeTextOverlay = workspace.ModeTextOverlay
	ModeFilePicker  = workspace.ModeFilePicker
)

type App struct {
	launchFile              string
	launchFileMissing       bool
	commandExampleContext   string
	openingEntry            shellport.Workspace
	rememberedSidebarHidden *bool // A launch collapse does not replace this client's explicit choice.
	ws                      shellport.Workspace
	hostBidi                hostBidi // host terminal BiDi mode (text_direction.go)
	tuiBuildID              string
	tuiStartedAt            time.Time
	shellControlRevision    uint64
	shellControlStamp       [32]byte
	shellControlPending     int
	diagnosticReads         inspect.Store

	// Focus belongs to this shell, never to the workspace runtime. A second
	// shell must not observe or reset another shell's navigation stack.
	FocusStack *FocusStack
	AgentView  *agentnav.Selection
	// ActiveSession selects this client's composer/settings owner. Core commands
	// receive an explicit session or agent identity instead of reading it.
	ActiveSession *workspace.Session
	ModelName     string

	// TUI-owned presentation state. Workspace retains only domain data and
	// services; these controls and render projections are owned by the host.
	Theme    *theme.Theme
	Input    input.Model
	Feedback *feedbackSink
	// settingsLSPHealth is the language-server snapshot last given to Settings.
	settingsLSPHealth         []statuscenter.LSPServerHealth
	workspacePanelLastVersion uint64
	workspacePanelLastSecond  int64
	workspacePanelVisible     workspacePanelVisibility
	workspaceSessions         workspaceSessionCache
	Win                       *window.Window
	BufferMgr                 *editor.BufferManager
	Tree                      *TreeState
	treeReveal                *treeRevealIntent
	FindReplace               *popup.FindReplaceState
	findDomain                findDomain
	findChat                  *shellchat.Screen
	// findChatRect and findChatTitle place and name the open transcript find.
	findChatRect              ui.Rect
	findChatTitle             string
	LastContextMenu           *ui.ContextMenuState
	ContextMenuOpenedAt       time.Time
	TextPrompt                *ui.TextPromptState
	TreeDeletePending         string
	treeDeletes               []*treeDeleteOperation
	treeMovePending           *treeMoveRequest
	treeClip                  *treeClipboard
	treeLastMove              *treeMove
	TreeDeleteChoice          int
	GitDiscardPending         *gitrepo.Change
	gitDiscardPreview         *gitrepo.DiscardPreview
	gitDiscardSequence        uint64
	FilePicker                *filepickerscreen.Screen
	diagnosticDetail          *diagnosticPopover
	diagnosticHover           *diagnosticPopover
	planHover                 *planHoverState
	connectionHover           *connectionHoverState
	updateUI                  updateUIState
	preferencesSaveGeneration uint64
	// diagnosticsReport saves a diagnostics report; the application installs it.
	diagnosticsReport func(context.Context) (string, error)
	remotes           *remoteManagerState
	remoteUICommands  []tea.Cmd

	// Composer state changes at session activation, never from Paint. Warm
	// sessions retain their editor; cold persisted drafts load asynchronously.
	composerHydratedFor *workspace.Session
	// workspaceResumeID is the session the Workspace panel asked to resume;
	// its composer takes the keyboard once the session is shown.
	workspaceResumeID string
	// dragGhostPainted reports that the last frame carried a drag ghost, so
	// the next frame is composed again to remove it.
	dragGhostPainted     bool
	composerDraftEpoch   uint64
	composerDraftClient  *composerDraftClient
	pendingOrchestrators map[string]bool
	// pendingFirstInputs are first messages for new sessions whose tab is
	// still pending; each is sent once its session reaches this shell.
	pendingFirstInputs map[string][]provider.UserInput
	// askArrivals are Ask Crude requests whose new chat has not reached this
	// shell; askChips wait for their session's draft to finish loading.
	askArrivals map[string]*askRequest
	askChips    map[*workspace.Session][]sessiondb.Reference
	// askSends are prepared Ask Crude prompts waiting for their file's save.
	askSends []askPendingSend
	// planCommentPrints is the plan comment record each editor shows;
	// planSplit moves a plan that is opening beside its chat.
	planCommentPrints map[*editor.Editor]uint64
	planSplit         *planSplitRequest
	// planDocs caches each plan file's revision for one planReviewEpoch.
	planDocs        map[string]planDocCache
	planReviewEpoch uint64
	// planDecisionEpoch is the epoch the open plan decision last followed.
	planDecisionEpoch           uint64
	workspaceAttachSequence     uint64
	workspaceAttachCancel       context.CancelFunc
	workspaceAttachPending      bool
	workspaceSwitchIntent       *remoteWorkspaceSwitchIntent
	preferencePrompt            *preferencePrompt
	workspaceSwitchPreparations map[*remoteWorkspacePreparation]struct{}
	sessionLifecycleSequence    uint64
	sessionLifecyclePending     bool
	// sessionLifecycleAfterErrand is the user's latest session request made
	// while the automatic Errand open held the slot; it starts when that open
	// settles. A new attachment discards it with the Errand state.
	sessionLifecycleAfterErrand func() tea.Cmd
	// sessionRequestedAt is when the user asked for the session that is still
	// opening; sessionWaitNoticed is the request already told to wait.
	sessionRequestedAt     time.Time
	sessionWaitNoticed     uint64
	composerDraftErr       error
	composerDraftOwners    map[*workspace.Session]*composerDraftOwner
	composerDraftWrites    sync.WaitGroup
	composerDraftStopping  atomic.Bool
	pendingInputAdmissions map[*session.InputAdmissionIntent]struct{}
	referenceOverlay       *referenceOverlayState
	attachmentOpen         *attachmentOpenState
	terminalImages         terminalImageState
	pixelMotion            pixelMotionState
	imageResidency         imageResidency
	imagePlacements        []tea.ImagePlacement
	pastedTextRequests     []pastedTextStoredMsg
	// fileAttachTarget is the draft that opened Attach files.
	fileAttachTarget           composerTarget
	DirtyPromptPath            string
	DirtyPromptChoice          int
	operationIssue             *operationIssueOwner
	pendingOperationIssues     []statuscenter.OperationIssue
	settingsPrompt             *settingsPromptState
	capabilityOperations       map[uint64]capabilityOperation
	capabilityPicker           *capabilityPickerOwner
	capabilitySnapshotCancel   context.CancelFunc
	capabilitySnapshotSequence uint64
	launcherCapabilityCancel   context.CancelFunc
	launcherCapabilitySequence uint64
	launcherCapabilityAt       time.Time
	agentPrompt                *agentPromptState
	agentPrompts               []*agentPromptState
	// pendingTabClose owns the remaining closes while a file awaits a
	// Save/Discard/Cancel decision or its writer.
	pendingTabClose *paneTabClose
	// lastFocusedAgent and lastFocusedEditorPath remember the agent and the
	// file the user focused most recently, for Split with Agent / with File.
	lastFocusedAgent      string
	lastFocusedEditorPath string
	// navHistory is Go Back / Go Forward (navigation_history.go).
	navHistory              placenav.History
	restoringNavigation     bool
	ChatAreaHeight          int
	LastInteractionTime     time.Time
	SpinFrame               int
	Prompts                 *prompthistory.Store
	promptHistoryPath       string
	promptHistoryGeneration uint64
	LastSettings            setting.Settings

	// Display state (owned by viewmodel; tracks what's visible/active)
	EditorState       *EditorState
	editorClipboard   editor.LineClipboard
	OverlayState      *OverlayState
	LSPPopup          *LSPPopupState
	editorSettings    setting.Editor
	treeHiddenSetting bool
	editorSaves       map[string]*editorSaveState
	editorChanges     *editorChangesView

	eventBus *eventbus.Bus
	width    int
	height   int

	// Compositing engine
	compositor         *compositor.Compositor
	windowManager      *wm.WindowManager
	renderCtx          *wm.RenderContext
	framePresented     bool // the compositor holds a complete reusable cell frame
	frameGate          frameGate
	headerClockSecond  int64 // wall-clock source generation, not presented-frame state
	chatReflowContentW int
	chatReflowInnerW   int

	// Root component tree (Phase 13.9): ONE ui.Host mounts the whole shell
	// (header/status/tabs/sidebar/chat/input/editor/launcher/deckMount/termDock)
	// and paints into ONE full-screen surface. Per-screen Hosts and layer
	// surfaces are deleted; the per-session PanelDeck Hosts survive inside
	// shellRoot's deckMount adapter. Terminals use a workspace termDock slot,
	// not the session PanelDeck.
	mainSurf        *surface.Surface // full-screen shell surface (replaces all layer surfaces)
	shell           *shellRoot
	rootHost        *ui.Host
	terminalBlurred bool
	desktop         desktopNotices
	mainPanes       *mainPaneLayout
	paneFilePicker  *paneFilePickerOwner
	untitledSave    *untitledSaveOwner
	editorReload    *editorReloadPrompt
	webLink         *webLinkPrompt
	diskConflict    *diskConflictPrompt
	// diskNotices is the policy state of disk-change notices.
	diskNotices     diskNotices
	liveConflict    *liveConflictPrompt
	paneFileOpenSeq uint64
	// paneRestoreCeiling accepts the pane opens queued by one layout
	// restoration. A later deliberate open raises paneFileOpenSeq above it
	// and cancels the rest.
	paneRestoreCeiling uint64
	// problemsScreen is the Problems pane; syncWorkspacePanels feeds it.
	problemsScreen         *problems.Screen
	liveEditors            map[*editor.Editor]*liveEditorState
	liveOpenRefs           *liveDocumentRefs
	editorCommands         []tea.Cmd
	editorSyntaxJobs       map[<-chan struct{}]*editor.Editor
	editorConfigRequests   map[*editor.Editor]*editorConfigRequest
	editorConfigGeneration uint64
	selectionFormatting    *selectionFormatState
	// Rectangles computed by computeContentLayout each frame; they drive
	// shell slot geometry AND viewmodel policy (mouse region classification
	// for editor/divider/status and focus-stack updates).
	sessionDeckRect ui.Rect
	inputRect       ui.Rect
	chatRect        ui.Rect
	editorRect      ui.Rect
	termDockRect    ui.Rect

	// frameOverlay holds unsaved shell-frame paddings from the live settings
	// preview (FramePreviewMsg). It sits on top of the persisted theme frame
	// so the inset tracks each keystroke; CancelMsg clears it back to the
	// saved values. Nil = no live override for that side.
	frameOverlay *theme.Insets

	actionRegistry     *ui.ActionRegistry
	overlayHost        *ui.OverlayHost
	subPaneProjections *subPaneProjectionRegistry
	sessionProjections *sessionProjectionRegistry

	// The Agents view's open sections for this attachment, its section specs
	// published every frame, and the cached Previous agents rows.
	agentAccordion    agentSectionState
	agentSectionSpecs [2]activitylist.Section
	previousAgents    previousAgentRows

	// App-scoped fields (not on workspace.Workspace)
	headerScreen          *shellheader.Screen
	footerScreen          *shellfooter.Screen
	tabScreen             *shelltabs.Screen
	sidebarScreen         *shelltree.Screen
	activityBar           *activitybar.Screen
	activityList          *activitylist.Screen
	agentFolded           map[string]bool // agent IDs whose children the Agents sidebar hides
	errandPrepared        map[string]bool // Errand agents already minimized in this shell
	errandMenu            *ui.ContextMenuState
	errandMenuHasEditor   bool
	errandEnsureInFlight  bool                 // one workspace-Errand ensure request is running
	errandEnsureScheduled bool                 // an ensure waits for its start time and a free lifecycle slot
	errandEnsureEarliest  time.Time            // do not start the ensure before this time
	errandEnsureFailed    bool                 // Errand could not start; wait for a settings change or new work
	errandOrders          []provider.UserInput // work waiting until the workspace Errand is open
	errandEnsureError     string               // the last open failure, shown when the user opens Errand
	errandOpenRequested   bool                 // the user opened Errand before the core returned it
	tooltip               pointerTooltip       // the one hover tooltip of the shell
	gitPanel              *gitpanel.Panel
	activityView          activitybar.View
	termScreens           map[string]*shellterm.Screen
	commandOutputs        map[string]*commandOutputWindow
	terminalClientID      string
	lastTerminalID        string
	wheelHost             *ui.Host
	terminalLeases        map[string]terminalruntime.Lease
	terminalReads         map[string]bool
	terminalDirty         map[string]bool
	terminalPlacements    map[string]terminalruntime.Placement
	terminalQueue         []tea.Cmd
	terminalBusy          bool
	terminalClipboard     map[string]string
	terminalClosed        map[string]bool
	// terminalClaims records why this shell asked for a terminal's input
	// control, so the answer is reported (or kept quiet) for that reason.
	terminalClaims        map[string]terminalClaim
	termDock              *termdock.Screen
	termDockHeight        int
	termDockFocused       bool
	suppressTermClose     string
	inputScreen           *shellinput.Screen
	chatScreen            *shellchat.Screen
	thinkingPaneSequence  uint64
	thinkingRenderAsync   bool
	thinkingRenderBusy    atomic.Bool
	thinkingPresentations map[thinkingPresentationKey]*subpane.SubPane
	editorScreen          *shelleditor.Screen
	launcherScreen        *launcher.Screen
	onboarding            onboardingState
	projectTools          projectToolsState
	workspaceInfos        []projectstore.Info
	workspaceActivity     workspaceActivityState
	workspaceListLoading  bool
	workspaceListError    string
	workspaceListCancel   context.CancelFunc
	historyScreen         *historyscreen.Screen
	historyOperation      *historyOperation
	// The Workspace panel and its pages; hubReads fences their reads.
	hub                       *workspacehub.Hub
	hubTabs                   *statusoverview.Surface
	hubSessions               *statusoverview.Surface
	historyPanel              *historyscreen.Panel
	hubOverview               *workspacehub.Overview
	hubStorage                *workspacehub.Storage
	hubReads                  hubReads
	hubCleanup                *hubCleanupPrompt
	historySafety             *historySafetyView
	historySafetyOperation    *historySafetyOperation
	commandPaletteModel       *commandPaletteModel
	findInFiles               *findinfiles.Screen
	findInFilesRequest        uint64
	findInFilesGen            int
	projectSearchDraft        projectSearchDraft
	filePreview               *fileSearchPreview
	goToFileLanding           goToFileLanding // cited position of a chat reference
	chatFileSeq               uint64          // latest chat file reference request
	projectReplace            *projectReplaceReview
	memoryBrowser             *memorybrowser.Screen
	boardBrowser              *boardbrowser.Screen
	perf                      perfState
	gitReviews                map[window.TabID]*gitReviewView
	gitExplorerReviewGen      uint64
	gitExplorerReviewCancel   context.CancelFunc
	gitPrepareGen             uint64
	gitPrepareInFlight        bool
	gitPrepareDirty           bool
	gitPrepareCancel          context.CancelFunc
	gitEvidenceCancel         map[window.TabID]context.CancelFunc
	gitEvidenceSequence       uint64
	gitPreviewSequence        uint64
	gitCommitWriteSequence    uint64
	gitCommitActionPreviewSeq uint64
	gitCommitWriteCancel      context.CancelFunc
	localDiffs                map[window.TabID]*localDiffView
	comparisonWork            map[*comparisonWork]struct{}
	comparisonSearchJobs      map[<-chan struct{}]comparisonSearchSurface
	comparisonWidthGen        uint64
	comparisonGeometryGen     uint64
	comparisonReflow          bool
	comparisonReflowCancel    context.CancelFunc
	workspacePanelHeights     map[string]int
	toolLayout                viewstate.ToolLayout
	viewMemoryVersion         uint64
	viewMemorySaveQueued      bool
	viewMemorySaving          bool
	viewMemorySavedVersion    uint64
	// viewMemory persists this client's own presentation choices for the
	// current workspace; viewMemoryMarked is the last observation of them.
	viewMemory           *viewstate.Store
	viewMemoryMarked     viewMemoryMarks
	viewMemoryLoadErr    error
	incomingViewMemory   *viewMemoryArrival
	treeHiddenChoice     *bool  // this client's tree toggle; nil follows the setting
	rememberedAgent      string // agent this client last had selected here
	agentFoldRevision    uint64
	capabilitySnapshot   captypes.Snapshot
	providerPresets      []setting.ProviderPreset
	asyncIO              atomic.Pointer[appAsyncIOState]
	asyncIOStopped       atomic.Bool
	asyncIOStopOnce      sync.Once
	coreRestart          *coreRestartController
	treeWatcherLifeMu    sync.Mutex // fences startup admission against UI shutdown
	treeWatcherStarts    sync.WaitGroup
	launcherLoadGen      atomic.Uint64 // generation of the in-flight async launcher load
	gitRefreshGen        atomic.Uint64
	gitRepository        string
	gitRepositoryService shellport.GitService
	gitRepositoryGen     uint64
	gitRepositoryCatalog gitRepositoryCatalog
	gitLog               gitLogState
	gitGroupGen          uint64
	gitRebasePlanSeq     uint64
	oneShotConfirms      map[ui.OverlayID]func(int) tea.Cmd
	gitBranchFavorites   gitBranchFavorites
	gitLineHistory       gitLineHistoryState
	gitChangelists       map[gitChangelistKey]*gitChangelistState
	gitTestRun           *gitCommitTestRun

	editorGitGen         atomic.Uint64
	editorGitStale       atomic.Bool
	editorGitEditAt      time.Time // most recent text change awaiting projection refresh
	editorGitSince       time.Time // start of the current unrefreshed burst (hold cap)
	editorGitCancel      context.CancelFunc
	sourceControlTimeout time.Duration
	treeGitRefreshAt     time.Time
	// Header Git reconciliation (git_snapshot.go): watcher events arm a
	// debounced, coalesced silent snapshot read so the header identity follows
	// the repository without the user opening the Git panel.
	gitSnapshotEventAt time.Time // most recent unreconciled watcher event
	gitSnapshotBurstAt time.Time // start of the current unreconciled burst
	gitSnapshotAt      time.Time // when the last snapshot read settled
	gitReadsInFlight   int       // snapshot reads (explicit or silent) awaiting a result
	// gitReadsBoundary is the Git generation of the last workspace boundary:
	// results at or below it belong to an abandoned project and hold no slot.
	gitReadsBoundary uint64
	// gitRemoteSeq identifies the running fetch, pull, push or merge;
	// gitRemoteCancel stops it.
	gitRemoteSeq    uint64
	gitRemoteCancel context.CancelFunc
	gitMerge        *gitMergeDialog
	// panelPlacements records surfaces shown as a tab or window instead of
	// in the dock (panel_placement.go).
	panelPlacements map[string]panelPlacement
	// paneFocusSeen is Window's focused group at the last window-focus sync.
	paneFocusSeen         window.GroupID
	workspaceSwitchGen    atomic.Uint64 // invalidates project-bound async callbacks
	pendingDocumentTopics map[string]shellport.LiveDocumentsChangedMsg
	pendingInsights       map[string]shellport.DocumentInsightMsg
	lspRequestCtx         context.Context // canceled whenever the workspace generation changes
	lspRequestCancel      context.CancelFunc
	signatureHelp         *signatureHelpState
	signatureHelpIntent   *signatureHelpIntent
	codeActions           *codeActionState
	projectFormatting     bool
	navigation            *navigationState
	completion            *completionState
	completionIntent      *completionIntent
	// suggest owns Errand's editor suggestions in this shell.
	suggest                      suggestionState
	completionSequence           uint64
	inlayViews                   map[*editor.Editor]*inlayViewState
	inlayViewSequence            uint64
	semanticViews                map[*editor.Editor]*semanticViewState
	semanticViewSequence         uint64
	occurrence                   *occurrenceRequest
	inlayInspector               *inlayInspectorState
	editorSnippet                *editorSnippetState
	editorGhost                  *editorGhostView
	lspDiagnostics               shellport.LSPDiagnosticConsumer
	lspFacts                     map[string]insight.Diagnostics
	listedErrors, listedWarnings int
	lspTreeProjection            map[string]diagnosticTreeProjection
	lspTreeVisible               bool
	reveals                      map[string]revealAnim // in-flight popup reveal animations (overlay ID → anim)

	OnQuit        func()
	OnExitMessage func()

	Quit           bool
	lastCancelTime time.Time
}

// NewApp builds the shell app around a workspace port and its provider presets.
func NewApp(ws shellport.Workspace, presets []setting.ProviderPreset) *App {
	th := theme.FromPreset(themePresetFromSettings(ws.LoadAppSettings()))
	applyWorkspaceFrame(&th, ws)
	im := input.NewModel(th)
	headerScreen := shellheader.New(th)
	footerScreen := shellfooter.New(th, ui.DefaultRegistry())
	tabScreen := shelltabs.New(th)
	inputScreen := shellinput.New(th)
	chatScreen := shellchat.New(th)
	editorScreen := shelleditor.New(th)
	rendering.SetInvalidUTF8Logger(func(tag, msg string, pairs ...any) {
		if ws.Logger() != nil {
			ws.Logger().Warn(tag, msg, pairs...)
		}
	})
	var treeModel *filetree.Model
	if _, connected := ws.(shellport.ClientFiles); connected {
		treeModel = filetree.NewPlaceholderFileTreeModel(ws.RootPath())
	} else {
		treeModel = filetree.NewFileTreeModel(ws.RootPath())
	}
	treeModel.SetShowHidden(ws.LoadAppSettings().UI.ShowHiddenFilesOrDefault())
	tree := NewTreeState(treeModel, th.Tree.Config.DefaultWidth)
	sidebarScreen := shelltree.New(th, treeModel)
	activityBar := activitybar.New(th)
	activityList := activitylist.New(th)
	gitPanel := gitpanel.New(th)
	termDock := termdock.New(th)
	termDock.SetPanel(termdock.PanelGit, gitPanel)
	bufferMgr := editor.NewBufferManager()
	comp := compositor.NewCompositor(80, 24)
	wmgr := wm.NewWindowManager()
	rctx := wm.NewRenderContext(th)
	eb := eventbus.New()
	ws.SetEventBus(eb)

	// Start on workspace home; sessions remain in the Workspace panel.
	// The workspace listing loads asynchronously (refreshLauncherAsync from
	// Init) so the first frame never blocks on the workspace DB scan.
	launcherScreen := launcher.New(th)
	launcherScreen.BeginLoad(ws.RootPath())

	// The root tree: one Host mounts the whole shell and paints into one
	// full-screen surface. The compositor renders this single surface under
	// the floating windows (see View()).
	shell := newShellRoot(headerScreen, footerScreen, activityBar, sidebarScreen, termDock)
	rootHost := ui.NewHost(th, shell)
	rootHost.SetPointerTextSelection(true)
	launcherScreen.SetFocusHandler(rootHost.Focus)
	gitPanel.SetFocusHandler(rootHost.Focus, rootHost.Focused)

	edState := NewEditorState()
	edState.Editor = editor.New(th)

	registry := ui.DefaultRegistry()
	im.SetActionRegistry(input.ActionRegistryAdapter{
		HintForFn:      func(id string) string { return registry.HintFor(ui.ActionID(id)) },
		HintLabelForFn: func(id string) string { return registry.HintLabelFor(ui.ActionID(id)) },
	})
	overlay := ui.NewOverlayHost(wmgr)
	// The overlay stack scopes the shell Host's focus: opening an overlay
	// captures the current shell focus and closing it restores the exact
	// prior focus path (Phase 5 focus scopes).
	overlay.SetFocusHost(rootHost)
	subPaneProjections := newSubPaneProjectionRegistry(th)
	subPaneProjections.SetProjectRoot(ws.RootPath())

	mainSurf := surface.NewSurface("main-shell", 80, 24, cell.TransparentBlank())
	comp.Root().AddChild(mainSurf)

	app := &App{
		ws:                  ws,
		tuiBuildID:          buildinfo.ExecutableID(),
		tuiStartedAt:        time.Now(),
		AgentView:           agentnav.New(ws.AgentMgr()),
		FocusStack:          NewFocusStack(),
		ModelName:           ws.InitialModelName(),
		composerDraftOwners: make(map[*workspace.Session]*composerDraftOwner),
		Theme:               th,
		Input:               im,
		Win:                 window.New(th),
		BufferMgr:           bufferMgr,
		Tree:                tree,
		FilePicker:          filepickerscreen.New(th),
		LastSettings:        ws.InitialSettings(),
		EditorState:         edState,
		OverlayState:        NewOverlayState(),
		LSPPopup:            NewLSPPopupState(),
		editorSettings:      ws.LoadAppSettings().Editor,
		treeHiddenSetting:   ws.LoadAppSettings().UI.ShowHiddenFilesOrDefault(),
		toolLayout:          viewstate.DefaultToolLayout(),
		editorSaves:         make(map[string]*editorSaveState),
		headerScreen:        headerScreen,
		footerScreen:        footerScreen,
		tabScreen:           tabScreen,
		sidebarScreen:       sidebarScreen,
		activityBar:         activityBar,
		activityList:        activityList,
		gitPanel:            gitPanel,
		termScreens:         make(map[string]*shellterm.Screen),
		termDock:            termDock,
		termDockHeight:      12,
		inputScreen:         inputScreen,
		chatScreen:          chatScreen,
		editorScreen:        editorScreen,
		launcherScreen:      launcherScreen,
		shell:               shell,
		rootHost:            rootHost,
		mainSurf:            mainSurf,
		providerPresets:     presets,
		compositor:          comp,
		windowManager:       wmgr,
		eventBus:            eb,
		renderCtx:           rctx,
		lastCancelTime:      time.Now(),
		actionRegistry:      registry,
		overlayHost:         overlay,
		subPaneProjections:  subPaneProjections,
	}
	app.Feedback = newFeedbackSink(app)
	app.bindClipboardOwners()
	app.sessionProjections = newSessionProjectionRegistry(th, app.clipboardCopyCommand)
	if _, connected := ws.(shellport.ClientFiles); connected {
		app.Tree.Model = newClientFileTree(app)
		app.sidebarScreen.SetModel(app.Tree.Model)
	}
	app.initWorkspacePanels()
	app.termDock.SetTooltipFunc(app.terminalTooltip)
	if app.sidebarScreen != nil {
		app.sidebarScreen.SetPathSearchHandler(app.beginTreePathSearch)
	}

	app.registerOverlayHandlers()
	// The workspace's suggestion choice is known from the first frame, so the
	// footer and the first turn-on question never see an unset mode.
	app.applySuggestionSettings(ws.LoadAppSettings().Prediction)
	// Saved right-to-left choices hold from the first frame. The host
	// terminal learns its mode when the program starts (Init).
	app.applyTextDirectionSettings(ws.LoadAppSettings())

	return app
}

// SwitchProject performs the workspace domain switch, then rebuilds the TUI
// projections that are rooted in the old project directory. Workspace does
// not construct file-tree renderers or editor controls.
func (m *App) SwitchProject(projectDir string) error {
	if sameWorkspaceRoot(m.ws.RootPath(), projectDir) {
		return nil
	}
	for _, tab := range m.EditorState.Tabs {
		if tab != nil && tab.Editor != nil {
			if saving := m.editorSaves[tab.Editor.BufferID()]; saving != nil && saving.inFlight {
				return fmt.Errorf("file save is still in progress; retry the workspace switch after it finishes")
			}
			if tab.Editor.Modified() {
				m.showDirtyClosePrompt(tab.Path)
				return fmt.Errorf("save or discard changes in %s before switching workspaces", tab.Editor.BaseTitle())
			}
		}
	}
	m.flushComposerDraft()
	if m.composerDraftErr != nil {
		return fmt.Errorf("save composer draft before switching workspace: %w", m.composerDraftErr)
	}
	state := m.beginWorkspaceSwitch()
	if err := m.ws.SwitchProject(projectDir); err != nil {
		state.restore(m)
		return err
	}
	// Workspace.SwitchProject has loaded the target workspace overrides. Apply
	// its effective palette before constructing any target-owned projections.
	m.applyThemePreset(themePresetFromSettings(m.ws.LoadAppSettings()))
	m.finishWorkspaceSwitch()
	m.editorSaves = make(map[string]*editorSaveState)
	m.applyEditorSettings(m.ws.LoadAppSettings().Editor)
	m.applySuggestionSettings(m.ws.LoadAppSettings().Prediction)
	m.applyTextDirectionSettings(m.ws.LoadAppSettings())
	return nil
}

// SetPromptHistory installs the global prompt-history store and seeds
// composer up/down recall from it.
func (m *App) SetPromptHistory(store *prompthistory.Store) {
	if store == nil {
		store = prompthistory.New()
	}
	m.Prompts = store
	m.promptHistoryPath = prompthistory.DefaultPath()
	m.syncPromptRecall()
}

// recordPrompt folds a submitted prompt into the global history and returns a
// command that persists the store to disk off the UI thread. The in-memory
// fold is synchronous so ↑ recalls the prompt immediately; the file write is
// deferred. Merged repeats still save, because they change count/lastSeen/text.
func (m *App) recordPrompt(text string, referenceIDs ...string) tea.Cmd {
	var refs []sessiondb.Reference
	if store := m.RefStore(); store != nil {
		for _, id := range referenceIDs {
			if ref, ok := store.Reference(id); ok && ref.Active() {
				refs = append(refs, ref)
			}
		}
	}
	return m.recordPromptWithReferences(text, refs)
}

func (m *App) recordPromptWithReferences(text string, refs []sessiondb.Reference) tea.Cmd {
	sessionID := ""
	if m.ActiveSession != nil {
		sessionID = m.ActiveSession.SessionID
	}
	return m.recordSessionPrompt(sessionID, text, refs)
}

func (m *App) recordSessionPrompt(sessionID, text string, refs []sessiondb.Reference) tea.Cmd {
	if cmd, handled := m.recordRemoteSessionPrompt(sessionID, text, refs); handled {
		return cmd
	}
	if m.Prompts == nil || strings.TrimSpace(text) == "" {
		return nil
	}
	text = strings.TrimSpace(text)
	var attachments []prompthistory.Attachment
	for _, span := range input.FindRefRanges(text, refs) {
		for _, ref := range refs {
			if ref.ID == span.ID {
				attachments = append(attachments, prompthistory.Attachment{Start: span.Start, End: span.End, Reference: ref})
				break
			}
		}
	}
	m.Prompts.Record(text, time.Now(), attachments...)
	m.syncPromptRecall()
	path := m.promptHistoryPath
	store := m.Prompts
	return func() tea.Msg {
		return promptHistorySavedMsg{store: store, err: store.Save(path)}
	}
}

// syncPromptRecall refreshes the composer's recall slice from the store.
func (m *App) syncPromptRecall() {
	m.Input.SetHistory(m.Prompts.Entries())
}

func modeName(m workspace.Mode) string {
	return workspace.ModeName(m)
}

func (m *App) SetReferences(refs []sessiondb.Reference) {
	if m.RefStore() == nil {
		return
	}
	for _, ref := range refs {
		m.RefStore().AddExisting(ref)
	}
	m.Input.SetReferenceStore(m.RefStore())
}

func (m *App) SetProgram(p *tea.Program) {
	m.thinkingRenderAsync = p != nil
	if m.eventBus != nil {
		if p == nil {
			m.eventBus.SetSink(nil)
		} else {
			m.eventBus.SetSink(programMessageSink{program: p})
		}
	}
	if p != nil {
		if replica, ok := m.ws.(shellport.Replica); ok {
			replica.StartReplica()
		}
	}
}

func (m *App) Init() tea.Cmd {
	m.onboarding.trust.awaitingFirstSize = true
	draftCmd := m.hydrateComposerDraftCmd()
	// Wire diagnostics before starting workspace LSP so fast servers cannot
	// populate LSPManager's cache without notifying the tree/status update path.
	m.wireLSPDiagnostics()
	m.syncFileTreeDiagnosticsFromLSP()

	// Hook file tree watcher events into the LSP server so it learns about
	// disk changes (git checkout, external edits, etc.). Workspace switches
	// use this exact helper too, keeping startup and replacement in lockstep.
	if _, connected := m.ws.(shellport.ClientFiles); !connected && m.Tree != nil {
		m.wireAndStartWorkspaceTreeWatcher(m.Tree.Model)
	}

	// Kick the async launcher workspace listing for the welcome screen so
	// the first frame paints immediately (no workspace DB scan on boot).
	if m.launcherScreen != nil {
		m.refreshLauncherAsync(m.ws.RootPath())
	}

	var statusCmd tea.Cmd
	if m.ws != nil && m.ws.Status() != nil {
		center := m.ws.Status()
		statusCmd = func() tea.Msg {
			if err := center.Hydrate(); err != nil {
				return statusHydrateErrMsg{Err: err}
			}
			return workspace.StatusCenterHydratedMsg{}
		}
	}
	m.requestWorkspaceErrandEnsure()
	m.reportViewMemoryLoadError()
	m.showEntryFolderNotice()
	return tea.Batch(m.hostBidiStartCmd(), m.refreshRemotes(), m.beginClientFileTreeLoad(), draftCmd, tickCmd(), statusCmd, m.refreshSourceControl(), m.capabilitySnapshotCmd(), m.loadRemotePromptHistory(), m.onboardingCmd(), m.desktopNoticeEventsCmd())
}

// openSessionInfo uses the native read-only text reader for a session fact.
// It does not modify the composer or the underlying session.
func (m *App) openSessionInfo(title, content string) {
	if m.overlayHost == nil {
		return
	}
	m.overlayHost.Close(ui.OverlayTextOverlay)
	screen := m.sessionTextOverlay()
	if screen == nil {
		return
	}
	screen.OpenReadOnly("session-info", title, content)
	m.setMode(ModeTextOverlay)
}

// openTextOverlayWindow opens the text overlay as a floating window.
func (m *App) openTextOverlayWindow() {
	m.overlayHost.Close(ui.OverlayTextOverlay)
	p := m.activeSessionProjection()
	if p == nil || p.textOverlay == nil {
		return
	}

	title := p.textOverlay.Title()
	if title == "" {
		title = "Edit"
	}
	w, h := fitFloatingSize(m.width, m.height, 96, 30, 32, 8)
	if p.textOverlay.RefID() == "session-info" {
		// A short session fact should not occupy an attachment editor's full
		// 30 rows. Long facts retain the same scrollable reader and height cap.
		w, _ = fitFloatingSize(m.width, m.height, 80, 30, 32, 8)
		rows := 0
		for line := range strings.SplitSeq(p.textOverlay.Value(), "\n") {
			rows += len(rendering.WordWrap(line, max(1, w-4)))
		}
		w, h = fitFloatingSize(m.width, m.height, w, min(30, rows+4), 32, 8)
	}
	frame := ui.NewWindowFrameWidget(
		m.Theme,
		ui.NewID(ui.RootID, "textoverlay-frame"),
		ui.FrameWindow,
		title,
		p.textOverlay,
		nil,
		true,
		w,
		h,
	)
	p.textOverlay.SetFocusHandler(frame.Focus)
	p.textOverlay.FocusInput()

	win := wm.NewFloatingWindow(string(ui.OverlayTextOverlay), title, frame,
		w, h,
		wm.WithDecoration(true),
		wm.WithMovable(true),
		wm.WithResizable(true),
		wm.WithClosable(true),
		wm.WithMinSize(min(32, w), min(8, h)),
		wm.WithClickOutside(wm.ClickOutsideKeepRoute),
	)
	wm.CenterOnScreen(win, m.width, m.height)
	m.overlayHost.Open(ui.OverlayTextOverlay, win, ui.DefaultOverlayPolicy(), func() {
		if m.referenceOverlay != nil && m.referenceOverlay.cancel != nil {
			m.referenceOverlay.cancel()
		}
		m.referenceOverlay = nil
		p.textOverlay.Close()
		m.setMode(ModeChat)
	})
}

// openFilePickerWindow opens the file picker as a floating window.
// WindowFrame owns the file picker's visual chrome; WM owns its interactions.
func (m *App) openFilePickerWindow() {
	m.overlayHost.Close(ui.OverlayFilePicker)

	folderMode := m.FilePicker.Mode() == filepickerscreen.ModeFolder
	saveMode := m.FilePicker.Mode() == filepickerscreen.ModeSaveFile
	w, h := fitFloatingSize(m.width, m.height, 96, 28, 60, 18)
	title := "Attach Files"
	if folderMode {
		title = "New workspace"
	} else if saveMode {
		title = "Save File"
	}
	role := ui.FrameWindow
	if saveMode {
		role = ui.FrameDialog
	}
	frame := ui.NewWindowFrameWidget(
		m.Theme,
		ui.NewID(ui.RootID, "filepicker-frame"),
		role,
		title,
		m.FilePicker,
		nil,
		!saveMode,
		w,
		h,
	)
	if saveMode {
		frame.Frame().SetIcon(ui.ConfirmPromptInfo.Icon())
	}
	m.FilePicker.SetFocusHandler(frame.Focus)
	if saveMode {
		m.FilePicker.FocusSaveName()
	} else {
		m.FilePicker.FocusFilter()
	}
	win := wm.NewFloatingWindow(string(ui.OverlayFilePicker), title, frame,
		w, h,
		wm.WithDecoration(true),
		wm.WithMovable(true),
		wm.WithClosable(!saveMode),
		wm.WithResizable(true),
		wm.WithModal(true),
		wm.WithFocusable(true),
		wm.WithMinSize(minInt(60, w), minInt(14, h)),
		wm.WithMaxSize(maxInt(w, m.width-2), maxInt(h, m.height-2)),
		wm.WithClickOutside(wm.ClickOutsideIgnore),
	)
	wm.CenterOnScreen(win, m.width, m.height)
	m.overlayHost.Open(ui.OverlayFilePicker, win, ui.ModalDialogPolicy(), func() {
		m.paneFilePicker = nil
		if owner := m.untitledSave; owner != nil {
			m.overlayHost.Close(untitledOverwriteOverlay)
			if p := owner.review; p != nil {
				if p.cancel != nil {
					p.cancel()
				}
				m.releaseUntitledReview(p)
			}
			if intent := m.workspaceSwitchIntent; intent != nil && intent.prompt == owner.editor {
				intent.saving = false
			}
			m.untitledSave = nil
		}
		m.invalidatePathSearch(m.FilePicker)
		m.invalidateDirectoryAsyncLoad(m.FilePicker)
		m.FilePicker.Close()
		m.setMode(ModeChat)
	})
}

// openWorkspaceSettings opens the JetBrains-style workspace settings as a floating window.
func (m *App) openWorkspaceSettings() {
	m.openSettings(setting.ScopeWorkspace)
}

func (m *App) openApplicationSettings() {
	m.openSettings(setting.ScopeApplication)
}

func (m *App) openApplicationAccounts() {
	m.openSettingsTo(setting.ScopeApplication, true)
}

func (m *App) openApplicationMainAgent() tea.Cmd {
	return m.openApplicationAgent("role/default")
}

func (m *App) openApplicationAgent(id string) tea.Cmd {
	return m.openApplicationAgentPage(id, "")
}

// openApplicationAgentPage opens one agent's settings on one tab.
func (m *App) openApplicationAgentPage(id, page string) tea.Cmd {
	m.openSettingsTo(setting.ScopeApplication, false)
	if fw := m.windowManager.Window(string(ui.OverlayWorkspaceSettings)); fw != nil {
		if frame, ok := fw.Content.(*ui.WindowFrameWidget); ok {
			if body, ok := frame.Body().(*settingsui.WorkspaceSettingsSurface); ok {
				cmd := body.ShowAgentPage(id, page)
				frame.Host().MarkLayout()
				return cmd
			}
		}
	}
	return nil
}

// settingsLayers is the one source Settings is built from: the application
// layer, the effective workspace settings and the sparse workspace overlay,
// read together so a form never mixes a fresh layer with a stale one.
func (m *App) settingsLayers() (application, effective setting.App, overrides setting.WorkspaceOverrides) {
	application, effective, overrides = m.ws.AppDefaults(), m.ws.LoadAppSettings(), m.ws.LoadWorkspaceOverrides()
	if len(effective.Agents.Categories) == 0 {
		effective.Agents = m.ws.WorkspaceAgentDefaults()
	}
	return application, effective, overrides
}

func (m *App) openSettings(scope setting.Scope) {
	m.openSettingsTo(scope, false)
}

func (m *App) openSettingsTo(scope setting.Scope, accounts bool) {
	m.overlayHost.Close(ui.OverlaySettingsPrompt)
	m.overlayHost.Close(ui.OverlayWorkspaceSettings)

	appDefaults, effective, overrides := m.settingsLayers()
	working := appDefaults
	title := "Application Settings"
	if scope == setting.ScopeWorkspace {
		working = effective
		title = "Workspace Settings"
	}
	wsWidget := popup.NewWorkspaceSettingsScoped(m.Theme, working, m.providerPresets, scope, appDefaults, overrides)
	if body, ok := wsWidget.Component().(*settingsui.WorkspaceSettingsSurface); ok {
		body.Model().SetCapabilitySnapshot(m.capabilitySnapshot)
		m.bindRemoteSettings(body)
	}

	w, h := fitFloatingSize(m.width, m.height, minInt(124, m.width-8), minInt(28, m.height-4), 60, 18)
	frame := ui.NewWindowFrameWidget(
		m.Theme,
		ui.NewID(ui.RootID, "workspace-settings-frame"),
		ui.FrameWindow,
		title,
		wsWidget.Component(),
		wsWidget,
		true,
		w,
		h,
	)
	wsWidget.SetFocusHandler(frame.Focus)
	win := wm.NewFloatingWindow(string(ui.OverlayWorkspaceSettings), title, frame,
		w, h,
		wm.WithDecoration(true),
		wm.WithMovable(true),
		wm.WithResizable(true),
		wm.WithClosable(true),
		wm.WithFocusable(true),
		wm.WithModal(true),
		wm.WithMinSize(minInt(60, w), minInt(18, h)),
		wm.WithMaxSize(maxInt(w, m.width-2), maxInt(h, m.height-2)),
		wm.WithClickOutside(wm.ClickOutsideIgnore),
	)
	wm.CenterOnScreen(win, m.width, m.height)
	m.overlayHost.Open(ui.OverlayWorkspaceSettings, win, ui.ModalDialogPolicy(), func() {
		if body := m.settingsSurface(win); body != nil {
			body.CancelRemoteAccess()
			body.CancelCodeTools()
		}
		if m.settingsPrompt != nil && m.settingsPrompt.parent == win {
			m.overlayHost.Close(ui.OverlaySettingsPrompt)
		}
		// A tool confirmation that sent the user here to turn on Auto Review
		// stayed pending behind the settings window; re-present it now.
		m.openNextAgentPrompt()
	})
	frame.Host().MarkLayout()
	frame.Host().Layout()
	if accounts {
		if len(appDefaults.Accounts) == 0 {
			wsWidget.ShowAccountSetup()
		} else {
			wsWidget.ShowAccounts()
		}
		frame.Host().MarkLayout()
		frame.Host().Layout()
	} else {
		wsWidget.FocusSearch()
	}
	win.MarkContentDirty()
	m.requestSettingsShellInventory()
}

// switchSettingsScope replaces only the draft; the window and its retained
// controls still own geometry, focus and scroll. A delayed request belongs to
// the old draft, not the next window or scope.
func (m *App) switchSettingsScope(msg settingsui.ScopeMsg) {
	if m.overlayHost == nil || m.ws == nil || msg.Target == nil || msg.Scope == msg.Target.Scope() ||
		(msg.Scope != setting.ScopeApplication && msg.Scope != setting.ScopeWorkspace) {
		return
	}
	win := m.overlayHost.Window(ui.OverlayWorkspaceSettings)
	body := m.settingsSurface(win)
	if body == nil || body.Model() != msg.Target || msg.Target.Saving() {
		return
	}
	application, effective, overrides := m.settingsLayers()
	working := application
	if msg.Scope == setting.ScopeWorkspace {
		working = effective
	}
	next := settingsui.NewScoped(m.Theme, working, m.providerPresets, msg.Scope, application, overrides)
	next.SetCapabilitySnapshot(m.capabilitySnapshot)
	body.SetScopeModel(next)
	m.bindRemoteSettings(body)
	win.Content.(*ui.WindowFrameWidget).Host().MarkLayout()
	win.MarkContentDirty()
}

func (m *App) updateSettingsWindowTitle() {
	if m.windowManager == nil {
		return
	}
	fw := m.windowManager.Window(string(ui.OverlayWorkspaceSettings))
	if fw == nil {
		return
	}
	frame, ok := fw.Content.(*ui.WindowFrameWidget)
	if !ok {
		return
	}
	body, ok := frame.Body().(*settingsui.WorkspaceSettingsSurface)
	if !ok || frame.Frame() == nil {
		return
	}
	if title := body.WindowTitle(); title != frame.Frame().Title() {
		frame.Frame().SetTitle(title)
		frame.Host().MarkLayout()
		fw.MarkContentDirty()
	}
}

func fitFloatingSize(screenW, screenH, preferredW, preferredH, minW, minH int) (int, int) {
	maxW := screenW - 4
	maxH := screenH - 4
	if maxW < 10 {
		maxW = screenW
	}
	if maxH < 6 {
		maxH = screenH
	}
	w, h := preferredW, preferredH
	if w > maxW {
		w = maxW
	}
	if h > maxH {
		h = maxH
	}
	if w < minW && maxW >= minW {
		w = minW
	}
	if h < minH && maxH >= minH {
		h = minH
	}
	return w, h
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// handleQuit implements hierarchical quit: close tab first, quit if no tabs.
func (m *App) handleQuit() (tea.Model, tea.Cmd) {
	// First, close any focused floating window
	if m.windowManager != nil {
		if fw := m.focusedPopup(); fw != nil {
			if fw.ID == string(ui.OverlayWorkspaceSettings) {
				return m, m.closePopupWindowByID(fw.ID)
			}
			m.overlayHost.Close(ui.OverlayID(fw.ID))
			return m, nil
		}
	}
	// A closable passive/interactive deck panel is the top-most rung. Decision
	// panels close only through their own action (closing means deny/cancel),
	// and status panels are not closable, so the chord falls through and
	// minimizes the tab; a pending decision stays pending for its restore.
	if projection := m.activeSessionDeck(); projection != nil && projection.deck.IsOpen() {
		if panel := projection.deck.Active(); panel != nil && panel.Closable && panel.CloseAction == "" && panel.Policy != ui.PanelBlocking {
			if panel.ID == sessionSettingsPanelID && projection.settings != nil {
				projection.settings.RestoreSnapshot()
			}
			projection.deck.CloseActive()
			projection.deckHost.MarkLayout()
			projection.deckFocused = projection.deck.IsOpen()
			return m, nil
		}
	}

	// If there's an editor open, close it
	if m.isGitReviewActive() {
		return m, m.handleAgentTabClose(m.Win.ActiveIndex())
	}
	if m.EditorState.ActiveView != "" {
		m.closeEditorTab()
		return m, nil
	}

	// If there are window tabs, close the active one. Closing a tab
	// consumes the quit: the key must never tear down the app while other
	// tabs (orchestrators, editors) remain open.
	if m.Win.IsOpen() && m.Win.TabCount() > 0 {
		activeIdx := m.Win.ActiveIndex()
		if activeIdx >= 0 {
			// A tab was closed (or the launcher fallback shown): the quit
			// is consumed. Quitting is only reachable via the fall-through
			// below when there were no tabs to close at all.
			return m, m.handleAgentTabClose(activeIdx)
		}
	}

	// No tabs left and no sessions: quit
	for _, tab := range m.EditorState.Tabs {
		if tab == nil || tab.Editor == nil {
			continue
		}
		if state := m.editorSaves[tab.Editor.BufferID()]; state != nil && state.inFlight {
			if m.Feedback != nil {
				m.Feedback.NotifyInfo("Waiting for the file save to finish")
			}
			return m, nil
		}
		if tab.Editor.Modified() {
			m.showDirtyClosePrompt(tab.Path)
			return m, nil
		}
	}
	m.Quit = true
	return m, tea.Quit
}

// toggleComposer opens or closes the composer floating window.
func (m *App) toggleComposer() (tea.Model, tea.Cmd) {
	if m.overlayHost.IsOpen(ui.OverlayComposer) {
		m.overlayHost.Close(ui.OverlayComposer)
		return m, nil
	}

	p := m.activeSessionProjection()
	if p == nil || p.composer == nil {
		return m, nil
	}
	p.composer.Open("")
	frame := ui.NewWindowFrameWidget(
		m.Theme,
		ui.NewID(ui.RootID, "composer-frame"),
		ui.FrameWindow,
		"Composer",
		p.composer,
		nil,
		true,
		72,
		24,
	)
	p.composer.SetFocusHandler(frame.Focus)
	p.composer.FocusInput()

	fw := wm.NewFloatingWindow(string(ui.OverlayComposer), "Composer", frame,
		72, 24,
		wm.WithMinSize(40, 10),
		wm.WithClickOutside(wm.ClickOutsideKeepRoute),
	)
	wm.CenterOnScreen(fw, m.width, m.height)
	m.overlayHost.Open(ui.OverlayComposer, fw, ui.DefaultOverlayPolicy(), func() {
		p.composer.Close()
	})
	return m, nil
}

func (m *App) openSessionSettings() {
	p := m.activeSessionProjection()
	if p == nil || p.settings == nil {
		return
	}
	open := false
	if p.deck != nil {
		for _, panel := range p.deck.Panels() {
			open = open || panel.ID == sessionSettingsPanelID
		}
	}
	if !open {
		effective, base := sessionSettingsSnapshot(m.ActiveSession)
		p.settings.SetInheritance(effective, base, sessionSettingsOverrides(m.ActiveSession))
	}
	p.settings.ConfigureAccounts(m.ws.AllAccounts())
	if lsp := m.ws.LSPMgr(); lsp != nil {
		p.settings.SetWorkspaceCodeIntelligence(lsp.Settings().Enabled)
	}
	p.settings.SaveSnapshot()
	m.openSessionSettingsPanel()
}

// registerOverlayHandlers registers per-overlay content-click and hover
// handlers on the OverlayHost. Each handler delegates to the existing App
// method for that popup type, replacing the bespoke switch statements in
// popupmouse.go.
func (m *App) registerOverlayHandlers() {
	if m.overlayHost == nil {
		return
	}
	oh := m.overlayHost

	// Every NON-MODAL, non-typing overlay open starts a slide-in reveal on its
	// WindowFrame (driven by the per-frame tick). Popovers, palettes and
	// menus get the subtle open animation; modals (dirty-close, tree-delete,
	// file picker, settings) appear instantly for snappy confirmation UX.
	// Editor popovers show readable content immediately. Typing, browsing and
	// error inspection must not wait for an expanding empty frame.
	// The reveal is a no-op for windows without a WindowFrame body.
	oh.SetOnOpen(func(id ui.OverlayID, fw *wm.FloatingWindow) {
		if content, ok := fw.Content.(interface{ Host() *ui.Host }); ok && content.Host() != nil {
			content.Host().SetClipboardCopy(m.clipboardCopyCommand)
		}
		switch id {
		case ui.OverlayCompletion, ui.OverlayNavigation, ui.OverlayInlayHints, ui.OverlayOutline,
			ui.OverlaySnippetChoices, ui.OverlaySignatureHelp, ui.OverlaySymbolHover,
			ui.OverlayDiagHover, ui.OverlayDiagContext, ui.OverlayTextPrompt, codeActionsOverlay,
			ui.OverlayPlanHover, ui.OverlayConnectionHealth, ui.OverlayTooltip:
			return
		}
		if entry := oh.Get(id); entry != nil && entry.Policy.Modal {
			return
		}
		// Pane windows mount live main content; its geometry (editor and
		// composer rects) must be exact from the first frame.
		if _, pane := paneGroupFromOverlay(id); pane {
			return
		}
		// Terminal geometry drives the engine (and a PTY's rows). Animating
		// the body height is a real resize, which can move initial output
		// into history before the window becomes visible.
		if ui.IsTerminalOverlay(id) {
			return
		}
		m.beginReveal(fw, string(id))
	})

	oh.RegisterContentHandler(ui.OverlayContextMenu, func(host *ui.OverlayHost, fw *wm.FloatingWindow, localX, localY int, msg tea.Msg) tea.Cmd {
		return m.clickContextMenu(localX, localY)
	})
	oh.RegisterHoverHandler(ui.OverlayContextMenu, func(host *ui.OverlayHost, fw *wm.FloatingWindow, localX, localY int, button tea.MouseButton) {
		m.hoverContextMenu(localX, localY)
	})

	oh.RegisterContentHandler(ui.OverlayFindReplace, func(host *ui.OverlayHost, fw *wm.FloatingWindow, localX, localY int, msg tea.Msg) tea.Cmd {
		return m.clickFindReplace(localX, localY, msg)
	})
	oh.RegisterHoverHandler(ui.OverlayFindReplace, func(host *ui.OverlayHost, fw *wm.FloatingWindow, localX, localY int, button tea.MouseButton) {
		m.hoverFindReplace(localX, localY)
	})

	oh.RegisterContentHandler(ui.OverlayDirtyClose, func(host *ui.OverlayHost, fw *wm.FloatingWindow, localX, localY int, msg tea.Msg) tea.Cmd {
		return m.clickDirtyPrompt(localX, localY)
	})
	oh.RegisterContentHandler(ui.OverlayPreferenceConfirm, func(host *ui.OverlayHost, fw *wm.FloatingWindow, localX, localY int, msg tea.Msg) tea.Cmd {
		if choice := confirmFrameButtonAt(fw, localX, localY); choice >= 0 {
			if choice == preferenceOption {
				m.togglePreferenceOption()
				if cw, ok := fw.Content.(*ui.ComponentWidget); ok {
					ui.SetConfirmFocus(cw, preferenceOption)
				}
				return nil
			}
			return m.resolvePreferencePrompt(choice == 0)
		}
		return nil
	})
	oh.RegisterHoverHandler(ui.OverlayPreferenceConfirm, func(host *ui.OverlayHost, fw *wm.FloatingWindow, localX, localY int, button tea.MouseButton) {
		if cw, ok := fw.Content.(*ui.ComponentWidget); ok {
			ui.SetConfirmHover(cw, confirmFrameButtonAt(fw, localX, localY))
		}
	})
	oh.RegisterHoverHandler(ui.OverlayDirtyClose, func(host *ui.OverlayHost, fw *wm.FloatingWindow, localX, localY int, button tea.MouseButton) {
		m.hoverDirtyPrompt(localX, localY)
	})
	oh.RegisterContentHandler(ui.OverlayOperationIssue, func(host *ui.OverlayHost, fw *wm.FloatingWindow, localX, localY int, msg tea.Msg) tea.Cmd {
		return m.forwardEventToWindowContent(fw, msg)
	})
	oh.RegisterContentHandler(ui.OverlaySettingsPrompt, func(host *ui.OverlayHost, fw *wm.FloatingWindow, localX, localY int, msg tea.Msg) tea.Cmd {
		if choice := confirmFrameButtonAt(fw, localX, localY); choice >= 0 {
			return m.activateSettingsPrompt(choice)
		}
		return nil
	})
	oh.RegisterHoverHandler(ui.OverlaySettingsPrompt, func(host *ui.OverlayHost, fw *wm.FloatingWindow, localX, localY int, button tea.MouseButton) {
		if cw, ok := fw.Content.(*ui.ComponentWidget); ok {
			ui.SetConfirmHover(cw, confirmFrameButtonAt(fw, localX, localY))
		}
	})
	oh.RegisterContentHandler(ui.OverlayAgentPrompt, func(host *ui.OverlayHost, fw *wm.FloatingWindow, localX, localY int, msg tea.Msg) tea.Cmd {
		return m.forwardEventToWindowContent(fw, msg)
	})

	oh.RegisterContentHandler(ui.OverlayTextPrompt, func(host *ui.OverlayHost, fw *wm.FloatingWindow, localX, localY int, msg tea.Msg) tea.Cmd {
		return m.clickTextPrompt(localX, localY, msg)
	})

	oh.RegisterContentHandler(ui.OverlayTreeDelete, func(host *ui.OverlayHost, fw *wm.FloatingWindow, localX, localY int, msg tea.Msg) tea.Cmd {
		return m.clickTreeDeleteConfirm(localX, localY)
	})
	oh.RegisterHoverHandler(ui.OverlayTreeDelete, func(host *ui.OverlayHost, fw *wm.FloatingWindow, localX, localY int, button tea.MouseButton) {
		m.hoverTreeDeleteConfirm(localX, localY)
	})

	oh.RegisterContentHandler(ui.OverlayFilePicker, func(host *ui.OverlayHost, fw *wm.FloatingWindow, localX, localY int, msg tea.Msg) tea.Cmd {
		return m.forwardEventToWindowContent(fw, msg)
	})
	oh.RegisterContentHandler(ui.OverlayComposer, func(host *ui.OverlayHost, fw *wm.FloatingWindow, localX, localY int, msg tea.Msg) tea.Cmd {
		return m.forwardEventToWindowContent(fw, msg)
	})
	oh.RegisterContentHandler(ui.OverlayTextOverlay, func(host *ui.OverlayHost, fw *wm.FloatingWindow, localX, localY int, msg tea.Msg) tea.Cmd {
		return m.forwardEventToWindowContent(fw, msg)
	})

	oh.RegisterContentHandler(ui.OverlayCompletion, func(host *ui.OverlayHost, fw *wm.FloatingWindow, localX, localY int, msg tea.Msg) tea.Cmd {
		return m.forwardEventToWindowContent(fw, msg)
	})
	oh.RegisterContentHandler(ui.OverlaySnippetChoices, func(_ *ui.OverlayHost, fw *wm.FloatingWindow, _, _ int, msg tea.Msg) tea.Cmd {
		return m.forwardEventToWindowContent(fw, msg)
	})

	oh.RegisterContentHandler(ui.OverlayOutline, func(host *ui.OverlayHost, fw *wm.FloatingWindow, localX, localY int, msg tea.Msg) tea.Cmd {
		return m.clickOutline(localX, localY)
	})
	oh.RegisterHoverHandler(ui.OverlayOutline, func(host *ui.OverlayHost, fw *wm.FloatingWindow, localX, localY int, button tea.MouseButton) {
		m.hoverOutline(localY)
	})

	oh.RegisterContentHandler(ui.OverlayCommandPalette, func(host *ui.OverlayHost, fw *wm.FloatingWindow, localX, localY int, msg tea.Msg) tea.Cmd {
		return m.clickCommandPalette(fw, localX, localY, msg)
	})
	oh.RegisterHoverHandler(ui.OverlayCommandPalette, func(host *ui.OverlayHost, fw *wm.FloatingWindow, localX, localY int, button tea.MouseButton) {
		m.hoverCommandPalette(fw, localX, localY)
	})
}
