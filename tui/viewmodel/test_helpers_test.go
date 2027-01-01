package viewmodel

import (
	"os"
	"reflect"
	"runtime"
	"testing"
	"time"

	"crude/workspace/agentstate"
	"crude/workspace/subpane"
	"crude/workspace/workstatus"

	"crude/tui/agentnav"

	"crude/workspace/gitrepo"
	"crude/workspace/langserver"

	"crude/agent/turnloop"
	"crude/workspace/terminalruntime"

	tea "charm.land/bubbletea/v2"
	"golang.org/x/term"

	"crude/agent/provider"
	"crude/agent/session"
	"crude/core/shellport"
	"crude/tui/cell"
	"crude/tui/compositor"
	"crude/tui/editor"
	"crude/tui/fileicons"
	"crude/tui/filetree"
	"crude/tui/input"
	"crude/tui/screens/activitybar"
	"crude/tui/screens/activitylist"
	"crude/tui/screens/confirmation"
	"crude/tui/screens/gitpanel"
	"crude/tui/screens/launcher"
	"crude/tui/screens/question"
	"crude/tui/screens/shellchat"
	"crude/tui/screens/shelleditor"
	"crude/tui/screens/shellfooter"
	"crude/tui/screens/shellheader"
	"crude/tui/screens/shellinput"
	"crude/tui/screens/shelltabs"
	"crude/tui/screens/shellterm"
	"crude/tui/screens/shelltree"
	"crude/tui/screens/termdock"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/tui/window"
	"crude/tui/wm"
	"crude/types/setting"
	"crude/workspace"
)

// appCommandSettleLimit bounds one command journey. Opening a 23-megapixel
// picture takes under a second, but its pixel loops run about ten times
// slower under the race detector, so that build gets a longer bound.
func appCommandSettleLimit() time.Duration {
	if raceDetector {
		return 40 * time.Second
	}
	return 8 * time.Second
}

// runAppCommand drives a command through the same message/update loop used by
// Bubble Tea: commands run off Update, and the owning shell can install pushed
// publications while a command is waiting for their application. Product-result
// messages are handled by App.Update, never a test-specific acknowledgement path.
func runAppCommand(t *testing.T, app *App, command tea.Cmd, observers ...func(tea.Msg)) {
	t.Helper()
	if command == nil {
		return
	}
	var fifo <-chan any
	if entry, ok := liveTestFIFOs.Load(app); ok {
		fifo = entry.(liveTestFIFO).fifo
	}
	type commandResult struct {
		id  int
		msg tea.Msg
	}
	results := make(chan commandResult, 64)
	waiting := map[int]string{}
	pending, launched := 0, 0
	launch := func(cmd tea.Cmd) {
		if cmd == nil {
			return
		}
		launched++
		if launched > cap(results) {
			t.Fatal("app command journey did not settle")
		}
		pending++
		id := launched
		waiting[id] = runtime.FuncForPC(reflect.ValueOf(cmd).Pointer()).Name()
		go func() { results <- commandResult{id, cmd()} }()
	}
	launch(command)
	deadline := time.NewTimer(appCommandSettleLimit())
	defer deadline.Stop()
	for pending > 0 {
		var message tea.Msg
		select {
		case result := <-results:
			delete(waiting, result.id)
			message = result.msg
			pending--
		case message = <-fifo:
			// Fault-injection wrappers delegate this exact attachment. Match
			// liveTestPump's owner remap, never weaken production fences.
			if topic, ok := message.(shellport.LiveDocumentsChangedMsg); ok && topic.Owner != app.ws {
				switch app.ws.(type) {
				case *lostLiveResponse, *lostSnapshotResponse:
					topic.Owner = app.ws
					message = topic
				}
			}
		case <-t.Context().Done():
			t.Fatal("app command journey cancelled:", t.Context().Err())
		case <-deadline.C:
			t.Fatal("app command journey did not settle with its pushed publications:", waiting)
		}
		if batch, ok := message.(tea.BatchMsg); ok {
			for _, cmd := range batch {
				launch(cmd)
			}
			continue
		}
		if message == nil {
			continue
		}
		// tea.Sequence has no exported message type.
		if steps := reflect.ValueOf(message); steps.Kind() == reflect.Slice && steps.Type().Elem() == reflect.TypeFor[tea.Cmd]() {
			for i := range steps.Len() {
				runAppCommand(t, app, steps.Index(i).Interface().(tea.Cmd), observers...)
			}
			continue
		}
		for _, observe := range observers {
			observe(message)
		}
		model, next := app.Update(message)
		if model != app {
			t.Fatalf("command replaced App with %T", model)
		}
		launch(next)
	}
}

type noopEventSender struct{}

// openTestAgentPrompt mounts a request-specific screen for component-policy
// tests. Family routing tests enter through enqueueAgentPrompt instead.
func openTestAgentPrompt(t testing.TB, app *App, projection *sessionProjection, req agentPromptRequest) *agentPromptState {
	t.Helper()
	if req.agentID == "" {
		req.agentID = "agent"
	}
	if req.blockID == "" {
		req.blockID = "block-1"
	}
	if app.ws.AgentMgr().Node(req.agentID) == nil {
		app.ws.AgentMgr().AddOrchestrator(req.agentID, &agentstate.State{})
	}
	// A prompt is admitted only from a live turn's permission event, which
	// records its block as pending (AgentState.handleBlocking).
	if node := app.ws.AgentMgr().Node(req.agentID); node.State != nil {
		node.State.PendingBlockID = req.blockID
	}
	state := &agentPromptState{request: req, projection: projection}
	if req.kind == agentPromptQuestions {
		state.question = question.New(app.Theme)
		if count, err := state.question.ResetWithError(req.questionsJSON); err != nil || count == 0 {
			t.Fatalf("invalid question fixture: %v", err)
		}
	} else {
		state.confirmation = confirmation.New(app.Theme)
		state.confirmation.Reset(confirmation.Details{Question: req.question, Tool: req.tool})
	}
	app.agents.prompts = append(app.agents.prompts, state)
	app.openInlineAgentPrompt(state, true)
	return state
}

func (noopEventSender) SendAgentEvent(typ string, data any)                  {}
func (noopEventSender) SendAgentEventWithID(typ string, data any, id string) {}
func (noopEventSender) SendAgentEventEnvelope(turnloop.AgentEvent)           {}

// sessionFactSender delivers session facts (status rows, the goal) to the
// workspace as the core does, and drops turn events like noopEventSender.
type sessionFactSender struct{ ws *workspace.Workspace }

func (s sessionFactSender) SendAgentEvent(typ string, data any) {
	s.SendAgentEventWithID(typ, data, "")
}
func (s sessionFactSender) SendAgentEventWithID(typ string, data any, id string) {
	if typ == "status_row" || typ == "goal" {
		s.ws.ApplyAgentEvent(agentstate.Event{Type: typ, Data: data, AgentID: id})
	}
}
func (sessionFactSender) SendAgentEventEnvelope(turnloop.AgentEvent) {}

// newTestApp builds an App with the full shell tree mounted (all shell
// screens under one rootHost painted into mainSurf) plus the workspace
// stubs. No compositor/renderCtx are created; tests that call View()
// should use newFullTestApp instead.
func newTestApp(t testing.TB) *App {
	t.Helper()
	th := theme.DefaultDark()
	wmgr := wm.NewWindowManager()
	im := input.NewModel(th)

	headerScreen := shellheader.New(th)
	footerScreen := shellfooter.New(th, ui.DefaultRegistry())
	tabScreen := shelltabs.New(th)
	inputScreen := shellinput.New(th)
	chatScreen := shellchat.New(th)
	editorScreen := shelleditor.New(th)
	sidebarScreen := shelltree.New(th, nil)
	activityBar := activitybar.New(th)
	activityList := activitylist.New(th)
	gitPanel := gitpanel.New(th)
	launcherScreen := launcher.New(th)
	launcherScreen.SetData(".", nil)
	termDock := termdock.New(th)
	termDock.SetPanel(termdock.PanelGit, gitPanel)

	shell := newShellRoot(headerScreen, footerScreen, activityBar, sidebarScreen, termDock)
	rootHost := ui.NewHost(th, shell)

	app := &App{
		ws: shellport.Local(&workspace.Workspace{
			AgentMgr:  agentstate.NewManager(),
			PaneMgr:   subpane.NewPaneManager(),
			Git:       gitrepo.New("."),
			TermMgr:   terminalruntime.NewManager("."),
			StartTime: time.Now(),
			LSPMgr:    langserver.New(nil),
			Status:    workstatus.New(nil, nil),
		}),
		FocusStack:         NewFocusStack(),
		ActiveSession:      &workspace.Session{},
		Theme:              th,
		Tree:               NewTreeState(nil, 30),
		SpinFrame:          0,
		OverlayState:       NewOverlayState(),
		EditorState:        NewEditorState(),
		actionRegistry:     ui.DefaultRegistry(),
		windowManager:      wmgr,
		overlayHost:        ui.NewOverlayHost(wmgr),
		subPaneProjections: newSubPaneProjectionRegistry(th),
		headerScreen:       headerScreen,
		footerScreen:       footerScreen,
		shell:              shell,
		rootHost:           rootHost,
		mainSurf:           surface.NewSurface("main-shell", 80, 24, cell.TransparentBlank()),
		width:              80,
		height:             24,
		chat: chatFeature{
			screen: chatScreen,
		},
		activity: activityFeature{
			bar:  activityBar,
			list: activityList,
		},
		tree: treeFeature{
			screen: sidebarScreen,
		},
		panes: panesFeature{
			tabs: tabScreen,
		},
		editor: editorFeature{
			buffers: editor.NewBufferManager(),
		},
		composer: composerFeature{
			input:  im,
			screen: inputScreen,
		},
	}
	app.chat.view = setting.ChatViewFull // the compact view has tests of its own
	app.launcher.screen = launcherScreen
	app.lsp.popup = NewLSPPopupState()
	app.sessions.projections = newSessionProjectionRegistry(th, nil)
	app.terminals.screens = make(map[string]*shellterm.Screen)
	app.terminals.dock = termDock
	app.terminals.dockHeight = 12
	app.editor.screen = editorScreen
	app.git.panel = gitPanel
	app.AgentView = agentnav.New(app.ws.AgentMgr())

	app.Feedback = newFeedbackSink(app)
	app.bindClipboardOwners()
	app.initWorkspacePanels()
	app.Win = window.New(th)
	app.resetPictures() // as NewApp: every surface shows pictures
	launcherScreen.SetFocusHost(rootHost)
	gitPanel.SetFocusHandler(rootHost.Focus, rootHost.Focused)
	originalWorkspace := wsOf(app)
	t.Cleanup(func() {
		app.StopAsyncIO()
		// Tests can replace or wrap the port. The original concrete fixture
		// remains ours even when Unwrap cannot reach it through that wrapper.
		if current := wsOf(app); current != nil && current != originalWorkspace {
			current.Close()
		}
		originalWorkspace.Close()
	})
	return app
}

// newFullTestApp is newTestApp plus a compositor/renderCtx so View() works.
func newFullTestApp(t testing.TB) *App {
	t.Helper()
	app := newTestApp(t)
	app.compositor = compositor.NewCompositor(app.width, app.height)
	app.renderCtx = wm.NewRenderContext(app.Theme)
	return app
}

func TestAppFixtureClosesOriginalWorkspaceAfterPortReplacement(t *testing.T) {
	var original *workspace.Workspace
	defer func() {
		if original != nil {
			original.Close()
		}
	}()
	t.Run("wrapped-port", func(t *testing.T) {
		app := newTestApp(t)
		original = wsOf(app)
		app.ws = &struct{ shellport.Workspace }{app.ws}
	})
	if original == nil || original.Status != nil {
		t.Fatal("replacing the test port leaked the fixture's original workspace")
	}
}

// addBackendTestOrchestrator exercises the real Workspace -> Session turn
// admission path while keeping provider events inert.
func addBackendTestOrchestrator(t *testing.T, app *App) string {
	t.Helper()
	previousActive := app.ActiveSession
	wsOf(app).RootPath = t.TempDir()
	wsOf(app).WorkspaceDir = t.TempDir()
	if app.ws.SessionsByID() == nil {
		wsOf(app).SessionsByID = make(map[string]*workspace.Session)
	}
	if app.ws.SessionsByAgent() == nil {
		wsOf(app).SessionsByAgent = make(map[string]*workspace.Session)
	}
	owner, err := wsOf(app).CreateSession(testAccountConfig(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	orchestrator, err := wsOf(app).StartOrchestrator(owner.SessionID, sessionFactSender{ws: wsOf(app)})
	if err != nil {
		t.Fatal(err)
	}
	app.AddOrchestrator(orchestrator.ID)
	if previousActive != nil {
		app.ActiveSession = previousActive
	}
	t.Cleanup(func() {
		app.ws.CloseAgent(orchestrator.ID)
		wsOf(app).Close()
	})
	return orchestrator.ID
}

// newEditorPaintApp builds a compositor-backed App with a real file tree so
// the DocumentEditor shell can be painted on the first View().
func newEditorPaintApp(t *testing.T, root string) *App {
	t.Helper()
	th := theme.DefaultDark()
	w, h := 100, 30
	app := newFullTestApp(t)
	wsOf(app).Logger = stubLogger{}
	app.width = w
	app.height = h
	app.Theme = th
	app.editor.buffers = editor.NewBufferManager()

	treeModel := filetree.NewFileTreeModel(root)
	app.Tree = NewTreeState(treeModel, 24)
	app.Tree.Visible = true
	app.tree.screen.SetModel(treeModel)

	app.chat.areaHeight = h - 6
	app.EditorState = NewEditorState()
	app.EditorState.Editor = editor.New(th)
	return app
}

// paintShellFrame runs the full per-frame shell configuration and paint for
// tests: geometry, slots, projections, and the root-host render into mainSurf.
func (m *App) paintShellFrame() {
	m.rootHost.MarkPaint()
	m.configureShell()
	m.renderShellToSurface()
	m.syncRootFocus()
}

// View IDs used by mounted-control assertions; these are not shell slots.
const (
	shellTabsSlot shellSlotID = shellSlotCount + iota
	shellChatSlot
	shellInputSlot
	shellEditorSlot
	shellLauncherSlot
	shellDeckSlot
	shellGitReviewSlot
)

// shellSlotActive reports whether the corresponding control is mounted, whether
// directly in the shell or in the focused tab's retained main-pane view.
func (m *App) shellSlotActive(id shellSlotID) bool {
	if m.shell == nil || m.rootHost == nil {
		return false
	}
	var control ui.Component
	switch id {
	case shellChatSlot:
		control = m.chat.screen
	case shellInputSlot:
		control = m.composer.screen
	case shellEditorSlot:
		control = m.editor.screen
	case shellTabsSlot:
		control = m.panes.tabs
	case shellLauncherSlot:
		if m.launcher.screen != nil {
			control = m.launcher.screen
		}
	case shellDeckSlot:
		if m.panes.layout != nil && m.Win != nil {
			if g := m.panes.layout.groups[m.Win.ActiveGroup()]; g != nil && g.view != nil && g.view.deck != nil {
				control = g.view.deck
			}
		}
	case shellHeaderSlot:
		control = m.shell.header
	case shellFooterSlot:
		control = m.shell.footer
	case shellActivitySlot:
		control = m.shell.activity
	case shellSidebarSlot:
		control = m.shell.sidebar
	case shellTermDockSlot:
		control = m.shell.termDock
	case shellGitReviewSlot:
		if view := m.activeGitReview(); view != nil {
			control = view.screen
		}
	case shellMainPanesSlot:
		control = m.shell.mainPanes
	}
	if control == nil {
		return false
	}
	rect, mounted := m.rootHost.ScreenRect(control.ID())
	return mounted && !rect.Empty()
}

// rootHandleFocus sets the root-host focus and dispatches one message,
// returning the EventResult (mirrors dispatchKeyPress's per-target routing).
func (m *App) rootHandleFocus(focus ui.ComponentID, msg any) ui.EventResult {
	if m.rootHost == nil {
		return ui.EventResult{}
	}
	m.rootHost.Focus(focus)
	return m.rootHost.Handle(msg)
}

// testAccountConfig is an explicitly configured local test connection. Tests
// that exercise real session admission must not rely on credential fallbacks.
func testAccountConfig() *session.Config {
	agents := session.DefaultAgentsConfig()
	profile := agents.Profiles[agents.ActiveProfile]
	main := profile.Categories[session.CategoryDefault]
	main.AccountID, main.Model = "test", "test-model"
	profile.Categories[session.CategoryDefault] = main
	agents.Profiles[agents.ActiveProfile] = profile
	return &session.Config{Accounts: map[string]provider.Account{"test": {ID: "test", ProviderID: "openai", Label: "Test", APIKey: "test", Connection: provider.Template{Name: "OpenAI", ProviderURL: "http://127.0.0.1:1", APIStandard: "openai", AuthType: provider.AuthProtocol}}}, Agents: agents}
}

// selectDeckSession binds the exact session family before creating or selecting
// its real window tab. Raw ActiveSession alone does not mount a pane.
func selectDeckSession(t *testing.T, app *App, session *workspace.Session, agentID string) {
	t.Helper()
	if app.ws.SessionsByAgent() == nil {
		wsOf(app).SessionsByAgent = make(map[string]*workspace.Session)
	}
	app.ws.SessionsByAgent()[agentID] = session
	app.AddOrchestrator(agentID)
	if app.ActiveSession != session || app.Win.ActiveTab() == nil || app.Win.ActiveTab().Title != app.agentTabTitle(agentID) {
		t.Fatal("session family was not selected through its window tab")
	}
}

// wsOf returns the concrete workspace behind a test App. Tests run the shell
// against shellport.Local and reach runtime internals directly.
func wsOf(app *App) *workspace.Workspace { return shellport.Unwrap(app.ws) }

// termSvc ensures and returns the concrete terminal service for tests that
// drive PTY output directly.
func termSvc(app *App) *terminalruntime.Service {
	app.terminalService()
	return wsOf(app).Terminals
}

// setFocusEditor moves keyboard focus to the open editor pane. It clears the
// focus stack so focusTarget() falls through to FocusEditor and no stale
// FocusInput shadows the editor. Only meaningful when an editor tab is open.
func (m *App) setFocusEditor() {
	if m.Win != nil && !m.isEditorActive() && len(m.Win.AllGroupIDs()) > 1 {
		for _, id := range m.Win.AllGroupIDs() {
			if tab := m.Win.GroupActiveTab(id); tab != nil && m.isEditorTabTitle(tab.Title) {
				m.focusMainGroup(id)
				break
			}
		}
	}
	m.setSessionDeckFocused(false)
	m.setTermDockFocused(false)
	m.FocusStack.Clear()
}

func (m *App) openGitRepositories() tea.Cmd {
	return m.openGitRepositoryActions(m.git.panel.Snapshot().RepositoryRoot)
}

func (m *App) selectGitRepository(root string) tea.Cmd {
	return m.selectGitWorktree(root, false)
}

// closeGitReview closes one review tab and returns to the tab it came from.
func (m *App) closeGitReview(id window.TabID) {
	m.removeGitReview(id, true)
}

// frameRightCol is the number of reserved blank columns at the right edge.
// Legacy value: 0. The viewmodel subtracts it from the content width.
func (m *App) frameRightCol() int { return m.frameInsets().Right }

func (m *App) executeSlashCommand(cmd string) tea.Cmd {
	return m.executeSlashCommandWithRefs(cmd, nil)
}

func (m *App) syncAgentStatusEvent(evt AgentEventMsg) {
	if m.ws == nil {
		return
	}
	m.ws.ApplyAgentStatusEvent(agentstate.Event{
		Type: evt.Type, Data: evt.Data, AgentID: evt.AgentID,
	})
}

// tabBarRailCol is the screen column where the strip's first label (and so its
// underline and hit area) begins: the content column plus the separator column
// the main bar leaves beside the navigation rail. The baseline sits one column
// left of it, on the rail itself. Hit testing and tests share this one owner
// instead of re-deriving the arithmetic.
func (m *App) tabBarRailCol() int {
	if m.panes.layout != nil {
		if r, ok := m.screenRectOf(m.panes.tabs.ID()); ok {
			return r.X + shelltabs.RailInset
		}
	}
	return m.computeLayout().SidebarW + shelltabs.RailInset
}

func (m *App) tabBarHitTest(screenX int) (tabIndex int, closeHit bool) {
	if !m.tabBarVisible() || m.panes.tabs == nil {
		return -1, false
	}
	m.syncTabBarHost()
	i, closeHit := m.panes.tabs.HitTest(m.tabBarLocalX(screenX))
	tabs := m.Win.GroupTabs(m.Win.ActiveGroup())
	if i < 0 || i >= len(tabs) {
		return -1, false
	}
	return m.Win.IndexOf(tabs[i].ID), closeHit
}

// renderShellToSurface re-derives the single hit/focus/paint geometry, then
// paints only Host-owned source damage into the retained shell grid. Changed
// geometry or mounted identity clears the full grid, including vacated cells.
func (m *App) renderShellToSurface() {
	m.prepareShellSurface()
	m.paintShellSurface()
}

// configureChatScreen binds the active tab's chat pane to the already-final
// chat rect outside a frame, the same way a frame configures it.
func (m *App) configureChatScreen() {
	m.bindMainPaneFocus()
	if tab := m.Win.ActiveTab(); tab != nil {
		m.configurePaneChat(m.AgentView.ActiveID(), m.panes.layout.view(tab), m.chat.rect)
	}
}

// contextualHelpView returns flattened status help for tests.
func (m *App) contextualHelpView() string {
	prefix, segs := m.contextualHelpSegments()
	h := ui.NewHint("test-hint", m.actionRegistry, nil)
	h.SetPrefix(prefix)
	h.SetSegments(segs)
	return h.PlainText()
}

// tabBarLocalX converts a raw screen X into the tab bar screen's
// slot-local X. The slot spans the whole content column; the shelltabs
// screen translates through its tabs bounds internally.
func (m *App) tabBarLocalX(screenX int) int {
	if m.panes.layout != nil {
		if r, ok := m.screenRectOf(m.panes.tabs.ID()); ok {
			return screenX - r.X
		}
	}
	x := screenX - m.computeLayout().SidebarW
	if x < 0 {
		return 0
	}
	return x
}

// captureShell exposes only the Bubble Tea lifecycle to visual fixtures.
// Embedding *App itself generates wrappers for every App method twice per
// fixture. Each fixture supplies its own Update and uses App explicitly.
type captureShell struct{ App *App }

// Init reads the font of a real terminal first, as the shell does. A capture
// without the icons that the terminal has does not show the product.
func (s captureShell) Init() tea.Cmd {
	if term.IsTerminal(int(os.Stdout.Fd())) {
		fileicons.Warm()
		s.App.ApplyThemePreset(themePresetFromSettings(s.App.ws.LoadAppSettings()))
	}
	return s.App.Init()
}

func (s captureShell) View() tea.View { return s.App.View() }

type quitOnF9 struct{ captureShell }

func (v *quitOnF9) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := msg.(tea.KeyPressMsg); ok && key.Code == tea.KeyF9 {
		return v, tea.Quit
	}
	_, cmd := v.App.Update(msg)
	return v, cmd
}

// mainScreenRect converts a rect in the focused group's coordinates to the
// screen.
func (m *App) mainScreenRect(r ui.Rect) ui.Rect {
	if g := m.panes.layout.groups[m.Win.ActiveGroup()]; g != nil {
		return g.screen(r)
	}
	return r
}
