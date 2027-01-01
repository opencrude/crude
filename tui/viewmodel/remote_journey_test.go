package viewmodel

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/agent/collaboration"
	"crude/agent/prompthistory"
	"crude/agent/provider"
	"crude/agent/session"
	"crude/core"
	"crude/core/coreclient"
	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/core/shellport/remote"
	"crude/internal/clientstate"
	"crude/internal/providersim"
	questionscreen "crude/tui/screens/question"
	"crude/types/setting"
	"crude/workspace"
)

type remoteJourneySink struct{ messages chan any }

func (s remoteJourneySink) Send(msg any) { s.messages <- msg }

type remoteJourneyShell struct {
	app  *App
	fifo chan any
}

// Each shell has a real remote port and a private FIFO. Only Update installs
// subscription batches; neither the fixture nor the provider fabricates nodes.
func newRemoteJourneyShell(t *testing.T, runtime *core.Runtime, root string) remoteJourneyShell {
	t.Helper()
	return newRemoteJourneyShellWithEntry(t, runtime, root, coreprotocol.EntryIntent{})
}

func newRemoteJourneyShellWithEntry(t *testing.T, runtime *core.Runtime, root string, entry coreprotocol.EntryIntent) remoteJourneyShell {
	t.Helper()
	serverContext, stopServers := context.WithCancel(context.Background())
	var servers sync.WaitGroup
	var serversMu sync.Mutex
	serversClosing := false
	// Test.Context is cancelled before Cleanup. Keep the core carrier alive
	// through the shell's real graceful close, then cancel and join leftovers.
	t.Cleanup(func() {
		serversMu.Lock()
		serversClosing = true
		stopServers()
		serversMu.Unlock()
		servers.Wait()
	})
	dial := func(ctx context.Context, id string) (*coreclient.Client, error) {
		serversMu.Lock()
		if serversClosing {
			serversMu.Unlock()
			return nil, context.Canceled
		}
		server, client := net.Pipe()
		servers.Go(func() { ; _ = core.ServeConnection(serverContext, runtime, server) })
		serversMu.Unlock()
		return coreclient.Dial(ctx, coreclient.SingleCarrier(client), id)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	port, err := remote.Attach(ctx, remote.Options{Root: root, Dial: dial, Entry: entry})
	if err != nil {
		t.Fatal(err)
	}
	app := NewApp(port, nil)
	app.SetPromptHistory(prompthistory.New())
	fifo := make(chan any, 1024)
	registerLiveTestFIFO(t, app, fifo)
	app.eventBus.SetSink(remoteJourneySink{fifo})
	port.StartReplica()
	app.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	t.Cleanup(func() {
		app.StopAsyncIO()
		if err := app.CloseWorkspaceAttachment(); err != nil {
			t.Error(err)
		}
	})
	return remoteJourneyShell{app, fifo}
}

func remoteJourneyUntil(t *testing.T, shells []remoteJourneyShell, condition func() bool) {
	t.Helper()
	remoteJourneyUntilWithin(t, shells, 8*time.Second, condition)
}

func remoteJourneyUntilWithin(t *testing.T, shells []remoteJourneyShell, timeout time.Duration, condition func() bool) {
	t.Helper()
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		for _, shell := range shells {
			for draining := true; draining; {
				select {
				case msg := <-shell.fifo:
					if batch, ok := msg.(tea.BatchMsg); ok { // the program runs its commands
						runAppCommand(t, shell.app, tea.Batch(batch...))
						continue
					}
					_, cmd := shell.app.Update(msg)
					runAppCommand(t, shell.app, cmd)
				default:
					draining = false
				}
			}
		}
		if condition() {
			return
		}
		select {
		case <-deadline.C:
			for _, shell := range shells {
				t.Logf("active=%s draft=%q pending=%d", shell.app.AgentView.ActiveID(), shell.app.composer.input.Value(), len(shell.app.composer.admissions))
				for _, node := range shell.app.ws.AgentMgr().AllNodes() {
					t.Logf("node=%s phase=%+v status=%s", node.ID, shell.app.ws.AgentActivity(node.ID), node.State.Status)
					for _, message := range node.State.Messages.Messages() {
						text := message.Content
						if len(text) > 500 {
							text = text[:500] + " (remaining content omitted)"
						}
						t.Logf("message id=%s role=%s pending=%v content=%q", message.InternalID, message.Role, message.PendingSteering, text)
					}
				}
				t.Logf("paint=%s", ansi.Strip(shell.app.View().RenderContent()))
			}
			t.Fatal("remote App journey did not reach its user-visible state")
		case <-tick.C:
		}
	}
}

var remoteJourneyAmbientHome = os.Getenv("HOME")

func remoteJourneyRuntime(t *testing.T, endpoint string, configure ...func(*workspace.Workspace)) *core.Runtime {
	return remoteJourneyRuntimeConfig(t, endpoint, nil, configure...)
}

func remoteJourneyRuntimeConfig(t *testing.T, endpoint string, configureConfig func(*session.Config), configure ...func(*workspace.Workspace)) *core.Runtime {
	t.Helper()
	home := os.Getenv("HOME")
	if home == "" || home == remoteJourneyAmbientHome {
		home = t.TempDir()
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	runtime, err := core.New(func(root string) (*workspace.Workspace, error) {
		if info, err := os.Stat(root); err != nil || !info.IsDir() {
			return nil, fmt.Errorf("invalid destination %s", root)
		}
		ws := workspace.NewWorkspace(root, "test-model", "tester", setting.Settings{}, nil)
		ws.SetAppDefaults(setting.App{
			UI:           setting.UI{ChatView: setting.ChatViewFull}, // the compact view has tests of its own
			LocalHistory: setting.LocalHistory{Enabled: "off"}, Memory: setting.Memory{AutoRecall: "off", AutoExtract: "off", Consolidation: "off"},
		})
		agents := session.DefaultAgentsConfig()
		off := false
		profile := agents.Profiles["default"]
		profile.MultiAgent = &off
		profile.Categories["default"] = session.CategoryConfig{AccountID: "test", Model: "test-model", ModelSupportsTools: true, ModelContextWindow: 200_000}
		profile.Categories[session.CategoryErrand] = session.CategoryConfig{AccountID: "test", Model: "test-model", ModelContextWindow: 200_000, ModelMaxOutput: 2_048}
		agents.Profiles["default"] = profile
		for _, apply := range configure {
			apply(ws)
		}
		cfg := &session.Config{Agents: agents, Memory: setting.Memory{AutoRecall: "off", AutoExtract: "off", Consolidation: "off"}, Accounts: map[string]provider.Account{"test": {ID: "test", ProviderID: "openai", APIKey: "test", Connection: provider.Template{Name: "test", ProviderURL: endpoint, APIStandard: "openai", AuthType: provider.AuthProtocol}}}}
		if configureConfig != nil {
			configureConfig(cfg)
		}
		ws.SetBackendConfig(cfg, home)
		return ws, nil
	}, filepath.Join(t.TempDir(), "receipts.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := runtime.SetPromptHistory(prompthistory.New(), filepath.Join(home, "history.json")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := runtime.Close(); err != nil {
			t.Error(err)
		}
	})
	return runtime
}

func remoteJourneyCreate(t *testing.T, shell remoteJourneyShell) string {
	t.Helper()
	cmd := shell.app.launcherNewSession()
	if cmd == nil {
		t.Fatal("launcher did not schedule remote session creation")
	}
	msg := cmd().(remoteSessionReadyMsg)
	if msg.result == nil || msg.result.Error != "" {
		t.Fatalf("create: %+v", msg.result)
	}
	// Deliberately apply the receipt before reading the replica FIFO.
	if shell.app.ws.AgentMgr().Node(msg.result.OrchID) != nil {
		t.Fatal("command installed inventory outside Update")
	}
	shell.app.Update(msg)
	if _, ok := shell.app.agents.pendingOrchestrators[msg.result.OrchID]; !ok {
		t.Fatal("early acknowledgement was not retained")
	}
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return shell.app.AgentView.ActiveID() == msg.result.OrchID })
	assertAgentIsPaintedView(t, shell.app, msg.result.OrchID)
	return msg.result.OrchID
}

func TestRemoteAppJourneySharedStreamPrivateDraftsAndDetach(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var calls atomic.Int32
	gate := providersim.NewGate()
	server := providersim.New(t)
	server.Respond(func(providersim.Request) providersim.Turn {
		calls.Add(1)
		return providersim.Turn{}.WithTextDeltas("shared prefix ", "retained answer").WithoutUsage().WithGateAfter(chatFirstTextEvents, gate)
	})
	runtime := remoteJourneyRuntime(t, server.BaseURL(providersim.Chat))
	root := t.TempDir()
	one := newRemoteJourneyShell(t, runtime, root)
	id := remoteJourneyCreate(t, one)
	two := newRemoteJourneyShell(t, runtime, root)
	remoteJourneyUntil(t, []remoteJourneyShell{one, two}, func() bool { return two.app.AgentView.ActiveID() == id })
	assertAgentIsPaintedView(t, two.app, id)
	store, err := clientstate.Open(filepath.Join(t.TempDir(), "drafts.db"))
	if err != nil {
		t.Fatal(err)
	}
	// Store closes after both App teardown barriers (registered below).
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	for i, shell := range []remoteJourneyShell{one, two} {
		attachment, err := store.Acquire(t.Context(), fmt.Sprintf("shell-%d", i), clientstate.AcquireOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if err := shell.app.ConfigureComposerDrafts(store, attachment, shell.app.ws.(shellport.Connection).WorkspaceID()); err != nil {
			t.Fatal(err)
		}
		runAppCommand(t, shell.app, shell.app.hydrateComposerDraftCmd())
		shell.app.composer.input.SetInput(fmt.Sprintf("private draft %d", i))
		shell.app.flushComposerDraft()
		if shell.app.composer.draftErr != nil {
			t.Fatal(shell.app.composer.draftErr)
		}
		t.Cleanup(func() { shell.app.StopAsyncIO(); shell.app.composer.draftClient = nil })
	}
	if one.app.ActiveSession.SessionID != two.app.ActiveSession.SessionID {
		t.Fatal("same root has different sessions")
	}
	one.app.composer.input.SetInput("say retained answer")
	one.app.setFocusInput()
	_, cmd := one.app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, one.app, cmd)
	remoteJourneyUntil(t, []remoteJourneyShell{one, two}, func() bool {
		return strings.Contains(ansi.Strip(two.app.View().RenderContent()), "shared prefix") && strings.Contains(ansi.Strip(one.app.View().RenderContent()), "shared prefix")
	})
	if two.app.composer.input.Value() != "private draft 1" {
		t.Fatal("submission consumed the peer draft")
	}
	if err := one.app.CloseWorkspaceAttachment(); err != nil {
		t.Fatal(err)
	}
	gate.Release()
	remoteJourneyUntil(t, []remoteJourneyShell{two}, func() bool { return strings.Contains(ansi.Strip(two.app.View().RenderContent()), "retained answer") })
	if calls.Load() != 1 {
		t.Fatalf("provider executed %d requests, want exactly one", calls.Load())
	}
	for i, shell := range []remoteJourneyShell{one, two} {
		c := shell.app.composer.draftClient
		record, err := store.Load(c.attachment.ClientID, c.attachment.Epoch, clientstate.Key{ClientID: c.attachment.ClientID, WorkspaceID: c.workspaceID, SessionID: shell.app.ActiveSession.SessionID})
		if err != nil {
			t.Fatal(err)
		}
		if i == 1 && record.Draft.Text != "private draft 1" {
			t.Fatalf("peer persisted draft: %+v", record)
		}
	}
}

func TestRemoteAppThinkingScrollbarAfterOpeningWarmInventory(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	server := providersim.New(t, providersim.WithChatGateway("test-model", providersim.DeepSeek))
	gate := providersim.NewGate()
	const tail = "Last evidence from the live response"
	trace := strings.Repeat("**Reading evidence** `file.go` and بررسی the result.\n\n", 48) + tail
	server.Script(providersim.Text("Settled after opening").WithReasoning(trace, "", "").WithGateAfter(2, gate))
	runtime := remoteJourneyRuntime(t, server.BaseURL(providersim.Chat))
	root := t.TempDir()
	owner := newRemoteJourneyShell(t, runtime, root)
	id := remoteJourneyCreate(t, owner)
	defer gate.Release()
	owner.app.composer.input.SetInput("Inspect the reasoning presentation")
	owner.app.setFocusInput()
	_, cmd := owner.app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, owner.app, cmd)
	remoteJourneyUntil(t, []remoteJourneyShell{owner}, func() bool {
		state := owner.app.ws.AgentMgr().Node(id).State
		thought, active := state.Messages.ActiveThinking()
		return active && strings.Contains(thought.Content, tail)
	})

	// The attach receipt already carries the agent. Do not drain subscriber
	// messages before the user opens it: this is the order that lost gutters.
	reader := newRemoteJourneyShell(t, runtime, root)
	app := reader.app
	if app.ws.AgentMgr().Node(id) == nil || app.subPaneProjections.Existing(id) != nil {
		t.Fatal("warm attach must expose inventory before installing its conversation projection")
	}
	app.restoreAgent(id)
	if app.activeAgentTabID() != id || app.subPaneProjections.Existing(id) != nil {
		t.Fatal("the reader did not open the agent before the first publication")
	}
	remoteJourneyUntil(t, []remoteJourneyShell{reader}, func() bool {
		app.paintShellFrame()
		return strings.Contains(chatAreaText(app), tail)
	})
	paneID := app.thinkingPaneID(app.ws.AgentMgr().Node(id).State)
	if paneID == "" {
		t.Fatal("the live thought is not in a pane")
	}
	main := app.chat.screen.ScrollModel()
	trackX := app.chat.rect.X + app.chat.rect.W - app.computeContentLayout().PadLR - 2
	if main.MaxOffset() > 0 {
		trackX--
	}
	for y, row := range app.chat.screen.ViewportPaneLineMap() {
		if row.PaneID == paneID && row.LineIdx >= 0 {
			c := app.mainSurf.Buffer().Get(trackX, app.chat.rect.Y+y).Char
			if c == '┃' || c == '█' {
				return
			}
		}
	}
	t.Fatal("the live thought is painted, but its scrollbar thumb is missing after warm attach")
}

func TestRemoteAppJourneyPeerRootFocusAndWorkspaceSwitch(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	runtime := remoteJourneyRuntime(t, "http://127.0.0.1:1")
	root := t.TempDir()
	one, two := newRemoteJourneyShell(t, runtime, root), newRemoteJourneyShell(t, runtime, root)
	configureComposerDraftTest(t, one.app)
	remoteJourneyUntil(t, []remoteJourneyShell{one, two}, func() bool { return len(one.fifo) == 0 && len(two.fifo) == 0 })
	path := filepath.Join(root, "notes.txt")
	if err := os.WriteFile(path, []byte("editor must retain focus"), 0600); err != nil {
		t.Fatal(err)
	}
	cmd, err := two.app.openEditorTab(path)
	if err != nil {
		t.Fatal(err)
	}
	runAppCommand(t, two.app, cmd)
	// Connected opens are scheduled through Update's editor queue. Complete the
	// real asynchronous open before measuring whether a later peer root steals it.
	runAppCommand(t, two.app, two.app.drainLiveEditorCommands())
	if two.app.EditorState.Tabs[path] == nil {
		t.Fatal("asynchronous editor open did not complete")
	}
	two.app.setFocusEditor()
	before := two.app.focusTarget()
	id := remoteJourneyCreate(t, one)
	remoteJourneyUntil(t, []remoteJourneyShell{one, two}, func() bool { return two.app.ws.AgentMgr().Node(id) != nil })
	assertEditorStillPainted(t, two.app, path)
	if two.app.focusTarget() != before {
		t.Fatal("peer-created root stole editor focus")
	}
	old := one.app.ws
	runAppCommand(t, one.app, confirmWorkspaceSwitchTest(t, one.app, filepath.Join(t.TempDir(), "missing")))
	if one.app.ws != old {
		t.Fatal("failed destination replaced old attachment")
	}
	// Dismiss the operational failure before the next explicit action.
	one.app.closeWorkspaceBoundOverlays()
	next := t.TempDir()
	preparedSwitch := confirmWorkspaceSwitchTest(t, one.app, next)
	result := preparedSwitch().(remoteWorkspaceReadyMsg)
	one.app.composer.input.SetInput("asynchronous newer draft")
	_, closePrepared := one.app.Update(result)
	runAppCommand(t, one.app, closePrepared)
	if one.app.ws != old || one.app.composer.input.Value() != "asynchronous newer draft" {
		t.Fatal("late attach consumed newer draft")
	}
	one.app.closeWorkspaceBoundOverlays()
	runAppCommand(t, one.app, confirmWorkspaceSwitchTest(t, one.app, next))
	if one.app.ws == old || one.app.ws.RootPath() != next {
		t.Fatal("switch did not attach destination")
	}
	if two.app.ws.RootPath() != root || two.app.ws.AgentMgr().Node(id) == nil {
		t.Fatal("switch destroyed peer workspace/root")
	}
	assertEditorStillPainted(t, two.app, path)
	runAppCommand(t, one.app, confirmWorkspaceSwitchTest(t, one.app, root))
	remoteJourneyUntil(t, []remoteJourneyShell{one, two}, func() bool { return one.app.AgentView.ActiveID() == id })
	assertAgentIsPaintedView(t, one.app, id)
}

func TestRemoteYoloFromDeckResumesPendingToolOnce(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	server := providersim.New(t)
	var calls atomic.Int32
	server.Respond(func(r providersim.Request) providersim.Turn {
		if calls.Add(1) == 1 {
			return simulatedCalls(providersim.ToolCall{ID: "waiting-command", Name: "execute_command", Arguments: `{"command":"bash check.sh"}`})
		}
		return simulatedAnswer("COMMAND CONTINUED")
	})
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "check.sh"), []byte("echo approved >> run-count.txt\n"), 0600); err != nil {
		t.Fatal(err)
	}
	runtime := remoteJourneyRuntime(t, server.BaseURL(providersim.Chat))
	one := newRemoteJourneyShell(t, runtime, root)
	id := remoteJourneyCreate(t, one)
	two := newRemoteJourneyShell(t, runtime, root)
	both := []remoteJourneyShell{one, two}
	remoteJourneyUntil(t, both, func() bool { return two.app.AgentView.ActiveID() == id })
	app := one.app
	app.setFocusInput()
	app.composer.input.SetInput("Run the test command once")
	questionDockSend(t, app, tea.KeyPressMsg{Code: tea.KeyEnter})
	remoteJourneyUntil(t, both, func() bool { return len(app.agents.prompts) == 1 && len(two.app.agents.prompts) == 1 })
	app.setFocusInput()
	app.composer.input.SetInput("/yolo")
	questionDockSend(t, app, tea.KeyPressMsg{Code: tea.KeyEnter})
	deck := app.activeSessionDeck()
	if deck.deck.Active() == nil || deck.deck.Active().ID != sessionDecisionPanelID || !strings.Contains(shellText(app), "Enable Full Access for all chats?") {
		t.Fatalf("/yolo did not show its decision: %s", paneJourneyText(app, app.sessions.deckRect))
	}
	questionDockClickText(t, app, app.sessions.deckRect, "Confirmation")
	if !strings.Contains(paneJourneyText(app, app.sessions.deckRect), "Allow this command?") {
		t.Fatal("could not inspect the original command")
	}
	questionDockClickText(t, app, app.sessions.deckRect, "YOLO")
	if !strings.Contains(paneJourneyText(app, app.sessions.deckRect), "Enable Full Access for all chats?") || !app.sessionDecisionPending() {
		t.Fatal("wrong body or lost pending permission")
	}
	path := filepath.Join(root, "run-count.txt")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("navigation ran the command")
	}
	questionDockSend(t, app, tea.KeyPressMsg{Code: 'y', Text: "y"})
	remoteJourneyUntil(t, both, func() bool {
		return app.ws.YoloForAgent(id) && two.app.ws.YoloForAgent(id) && len(app.agents.prompts) == 0 && len(two.app.agents.prompts) == 0 && strings.Contains(ansi.Strip(app.View().RenderContent()), "COMMAND CONTINUED")
	})
	data, err := os.ReadFile(path)
	if err != nil || strings.TrimSpace(string(data)) != "approved" || calls.Load() != 2 {
		t.Fatalf("expected one execution and continuation: %q, err=%v, requests=%d", data, err, calls.Load())
	}
}

func TestRemoteYoloWaitsForCoreAndReachesBothShells(t *testing.T) {
	runtime := remoteJourneyRuntime(t, "http://127.0.0.1:1")
	root := t.TempDir()
	one, two := newRemoteJourneyShell(t, runtime, root), newRemoteJourneyShell(t, runtime, root)
	shells := []remoteJourneyShell{one, two}
	id := remoteJourneyCreate(t, one)
	remoteJourneyUntil(t, shells, func() bool { return two.app.ws.AgentMgr().Node(id) != nil })
	for _, enabled := range []bool{true, false} {
		if !one.app.ws.SetYoloForAgent(id, enabled) {
			t.Fatal("could not submit policy change")
		}
		if one.app.ws.YoloForAgent(id) == enabled {
			t.Fatal("queued request changed policy before core confirmation")
		}
		remoteJourneyUntil(t, shells, func() bool { return one.app.ws.YoloForAgent(id) == enabled && two.app.ws.YoloForAgent(id) == enabled })
	}
}

func TestRemoteWorkspaceErrandIsEnsuredAndKeptOutOfAgentList(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	runtime := remoteJourneyRuntime(t, "http://127.0.0.1:1")
	shell := newRemoteJourneyShell(t, runtime, t.TempDir())
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return len(shell.fifo) == 0 })

	shell.app.requestWorkspaceErrandEnsure()
	shell.app.errand.ensureEarliest = time.Now().Add(-time.Millisecond)
	shell.app.LastInteractionTime = time.Now().Add(-shellQuietPeriod - time.Second)
	cmd := shell.app.workspaceErrandTick(time.Now())
	if cmd == nil {
		t.Fatal("the workspace Errand was not due after the shell became quiet")
	}
	runAppCommand(t, shell.app, cmd)
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return shell.app.workspaceErrandAgent() != "" })
	id := shell.app.workspaceErrandAgent()
	if !shell.app.AgentView.IsHidden(id) {
		t.Fatal("the workspace Errand took the user's tab")
	}
	requireErrandAbsentFromAgentList(t, shell.app)
	if shell.app.agentStatus(id) != "idle" {
		t.Fatal("ensuring Errand unexpectedly started work")
	}
	if again := shell.app.workspaceErrandTick(time.Now()); again != nil {
		t.Fatal("a second tick created or resumed the workspace Errand again")
	}
}

func TestRemoteAppJourneyQuestionResolvedFromPeerOnce(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var calls atomic.Int32
	server := providersim.New(t)
	server.Respond(func(request providersim.Request) providersim.Turn {
		calls.Add(1)
		for _, message := range request.Messages {
			if message.Role == "tool" {
				return simulatedAnswer("PEER DECISION ACCEPTED")
			}
		}
		return simulatedCalls(providersim.ToolCall{ID: "fixture-question", Name: "question", Arguments: `{"questions":[{"header":"Choice","question":"Choose a fixture answer","options":["Yes","No"]}]}`})
	})
	runtime := remoteJourneyRuntime(t, server.BaseURL(providersim.Chat))
	root := t.TempDir()
	one := newRemoteJourneyShell(t, runtime, root)
	id := remoteJourneyCreate(t, one)
	two := newRemoteJourneyShell(t, runtime, root)
	remoteJourneyUntil(t, []remoteJourneyShell{one, two}, func() bool { return two.app.AgentView.ActiveID() == id })
	one.app.composer.input.SetInput("Ask a fixture question")
	one.app.setFocusInput()
	_, cmd := one.app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, one.app, cmd)
	remoteJourneyUntil(t, []remoteJourneyShell{one, two}, func() bool { return len(one.app.agents.prompts) == 1 && len(two.app.agents.prompts) == 1 })
	left, right := one.app.agents.prompts[0].request, two.app.agents.prompts[0].request
	if left.blockID == "" || left.blockID != right.blockID || left.agentID != right.agentID {
		t.Fatal("clients received different pending blocks")
	}
	_, answerCmd := two.app.Update(questionscreen.ResultMsg{Target: two.app.agents.prompts[0].question, Result: questionscreen.Result{Answers: map[string]string{"Choice": "Yes"}, Questions: map[string]string{"Choice": "Choose a fixture answer"}}})
	runAppCommand(t, two.app, answerCmd)
	remoteJourneyUntil(t, []remoteJourneyShell{one, two}, func() bool {
		return len(one.app.agents.prompts) == 0 && len(two.app.agents.prompts) == 0 && strings.Contains(ansi.Strip(one.app.View().RenderContent()), "PEER DECISION ACCEPTED") && strings.Contains(ansi.Strip(two.app.View().RenderContent()), "PEER DECISION ACCEPTED")
	})
	// The answer can come before the turn of the question ends, or start the next.
	if got := calls.Load(); got < 2 || got > 3 {
		t.Fatalf("the answer started work more than once: %d requests", got)
	}
}

func TestRemoteApprovalStopDoesNotWakeOnPendingResults(t *testing.T) {
	server := providersim.New(t)
	server.Respond(func(r providersim.Request) providersim.Turn {
		if r.Index == 1 {
			return simulatedCalls(providersim.ToolCall{ID: "remove", Name: "execute_command", Arguments: `{"command":"rm -rf blocked-stop-folder"}`})
		}
		return simulatedAnswer("FOLLOW-UP RECEIVED")
	})
	var board *collaboration.Store
	runtime := remoteJourneyRuntime(t, server.BaseURL(providersim.Chat), func(w *workspace.Workspace) {
		board = w.Collaboration
	})
	root := t.TempDir()
	one := newRemoteJourneyShell(t, runtime, root)
	id := remoteJourneyCreate(t, one)
	two := newRemoteJourneyShell(t, runtime, root)
	shells := []remoteJourneyShell{one, two}
	remoteJourneyUntil(t, shells, func() bool { return two.app.AgentView.ActiveID() == id })
	send := func(text string) {
		one.app.setFocusInput()
		one.app.composer.input.SetInput(text)
		_, cmd := one.app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		runAppCommand(t, one.app, cmd)
	}
	send("Remove the folder")
	remoteJourneyUntil(t, shells, func() bool { return len(one.app.agents.prompts) == 1 && len(two.app.agents.prompts) == 1 })
	generation := one.app.ws.AgentMgr().Node(id).State.TurnIdentity.Generation
	for _, key := range []string{"test", "capture"} {
		if _, err := board.Publish(t.Context(), collaboration.PublishRequest{
			SenderID: id, RecipientIDs: []string{id}, IdempotencyKey: key,
			Origin: collaboration.OriginRuntime, Kind: collaboration.EventCommandOutcome, Body: key + " completed",
		}); err != nil {
			t.Fatal(err)
		}
	}
	if !two.app.cancelAgentTurn(id) {
		t.Fatal("second shell could not stop the request")
	}
	remoteJourneyUntil(t, shells, func() bool {
		for _, shell := range shells {
			state := shell.app.ws.AgentMgr().Node(id).State
			results, stops := 0, 0
			for _, m := range state.Messages.Messages() {
				if m.Collaboration != nil {
					switch collaboration.EventKind(m.Collaboration.Kind) {
					case collaboration.EventCommandOutcome:
						results++
					case collaboration.EventLifecycleControl:
						stops++
					}
				}
			}
			if results != 2 || stops != 1 || state.IsActive() || state.Cancelling || len(shell.app.agents.prompts) != 0 {
				return false
			}
			if state.TurnIdentity.Generation != generation {
				t.Fatal("queued results started another turn")
			}
		}
		return true
	})
	if len(server.Requests()) != 1 {
		t.Fatal("Stop sent another provider request")
	}
	send("Now continue")
	remoteJourneyUntil(t, shells, func() bool {
		return strings.Contains(ansi.Strip(two.app.View().RenderContent()), "FOLLOW-UP RECEIVED")
	})
	if len(server.Requests()) != 2 {
		t.Fatal("follow-up was replayed")
	}
}

func TestRemoteAppJourneyPeerStopRetainsAcceptedContent(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var calls atomic.Int32
	gate := providersim.NewGate()
	server := providersim.New(t)
	server.Respond(func(providersim.Request) providersim.Turn {
		calls.Add(1)
		return simulatedAnswer("ACCEPTED BEFORE PEER STOP").WithGateAfter(chatFirstTextEvents, gate)
	})
	runtime := remoteJourneyRuntime(t, server.BaseURL(providersim.Chat))
	root := t.TempDir()
	one := newRemoteJourneyShell(t, runtime, root)
	id := remoteJourneyCreate(t, one)
	two := newRemoteJourneyShell(t, runtime, root)
	remoteJourneyUntil(t, []remoteJourneyShell{one, two}, func() bool { return two.app.AgentView.ActiveID() == id })
	one.app.composer.input.SetInput("Wait for peer stop")
	one.app.setFocusInput()
	_, cmd := one.app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, one.app, cmd)
	remoteJourneyUntil(t, []remoteJourneyShell{one, two}, func() bool {
		return strings.Contains(ansi.Strip(two.app.View().RenderContent()), "ACCEPTED BEFORE PEER STOP")
	})
	two.app.cancelAgentTurn(id)
	remoteJourneyUntil(t, []remoteJourneyShell{one, two}, func() bool {
		return !one.app.ws.AgentTurnActive(id) && !two.app.ws.AgentTurnActive(id) && strings.Contains(ansi.Strip(one.app.View().RenderContent()), "Stopped") && strings.Contains(ansi.Strip(two.app.View().RenderContent()), "Stopped")
	})
	if !strings.Contains(ansi.Strip(one.app.View().RenderContent()), "ACCEPTED BEFORE PEER STOP") || calls.Load() != 1 {
		t.Fatal("stop lost accepted output or repeated provider execution")
	}
	one.app.composer.input.SetInput("new draft must survive refused steering")
	runAppCommand(t, one.app, one.app.submitSteering(id, one.app.composer.input.Value(), nil))
	if one.app.composer.input.Value() != "new draft must survive refused steering" || calls.Load() != 1 {
		t.Fatal("refused steering consumed the draft or started another provider request")
	}
}
