package viewmodel

import (
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/agent/provider"
	"crude/agent/turnloop"
	"crude/internal/providersim"
	"crude/tui/screens/confirmation"
	"crude/tui/ui"
	"crude/types/conversation"
	"crude/workspace"
	"crude/workspace/agentstate"
	"crude/workspace/subpane"
)

type promptFixtureSender struct{ done chan string }

func (s promptFixtureSender) SendAgentEvent(kind string, data any) {
	if kind == "done" || kind == "error" {
		select {
		case s.done <- fmt.Sprintf("%s: %v", kind, data):
		default:
		}
	}
}

func (s promptFixtureSender) SendAgentEventWithID(kind string, data any, _ string) {
	s.SendAgentEvent(kind, data)
}

func newBackendPromptFamilyApp(t *testing.T) (*App, string, string, map[string]chan conversation.BlockResponse) {
	t.Helper()
	app, ws := newRealShellApp(t)
	t.Cleanup(ws.Close)
	wsOf(app).SessionsByID = make(map[string]*workspace.Session)
	wsOf(app).SessionsByAgent = make(map[string]*workspace.Session)
	t.Cleanup(wsOf(app).CloseAllSessions)
	channels := make(map[string]chan conversation.BlockResponse)
	var roots []string
	for _, label := range []string{"Alpha", "Beta"} {
		cfg := testAccountConfig()
		cfg.Agents.Enabled = true
		profile := cfg.Agents.Profiles[cfg.Agents.ActiveProfile]
		enabled := true
		profile.MultiAgent = &enabled
		cfg.Agents.Profiles[cfg.Agents.ActiveProfile] = profile
		var requests atomic.Int32
		server := providersim.New(t)
		server.Respond(func(request providersim.Request) providersim.Turn {
			if requests.Add(1) == 1 {
				// Invalid launch arguments initialize the real delegation owner
				// through tool dispatch, but start no child or external request.
				return simulatedTool("fixture", "agent_start", map[string]string{"description": "fixture", "category": "invalid-fixture"})
			}
			return simulatedAnswer("Ready")
		})
		account := cfg.Accounts["test"]
		template := account.Connection
		template.ProviderURL = server.BaseURL(providersim.Chat)
		account.Connection = template
		cfg.Accounts["test"] = account
		sess, err := wsOf(app).CreateSession(cfg, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		backend := app.ws.BackendSession(sess.SessionID)
		sender := promptFixtureSender{done: make(chan string, 1)}
		orch, err := wsOf(app).StartOrchestrator(sess.SessionID, sender)
		if err != nil {
			t.Fatal(err)
		}
		app.AddOrchestrator(orch.ID)
		app.ws.AgentMgr().Node(orch.ID).Label = label
		roots = append(roots, orch.ID)
		channels[orch.ID] = orch.BlockResolveCh
		if label != "Alpha" {
			continue
		}
		backend.RuntimeProfile().EnsureOverride(orch.ID).MultiAgent = &enabled
		if !orch.SubmitInput(provider.UserInput{Text: "Initialize the isolated permission test."}) {
			t.Fatal("could not initialize test runner")
		}
		terminal := ""
		select {
		case terminal = <-sender.done:
		case <-time.After(10 * time.Second):
			t.Fatal("local test runner initialization did not settle")
		}
		runner := backend.SubAgentRunner()
		if runner == nil {
			t.Fatalf("delegation dispatch did not create the test runner: %s (%d requests)", terminal, requests.Load())
		}
		for _, child := range []struct{ id, parent string }{{"child-a", orch.ID}, {"child-b", orch.ID}, {"nested", "child-a"}} {
			blockCh := make(chan conversation.BlockResponse, 16)
			handle := &turnloop.SubAgentHandle{Spec: turnloop.SubAgentSpec{
				ID: turnloop.AgentID(child.id), ParentID: turnloop.AgentID(child.parent), Name: child.id, Category: turnloop.CatCrafter,
			}, BlockCh: blockCh, Cancel: func() {}}
			if err := runner.Manager().Register(handle); err != nil {
				t.Fatal(err)
			}
			channels[child.id] = blockCh
			pane := app.ws.PaneMgr().Ensure(child.id, subpane.PaneAgent, child.id)
			app.ws.AgentMgr().AddSubAgent(child.id, child.parent, child.id, "Test", "crafter", agentstate.New(child.id, pane.Messages, app.ws.Logger()))
		}
	}
	app.syncAgentWindowTabs()
	app.switchToAgentView(roots[0])
	app.width, app.height = 120, 40
	app.paintShellFrame()
	return app, roots[0], roots[1], channels
}

func TestFamilyTabCloseDeliversDenyToExactChildBackend(t *testing.T) {
	app, alpha, beta, channels := newBackendPromptFamilyApp(t)
	emitTestPermission(app, "child-a", "a-block")
	emitTestPermission(app, "child-b", "b-block")
	first, second := app.agents.prompts[0], app.agents.prompts[1]
	app.paintShellFrame()
	questionDockClickText(t, app, app.sessions.deckRect, "child-b")
	if first.projection.deck.Active().ID != second.panelID() || !app.sessionDeckFocused() {
		t.Fatal("clicking the second request did not focus it")
	}
	app.closeAgentPromptTab(first.panelID())
	select {
	case response := <-channels["child-a"]:
		if response.RequestID != "a-block" || response.Value != "deny" || response.Outcome != conversation.BlockAnswered {
			t.Fatalf("tab X response=%+v", response)
		}
	default:
		t.Fatal("tab X did not deliver denial to the child backend")
	}
	for _, owner := range []string{alpha, beta, "child-b", "nested"} {
		if len(channels[owner]) != 0 {
			t.Fatalf("child denial was delivered to unrelated owner %s", owner)
		}
	}
	app.paintShellFrame()
	app.dispatchKeyPress(tea.KeyPressMsg{Code: tea.KeyTab})
	app.paintShellFrame()
	_, command := app.dispatchKeyPress(tea.KeyPressMsg{Code: 'y', Text: "y"})
	if command == nil {
		t.Fatal("remaining request lost keyboard focus when the tab strip disappeared")
	}
	app.Update(command())
	select {
	case response := <-channels["child-b"]:
		if response.RequestID != "b-block" || response.Value != "allow" {
			t.Fatalf("approve response=%+v", response)
		}
	default:
		t.Fatal("approval did not reach the remaining child backend")
	}
	if len(app.agents.prompts) != 0 || first.projection.deck.IsOpen() {
		t.Fatal("resolved backend requests retained tabs")
	}
}

func newPromptFamilyApp(t testing.TB) *App {
	t.Helper()
	app := newFullTestApp(t)
	app.width, app.height = 120, 40
	app.AddOrchestrator("alpha")
	app.AddOrchestrator("beta")
	alpha := &workspace.Session{SessionID: "alpha-family", AgentID: "alpha"}
	beta := &workspace.Session{SessionID: "beta-family", AgentID: "beta"}
	wsOf(app).SessionsByAgent = map[string]*workspace.Session{"alpha": alpha, "beta": beta}
	for _, child := range []struct{ id, parent string }{{"child-a", "alpha"}, {"child-b", "alpha"}, {"nested", "child-a"}} {
		pane := app.ws.PaneMgr().Ensure(child.id, subpane.PaneAgent, child.id)
		app.ws.AgentMgr().AddSubAgent(child.id, child.parent, child.id, "model", "researcher", agentstate.New(child.id, pane.Messages, app.ws.Logger()))
	}
	app.syncAgentWindowTabs()
	app.switchToAgentView("alpha")
	app.paintShellFrame()
	return app
}

func emitTestPermission(app *App, owner, block string) {
	if app.ws.AgentMgr().Node(owner) == nil {
		for _, node := range app.ws.AgentMgr().AllNodes() {
			if node.Label == owner {
				owner = node.ID
				break
			}
		}
	}
	app.handleAgentEvent(AgentEventMsg{AgentID: owner, Type: "blocking", Data: map[string]string{
		"block_id": block, "operation": "Update", "tool": "apply_patch", "target": owner + ".go",
		"question": "Allow " + owner + " edit?", "reason": "This request belongs to " + owner,
	}})
}

// letPromptAppear advances only prompt presentation in journeys that do not
// run the Bubble Tea clock. Typing regressions drive App.Update itself.
func letPromptAppear(app *App) {
	now := time.Now()
	app.LastInteractionTime = now.Add(-shellQuietPeriod)
	app.tickAgentPrompts(now)
	app.tickSessionDecision()
}

func TestVisiblePermissionKeepsIdleComposerFocus(t *testing.T) {
	app, _, _, channels := newBackendPromptFamilyApp(t)
	app.composer.input.SetInput("draft")
	app.setFocusInput()
	app.LastInteractionTime = time.Now().Add(-2 * shellQuietPeriod)
	app.paintShellFrame()

	emitTestPermission(app, "child-a", "idle-permission")
	app.paintShellFrame()
	if len(app.agents.prompts) != 1 || !app.agents.prompts[0].inline ||
		!strings.Contains(shellText(app), "Allow child-a edit?") {
		t.Fatal("the active family's permission was not shown immediately")
	}
	if app.sessionDeckFocused() || app.focusTarget() != FocusInput {
		t.Fatal("a permission appearing after an input pause stole composer focus")
	}
	for _, r := range "yn" {
		_, cmd := app.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
		runAppCommand(t, app, cmd)
	}
	if got := app.composer.input.Value(); got != "draftyn" {
		t.Fatalf("keys did not remain in the draft: %q", got)
	}
	if len(channels["child-a"]) != 0 || len(app.agents.prompts) != 1 {
		t.Fatal("typing answered the permission without an explicit focus change")
	}
}

func TestVisibleQuestionKeepsIdleComposerFocus(t *testing.T) {
	app, _, _, channels := newBackendPromptFamilyApp(t)
	app.composer.input.SetInput("draft")
	app.setFocusInput()
	app.LastInteractionTime = time.Now().Add(-2 * shellQuietPeriod)
	app.handleAgentEvent(AgentEventMsg{AgentID: "child-a", Type: "blocking", Data: map[string]any{
		"block_id": "idle-question", "operation": "questions", "tool": "question",
		"questions_json": `[{"question":"Continue this work?","options":["Yes","No"]}]`,
	}})
	app.paintShellFrame()
	if len(app.agents.prompts) != 1 || !app.agents.prompts[0].inline ||
		!strings.Contains(shellText(app), "Continue this work?") {
		t.Fatal("the active family's question was not shown immediately")
	}
	if app.sessionDeckFocused() || app.focusTarget() != FocusInput {
		t.Fatal("a question appearing after an input pause stole composer focus")
	}
	for _, r := range "yn" {
		_, cmd := app.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
		runAppCommand(t, app, cmd)
	}
	if got := app.composer.input.Value(); got != "draftyn" || len(channels["child-a"]) != 0 {
		t.Fatalf("typing answered the question or missed the draft: %q", got)
	}
}

func TestPermissionAppearsWhileAnotherDeckHasFocus(t *testing.T) {
	app, _, _, _ := newBackendPromptFamilyApp(t)
	app.openSessionSettings()
	app.paintShellFrame()
	projection := app.activeSessionDeck()
	if projection == nil || !projection.deckFocused || projection.deck.Active().ID != sessionSettingsPanelID {
		t.Fatal("session settings did not take focus")
	}
	focused := projection.deckHost.Focused()
	app.LastInteractionTime = time.Now()

	emitTestPermission(app, "child-a", "settings-permission")
	app.paintShellFrame()
	if len(app.agents.prompts) != 1 || !app.agents.prompts[0].inline || projection.deck.Count() != 2 {
		t.Fatal("permission did not appear in the deck immediately")
	}
	if !projection.deckFocused || projection.deck.Active().ID != sessionSettingsPanelID ||
		projection.deckHost.Focused() != focused {
		t.Fatal("the new permission displaced the focused settings panel")
	}
	var attention bool
	for _, panel := range projection.deck.Panels() {
		if panel.ID == app.agents.prompts[0].panelID() {
			attention = panel.Attention
		}
	}
	if !attention || !strings.Contains(shellText(app), "child-a") {
		t.Fatal("the pending permission was not visible in the deck tabs")
	}
	questionDockClickText(t, app, app.sessions.deckRect, "child-a")
	if projection.deck.Active().ID != app.agents.prompts[0].panelID() {
		t.Fatal("the user could not open the pending permission")
	}
}

func TestEnterOpensPermissionQueuedBehindSettings(t *testing.T) {
	app, _, _, channels := newBackendPromptFamilyApp(t)
	app.openSessionSettings()
	app.paintShellFrame()
	app.LastInteractionTime = time.Now()
	emitTestPermission(app, "child-a", "queued-permission")
	state := app.agents.prompts[0]
	app.setFocusInput()
	app.composer.input.SetInput("draft")
	_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, app, cmd)
	app.paintShellFrame()
	if state.projection.deck.Active().ID != state.panelID() || !app.sessionDeckFocused() {
		t.Fatal("Enter did not open the pending permission")
	}
	if app.composer.input.Value() != "draft" || len(channels["child-a"]) != 0 {
		t.Fatal("opening the pending permission sent the draft or answered it")
	}
}

func TestReturningToSessionDoesNotFocusItsPermission(t *testing.T) {
	app, _, second, left, right := paneOwnershipSessions(t)
	app.focusMainGroup(right)
	app.paintShellFrame()
	emitTestPermission(app, "first", "other-pane-permission")
	app.paintShellFrame()
	if len(app.agents.prompts) != 1 || !app.agents.prompts[0].inline || app.ActiveSession != second {
		t.Fatal("the visible other session did not receive its permission")
	}
	app.focusMainGroup(left)
	app.paintShellFrame()
	if app.sessionDeckFocused() || app.focusTarget() != FocusInput {
		t.Fatal("returning to the session automatically focused its permission")
	}
	app.composer.input.SetInput("draft")
	_, cmd := app.Update(tea.KeyPressMsg{Code: 'n', Text: "n"})
	runAppCommand(t, app, cmd)
	if app.composer.input.Value() != "draftn" || len(app.agents.prompts) != 1 {
		t.Fatal("typing after changing panes answered the permission or missed the draft")
	}
}

func TestAgentPromptsDoNotTakeKeysWhileTheUserTypes(t *testing.T) {
	for _, owner := range []string{"beta", "child-a"} {
		t.Run(owner, func(t *testing.T) {
			app, _, beta, channels := newBackendPromptFamilyApp(t)
			restrictFixture(t, wsOf(app))
			target := owner
			if owner == "beta" {
				target = beta
			}
			app.composer.input.SetInput("")
			app.setFocusInput()
			app.paintShellFrame()
			typeKey := func(r rune) { app.Update(tea.KeyPressMsg{Code: r, Text: string(r)}) }
			typeKey('a')
			emitTestPermission(app, target, "wait-for-pause")
			if len(app.agents.prompts) != 1 {
				t.Fatal("request was not retained while typing")
			}
			state := app.agents.prompts[0]
			// The visible family's deck opens at once; a background family's
			// floating prompt would take focus, so it waits for a pause.
			docked := owner == "child-a"
			app.paintShellFrame()
			if docked && (!state.inline || state.projection.deck.Active().ID != state.panelID() ||
				!strings.Contains(shellText(app), "Allow child-a edit?")) {
				t.Fatalf("the deck did not open while the user typed: inline=%v\n%s", state.inline, shellText(app))
			}
			for i, r := range "nyan" {
				app.Update(TickMsg(time.Now()))
				app.paintShellFrame()
				if app.overlayHost.IsOpen(ui.OverlayAgentPrompt) || app.sessionDeckFocused() || !docked && state.inline {
					t.Fatal("permission took focus in the middle of typing")
				}
				typeKey(r)
				if got, want := app.composer.input.Value(), "anyan"[:i+2]; got != want {
					t.Fatalf("typed characters: got %q want %q; focus=%v window=%v", got, want, app.focusTarget(), app.overlayHost.Top())
				}
			}
			if got := app.composer.input.Value(); got != "anyan" {
				t.Fatalf("typed characters did not reach the draft: %q", got)
			}
			app.LastInteractionTime = time.Now().Add(-shellQuietPeriod)
			app.Update(TickMsg(time.Now()))
			app.paintShellFrame()
			if docked {
				if app.sessionDeckFocused() || app.focusTarget() != FocusInput {
					t.Fatal("the open deck took focus later, after the user paused")
				}
				// Enter cannot send while the family waits; it moves focus to
				// the deck so the keyboard can reach the choices.
				app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
				if got := app.composer.input.Value(); got != "anyan" || len(app.composer.admissions) != 0 {
					t.Fatal("Enter sent or steered while the same family still needed permission")
				}
				if !app.sessionDeckFocused() {
					t.Fatal("Enter did not move focus to the pending deck")
				}
				app.toggleComposer()
				app.paintShellFrame()
				app.Update(tea.KeyPressMsg{Code: 'a', Text: "a"})
				_, commit := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModCtrl})
				runAppCommand(t, app, commit)
				if len(app.composer.admissions) != 0 || !app.overlayHost.IsOpen(ui.OverlayComposer) {
					t.Fatal("the floating composer bypassed its family's permission")
				}
				app.overlayHost.Close(ui.OverlayComposer)
				app.setFocusInput()
				app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
				app.paintShellFrame()
				if !app.sessionDeckFocused() {
					t.Fatal("Enter did not return focus to the pending deck")
				}
			} else if app.agents.prompt != state {
				t.Fatal("the retained request did not appear after the user paused")
			}
			for _, msg := range []tea.KeyPressMsg{{Code: tea.KeyLeft, Mod: tea.ModShift}, {Code: 'a', Text: "a"}, {Code: 'y', Text: "y"}, {Code: 'n', Text: "n"}, {Code: tea.KeyEnter}} {
				_, cmd := app.Update(msg)
				if cmd != nil {
					runAppCommand(t, app, cmd)
				}
				if app.agents.promptForScreen(state.confirmation) != state {
					t.Fatalf("an unreviewed permission accepted %s", msg)
				}
			}
			if got := app.composer.input.Value(); got != "anyan" {
				t.Fatalf("presenting the prompt changed the draft: %q", got)
			}
			app.Update(tea.KeyPressMsg{Code: tea.KeyTab})
			app.paintShellFrame()
			_, cmd := app.dispatchKeyPress(tea.KeyPressMsg{Code: 'n', Text: "n"})
			if cmd == nil {
				t.Fatal("Deny was not available after the user focused the choices")
			}
			runAppCommand(t, app, cmd)
			if app.agents.promptForScreen(state.confirmation) != nil {
				t.Fatal("the deliberate decision did not close the request")
			}
			select {
			case response := <-channels[target]:
				if response.RequestID != "wait-for-pause" || response.Value != "deny" {
					t.Fatalf("wrong decision: %+v", response)
				}
			default:
				t.Fatal("the deliberate decision did not reach the exact backend")
			}
		})
	}
}

func TestAgentQuestionWaitsForSearchInputAndReturnsToChat(t *testing.T) {
	app := newPromptFamilyApp(t)
	app.onboarding.trust.askedOwner, app.onboarding.trust.askedGen = app.ws, app.workspaces.switchGen.Load()
	app.onboarding.shown = true
	app.Update(tea.KeyPressMsg{Code: 'y', Mod: tea.ModCtrl | tea.ModAlt})
	app.paintShellFrame()
	if app.find.inFiles == nil {
		t.Fatal("Go to File did not open")
	}
	app.Update(tea.KeyPressMsg{Code: 'd', Text: "d"})
	app.handleAgentEvent(AgentEventMsg{AgentID: "beta", Type: "blocking", Data: map[string]any{
		"block_id": "question-during-search", "operation": "questions", "tool": "question",
		"questions_json": `[{"question":"Continue the fixture?","options":["Yes","No"]}]`,
	}})
	app.Update(tea.PasteMsg{Content: "own"})
	if app.agents.prompt != nil || len(app.agents.prompts) != 1 || app.find.inFiles.Query() != "down" {
		t.Fatal("the question took input away from Go to File")
	}

	app.closeFindInFiles()
	app.openApplicationSettings()
	app.LastInteractionTime = time.Now()
	app.Update(TickMsg(time.Now()))
	if app.agents.prompt != nil || app.activeSettingsPage() == nil {
		t.Fatal("the queued question opened over Settings")
	}
	closeSettingsForTest(app)
	app.switchToAgentView("beta")
	letPromptAppear(app)
	if len(app.agents.prompts) != 1 || app.agents.prompts[0].request.blockID != "question-during-search" ||
		(app.agents.prompt != app.agents.prompts[0] && !app.agents.prompts[0].inline) {
		t.Fatalf("the same question did not appear: pending=%d active=%q modal=%t", len(app.agents.prompts), app.activeAgentTabID(), app.agents.prompt != nil)
	}
}

func TestReplacementPermissionDoesNotInheritChoiceFocusBeforePaint(t *testing.T) {
	app, _, _, channels := newBackendPromptFamilyApp(t)
	emitTestPermission(app, "child-a", "old-permission")
	emitTestPermission(app, "child-b", "new-permission")
	app.paintShellFrame()
	app.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	app.handleAgentEvent(AgentEventMsg{AgentID: "child-a", Type: "blocking_complete", Data: map[string]string{"block_id": "old-permission"}})
	_, accidental := app.Update(tea.KeyPressMsg{Code: 'a', Text: "a"})
	runAppCommand(t, app, accidental)
	if len(channels["child-b"]) != 0 || len(app.agents.prompts) != 1 || app.agents.prompts[0].request.blockID != "new-permission" {
		t.Fatal("the next permission inherited the previous request's armed focus")
	}
}

func TestAgentPermissionWaitsWhileTypingInAnEditor(t *testing.T) {
	app := newPromptFamilyApp(t)
	openTestEditor(t, app)
	app.paintShellFrame()
	ed := app.EditorState.Editor
	ed.SetCursorPosition(0, 0)
	source := ed.Value()
	app.Update(tea.KeyPressMsg{Code: 'a', Text: "a"})
	emitTestPermission(app, "beta", "permission-during-edit")
	app.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	app.Update(tea.KeyPressMsg{Code: 'n', Text: "n"})
	if app.agents.prompt != nil || len(app.agents.prompts) != 1 || ed.Value() != "ayn"+source {
		t.Fatal("the permission took input away from the editor")
	}
	app.dismissAgentPromptBlock("beta", "permission-during-edit")
	app.LastInteractionTime = time.Now().Add(-shellQuietPeriod)
	app.Update(TickMsg(time.Now()))
	if app.agents.prompt != nil || len(app.agents.prompts) != 0 {
		t.Fatal("a completed queued permission reappeared when typing stopped")
	}
}

func TestQuestionReviewRetainedAcrossFamilySwitchAndConcurrentRequests(t *testing.T) {
	app := newPromptFamilyApp(t)
	wsOf(app).Logger = stubLogger{}
	app.composer.input.SetInput("family-private draft")
	emit := func(owner, block, payload string) *agentPromptState {
		app.handleAgentEvent(AgentEventMsg{AgentID: owner, Type: "blocking", Data: map[string]any{
			"block_id": block, "operation": "questions", "tool": "question", "questions_json": payload,
		}})
		app.paintShellFrame()
		return app.agents.prompts[len(app.agents.prompts)-1]
	}
	first := emit("child-a", "first-question", `[{"question":"FIRST_OWNER_QUESTION","options":["FIRST_ANSWER"]}]`)
	questionDockClickText(t, app, app.sessions.deckRect, "FIRST_ANSWER")
	if !first.question.Reviewing() {
		t.Fatal("first owner did not retain explicit review")
	}
	second := emit("child-b", "second-question", `[{"question":"SECOND_OWNER_QUESTION","options":["SECOND_ANSWER"]}]`)
	app.LastInteractionTime = time.Now().Add(-shellQuietPeriod)
	app.tickAgentPrompts(time.Now())
	app.paintShellFrame()
	if first.projection != second.projection || first.projection.deck.Active().ID != first.panelID() {
		t.Fatal("later question replaced the active owner's review")
	}
	questionDockClickText(t, app, app.sessions.deckRect, "child-b")
	questionDockClickText(t, app, app.sessions.deckRect, "SECOND_ANSWER")
	if !second.question.Reviewing() || first.question.Answer(0) != "FIRST_ANSWER" || second.question.Answer(0) != "SECOND_ANSWER" {
		t.Fatal("concurrent owners shared review or answer state")
	}
	app.switchToAgentView("beta")
	app.paintShellFrame()
	if !app.sessions.deckRect.Empty() || app.overlayHost.IsOpen(ui.OverlayAgentPrompt) {
		t.Fatal("leaving the family turned its reviewed drafts into a global modal")
	}
	app.switchToAgentView("child-a")
	app.paintShellFrame()
	questionDockClickText(t, app, app.sessions.deckRect, "child-a")
	text := paneJourneyText(app, app.sessions.deckRect)
	if !first.question.Reviewing() || !second.question.Reviewing() || !strings.Contains(text, "FIRST_OWNER_QUESTION") || !strings.Contains(text, "FIRST_ANSWER") || strings.Contains(text, "SECOND_OWNER_QUESTION") {
		t.Fatal("returning did not repaint the exact owner's retained review")
	}
	if app.composer.input.Value() != "family-private draft" || len(app.agents.prompts) != 2 {
		t.Fatal("family navigation consumed a draft or resolved a question")
	}
}

func TestFamilyPermissionTabsRetainExactOwnersAndResolveIndependently(t *testing.T) {
	app := newPromptFamilyApp(t)
	app.composer.input.SetInput("unfinished prompt with exact whitespace\n  keep this")
	emitTestPermission(app, "child-a", "a")
	first := app.agents.prompts[0]
	projection := first.projection
	app.paintShellFrame()
	if first.confirmation.Bounds().Y != 1 {
		t.Fatalf("single request reserves an unwanted strip: bounds=%+v", first.confirmation.Bounds())
	}
	emitTestPermission(app, "child-b", "b")
	second := app.agents.prompts[1]
	if first.confirmation == second.confirmation || projection != second.projection || projection.deck.Count() != 2 {
		t.Fatal("family requests do not own separate screens in one deck")
	}
	if projection.deck.Active().ID != first.panelID() {
		t.Fatal("a later family request displaced the user's active request")
	}
	app.paintShellFrame()
	if first.confirmation.Bounds().Y != 1+ui.StripHeight {
		t.Fatal("multiple requests did not reserve the shared tab strip")
	}
	result := projection.deck.HandleAction(ui.EventContext{}, ui.Action{ID: "tabs.activate", Payload: second.panelID()})
	if !result.Handled || projection.deck.Active().OwnerID != "child-b" {
		t.Fatal("blocking family request tabs cannot be browsed")
	}
	if second.confirmation.Details().Target != "child-b.go" || first.confirmation.Details().Target != "child-a.go" {
		t.Fatal("tab selection rewrote request evidence")
	}
	// Close the nonselected tab through the same action routed by a mouse X.
	result = projection.deck.HandleAction(ui.EventContext{}, ui.Action{ID: "tabs.close", Payload: first.panelID()})
	if result.Action == nil || result.Action.ID != "agent-prompt.close" || result.Action.Payload != first.panelID() {
		t.Fatal("tab close silently discarded the request instead of routing denial")
	}
	app.handleHostAction(result.Action)
	if len(app.agents.prompts) != 1 || app.agents.prompts[0] != second || projection.deck.Count() != 1 {
		t.Fatal("closing one request removed or retained the wrong tab")
	}
	app.paintShellFrame()
	if second.confirmation.Bounds().Y != 1 {
		t.Fatal("tab bar left an empty row after returning to one request")
	}
	app.resolvePromptConfirmation(second.confirmation, "allow")
	if projection.deck.IsOpen() || len(app.agents.prompts) != 0 || app.OverlayState.IsBlocking() {
		t.Fatal("last resolved request left stale deck/blocking state")
	}
	if got := app.composer.input.Value(); got != "unfinished prompt with exact whitespace\n  keep this" {
		t.Fatalf("family resolution discarded the composer: %q", got)
	}
}

func TestFamilyDockSurvivesParentSiblingNestedAndFamilySwitches(t *testing.T) {
	app := newPromptFamilyApp(t)
	emitTestPermission(app, "child-a", "a")
	emitTestPermission(app, "nested", "nested")
	projection := app.activeSessionProjection()
	selected := projection.deck.Active().ID
	for _, agent := range []string{"child-b", "nested", "alpha"} {
		app.switchToAgentView(agent)
		app.paintShellFrame()
		if app.activeSessionDeck() != projection || projection.deck.Count() != 2 || projection.deck.Active().ID != selected || app.sessions.deckRect.Empty() {
			t.Fatalf("family dock changed when viewing %s", agent)
		}
	}
	app.switchToAgentView("beta")
	app.paintShellFrame()
	if app.sessionDeckBlocking() || !app.sessions.deckRect.Empty() || app.overlayHost.IsOpen(ui.OverlayAgentPrompt) || projection.deck.Count() != 2 {
		t.Fatal("leaving a family exposed, discarded, or modalized its retained dock")
	}
	emitTestPermission(app, "beta", "beta")
	if app.activeSessionDeck() == projection || app.activeSessionDeck().deck.Count() != 1 {
		t.Fatal("independent family request merged into the hidden family deck")
	}
	app.switchToAgentView("child-b")
	app.paintShellFrame()
	if app.activeSessionDeck() != projection || projection.deck.Active().ID != selected || projection.deck.Count() != 2 {
		t.Fatal("returning to a family did not restore its exact unresolved dock")
	}
}

func TestBackgroundModalQueueMigratesLosslesslyToViewedFamily(t *testing.T) {
	app := newPromptFamilyApp(t)
	app.switchToAgentView("beta")
	emitTestPermission(app, "child-a", "a")
	first := app.agents.prompt
	emitTestPermission(app, "child-b", "b")
	emitTestPermission(app, "nested", "nested")
	if app.agents.prompt != first || len(app.agents.prompts) != 3 || first.request.agentID != "child-a" {
		t.Fatal("concurrent background requests overwrote the active FIFO modal")
	}
	app.resolvePromptConfirmation(app.agents.prompt.confirmation, confirmation.ChoiceDeny)
	if len(app.agents.prompts) != 2 || app.agents.prompt.request.agentID != "child-b" {
		t.Fatal("resolving a modal did not advance to the next exact owner")
	}
	app.switchToAgentView("alpha")
	app.paintShellFrame()
	if app.agents.prompt != nil || app.overlayHost.IsOpen(ui.OverlayAgentPrompt) || app.activeSessionDeck().deck.Count() != 2 {
		t.Fatal("returning to the owner family lost requests or left a stale modal")
	}
	for _, state := range app.agents.prompts {
		if !state.inline {
			t.Fatal("queued family request did not migrate into its retained tab")
		}
	}
}

func TestTerminatedOwnerRemovesOwnSubtreeRequestsAndAdvancesOtherFamilies(t *testing.T) {
	app := newPromptFamilyApp(t)
	app.switchToAgentView("beta")
	emitTestPermission(app, "child-a", "a")
	emitTestPermission(app, "nested", "nested")
	emitTestPermission(app, "child-b", "b")
	app.cleanupAgent("child-a")
	app.openNextAgentPrompt()
	if len(app.agents.prompts) != 1 || app.agents.prompt == nil || app.agents.prompt.request.agentID != "child-b" {
		t.Fatal("terminating an owner retained its own/nested modal or dropped a sibling")
	}
	app.cleanupAgent("alpha")
	app.openNextAgentPrompt()
	if len(app.agents.prompts) != 0 || app.agents.prompt != nil || app.overlayHost.IsOpen(ui.OverlayAgentPrompt) {
		t.Fatal("terminating a family retained descendant prompts")
	}
	if app.ws.AgentMgr().Node("beta") == nil {
		t.Fatal("terminating one family removed another root")
	}
}

func TestOwnerCompletionAndLateResponsesCannotRemoveNewRequests(t *testing.T) {
	app := newPromptFamilyApp(t)
	emitTestPermission(app, "child-a", "old")
	old := app.agents.prompts[0].confirmation
	app.resolvePromptConfirmation(old, "deny")
	emitTestPermission(app, "child-a", "new")
	current := app.agents.prompts[0]
	app.handleAppMessages(confirmation.ResultMsg{Target: old, Choice: "allow"})
	app.handleAgentEvent(AgentEventMsg{AgentID: "child-a", Type: "blocking_complete", Data: map[string]string{"block_id": "old"}})
	if len(app.agents.prompts) != 1 || app.agents.prompts[0] != current || app.ws.AgentMgr().Node("child-a").State.PendingBlockID != "new" {
		t.Fatal("late result/completion discarded the newer pending request")
	}
	app.handleSubAgentCompleted(agentstate.Event{Type: "sub_agent_completed", Data: map[string]string{"agent_id": "child-a", "status": "cancelled"}})
	if len(app.agents.prompts) != 0 || current.projection.deck.IsOpen() {
		t.Fatal("owner-side cancellation retained the request dock")
	}
}

func TestSubAgentConfirmationDocksInParentAndKeepsChildOwner(t *testing.T) {
	app := newFullTestApp(t)
	app.width, app.height = 120, 30
	app.AddOrchestrator("root")
	session := &workspace.Session{SessionID: "root-session"}
	app.ActiveSession = session
	wsOf(app).SessionsByAgent = map[string]*workspace.Session{"root": session}
	pane := app.ws.PaneMgr().Ensure("child", subpane.PaneAgent, "child")
	childState := agentstate.New("child", pane.Messages, app.ws.Logger())
	app.ws.AgentMgr().AddSubAgent("child", "root", "Child", "model", "researcher", childState)
	app.switchToAgentView("root")
	app.paintShellFrame()

	app.enqueueAgentConfirmation(agentPromptRequest{kind: agentPromptConfirmation, agentID: "child", blockID: "child-block", question: "Allow child write?"})
	projection := app.activeSessionProjection()
	if projection == nil || !projection.deck.IsOpen() || projection.deck.Active().OwnerID != "child" {
		t.Fatal("child request did not dock in its parent's family with exact child ownership")
	}
	if app.overlayHost.IsOpen(ui.OverlayAgentPrompt) {
		t.Fatal("same-family child request opened a modal")
	}
}

func TestActiveAgentConfirmationUsesModalOverEditorAndPreservesDraft(t *testing.T) {
	app := newFullTestApp(t)
	app.width, app.height = 120, 30
	app.AddOrchestrator("root")
	session := &workspace.Session{SessionID: "root-session"}
	app.ActiveSession = session
	wsOf(app).SessionsByAgent = map[string]*workspace.Session{"root": session}
	app.switchToAgentView("root")
	app.composer.input.SetInput("unfinished user prompt")
	openTestEditor(t, app)
	app.paintShellFrame()

	app.enqueueAgentConfirmation(agentPromptRequest{kind: agentPromptConfirmation, agentID: "root", blockID: "editor-block", question: "Allow write?"})
	if app.agents.prompt == nil || app.agents.prompt.inline || !app.overlayHost.IsOpen(ui.OverlayAgentPrompt) {
		t.Fatalf("editor-owned confirmation did not use modal routing: %+v", app.agents.prompt)
	}
	app.handleAgentEvent(AgentEventMsg{AgentID: "root", Type: "blocking_complete"})
	if got := app.composer.input.Value(); got != "unfinished user prompt" {
		t.Fatalf("modal confirmation completion discarded composer draft: %q", got)
	}
}

func TestOtherSessionConfirmationUsesModalWithoutChangingActiveSession(t *testing.T) {
	app := newFullTestApp(t)
	app.width, app.height = 120, 30
	app.AddOrchestrator("first")
	app.AddOrchestrator("second")
	first := &workspace.Session{SessionID: "first-session"}
	second := &workspace.Session{SessionID: "second-session"}
	wsOf(app).SessionsByAgent = map[string]*workspace.Session{"first": first, "second": second}
	app.ActiveSession = second
	app.switchToAgentView("second")
	app.paintShellFrame()

	app.enqueueAgentConfirmation(agentPromptRequest{kind: agentPromptConfirmation, agentID: "first", blockID: "other-session", question: "Allow write?"})
	if app.agents.prompt == nil || app.agents.prompt.inline || !app.overlayHost.IsOpen(ui.OverlayAgentPrompt) {
		t.Fatalf("other-session confirmation did not use modal routing: %+v", app.agents.prompt)
	}
	if app.ActiveSession != second || app.AgentView.ActiveID() != "second" {
		t.Fatal("background confirmation stole the active session")
	}
}

func (s promptFixtureSender) SendAgentEventEnvelope(event turnloop.AgentEvent) {
	s.SendAgentEventWithID(event.Type, event.Data, event.AgentID)
}
