package viewmodel

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/decision"
	"crude/types/setting"

	"crude/tui/screens/question"
	"crude/workspace"
	"crude/workspace/commandrun"
)

func TestAutomaticDecisionKeepsIdleComposerFocus(t *testing.T) {
	app, projection := setupSessionDeckApp(t)
	app.composer.input.SetInput("draft")
	app.setFocusInput()
	app.LastInteractionTime = time.Now().Add(-2 * shellQuietPeriod)
	app.offerSessionDecision(func(focus bool) {
		app.openSessionDecision("agent", "Goal", decision.Spec{
			Purpose: "goal_resume", Title: "Resume the goal?",
			Confirm: decision.Answer{Label: "Resume goal", Shortcut: "y"},
			Cancel:  decision.Answer{Label: "Not now", Shortcut: "n"},
		}, focus)
	})
	app.paintShellFrame()
	if projection.deck.Active() == nil || projection.deck.Active().ID != sessionDecisionPanelID ||
		!strings.Contains(shellText(app), "Resume the goal?") {
		t.Fatal("the automatic decision was not shown immediately")
	}
	if app.sessionDeckFocused() || app.focusTarget() != FocusInput {
		t.Fatal("an automatic decision appearing after a pause stole composer focus")
	}
	for _, r := range "yn" {
		_, cmd := app.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
		runAppCommand(t, app, cmd)
	}
	if got := app.composer.input.Value(); got != "draftyn" || projection.decisionAgentID != "agent" {
		t.Fatalf("typing changed the decision or lost the draft: %q", got)
	}
}

func TestAutomaticDecisionAppearsWithoutReplacingFocusedSettings(t *testing.T) {
	app, projection := setupSessionDeckApp(t)
	app.openSessionSettings()
	app.paintShellFrame()
	focused := projection.deckHost.Focused()
	app.LastInteractionTime = time.Now()
	app.offerSessionDecision(func(focus bool) {
		app.openSessionDecision("agent", "Goal", decision.Spec{
			Purpose: "goal_resume", Title: "Resume the goal?",
			Confirm: decision.Answer{Label: "Resume goal", Shortcut: "y"},
			Cancel:  decision.Answer{Label: "Not now", Shortcut: "n"},
		}, focus)
	})
	app.paintShellFrame()
	if projection.decisionAgentID != "agent" || projection.deck.Count() != 2 {
		t.Fatal("the automatic decision did not appear at once")
	}
	if !projection.deckFocused || projection.deck.Active().ID != sessionSettingsPanelID ||
		projection.deckHost.Focused() != focused {
		t.Fatal("the automatic decision displaced focused settings")
	}
	var attention bool
	for _, panel := range projection.deck.Panels() {
		if panel.ID == sessionDecisionPanelID {
			attention = panel.Attention
		}
	}
	if !attention || !strings.Contains(shellText(app), "Goal") {
		t.Fatal("the decision was not visible in an attention-marked tab")
	}
	questionDockClickText(t, app, app.sessions.deckRect, "Goal")
	if projection.deck.Active().ID != sessionDecisionPanelID {
		t.Fatal("the user could not open the pending decision")
	}
}

func TestSessionDeckIsRetainedPerSession(t *testing.T) {
	app := newFullTestApp(t)
	first := &workspace.Session{SessionID: "first", Settings: workspace.NewSessionSettingsState(setting.Settings{}, setting.Settings{}, nil)}
	second := &workspace.Session{SessionID: "second", Settings: workspace.NewSessionSettingsState(setting.Settings{}, setting.Settings{}, nil)}

	selectDeckSession(t, app, first, "first-agent")
	app.openSessionSettings()
	firstProjection := app.activeSessionDeck()
	if firstProjection == nil || !firstProjection.deck.IsOpen() || !firstProjection.deckFocused {
		t.Fatal("first session deck did not open and focus")
	}

	selectDeckSession(t, app, second, "second-agent")
	app.openSessionSettings()
	secondProjection := app.activeSessionDeck()
	if secondProjection == nil || secondProjection == firstProjection || !secondProjection.deck.IsOpen() {
		t.Fatal("second session did not receive an independent deck")
	}
	app.closeSessionPanel(sessionSettingsPanelID)
	if secondProjection.deck.IsOpen() {
		t.Fatal("closing second session panel left its deck open")
	}

	selectDeckSession(t, app, first, "first-agent")
	if !firstProjection.deck.IsOpen() || firstProjection.settings != app.sessionSettings() {
		t.Fatal("switching back did not restore the first session deck")
	}
}

func TestConfirmationAndYoloResultsTargetOwningProjection(t *testing.T) {
	app := newFullTestApp(t)
	first := &workspace.Session{SessionID: "first", Settings: workspace.NewSessionSettingsState(setting.Settings{}, setting.Settings{}, nil)}
	second := &workspace.Session{SessionID: "second", Settings: workspace.NewSessionSettingsState(setting.Settings{}, setting.Settings{}, nil)}

	selectDeckSession(t, app, first, "first-agent")
	firstProjection := app.activeSessionProjection()
	prompt := openTestAgentPrompt(t, app, firstProjection, agentPromptRequest{agentID: "first-agent", question: "Proceed?", tool: "bash"})

	selectDeckSession(t, app, second, "second-agent")
	secondProjection := app.activeSessionProjection()
	app.resolvePromptConfirmation(prompt.confirmation, "always")
	if firstProjection.deck.IsOpen() || secondProjection.deck.IsOpen() || app.ActiveSession != second {
		t.Fatal("inactive confirmation resolution changed the active session")
	}

	selectDeckSession(t, app, first, "first-agent")
	firstProjection.decision.Show(decision.Spec{Purpose: "yolo"})
	firstProjection.decisionAgentID = "first-agent"
	firstProjection.deck.Open(sessionDecisionPanel(firstProjection.decision, "YOLO"))
	selectDeckSession(t, app, second, "second-agent")
	app.resolveSessionDecision(decision.ResultMsg{Target: firstProjection.decision, Purpose: "yolo", Confirmed: true})
	if firstProjection.deck.IsOpen() || secondProjection.deck.IsOpen() || app.ActiveSession != second {
		t.Fatal("inactive YOLO resolution changed the active session")
	}
	if app.ws.YoloForAgent(app.AgentView.ActiveID()) {
		t.Fatal("inactive YOLO result changed the active session's header state")
	}
}

func TestBlockingQuestionPanelCapturesInputAndKeepsSessionOwnership(t *testing.T) {
	app := newFullTestApp(t)
	first := &workspace.Session{SessionID: "first", Settings: workspace.NewSessionSettingsState(setting.Settings{}, setting.Settings{}, nil)}
	second := &workspace.Session{SessionID: "second", Settings: workspace.NewSessionSettingsState(setting.Settings{}, setting.Settings{}, nil)}
	selectDeckSession(t, app, first, "first-agent")
	firstProjection := app.activeSessionProjection()
	prompt := openTestAgentPrompt(t, app, firstProjection, agentPromptRequest{kind: agentPromptQuestions, agentID: "first-agent", questionsJSON: `[{"question":"Continue?","options":["yes","no"]}]`})

	if !app.sessionDeckBlocking() || !app.sessionDeckCapturesInput() {
		t.Fatal("blocking question panel did not capture deck input")
	}

	selectDeckSession(t, app, second, "second-agent")
	secondProjection := app.activeSessionProjection()
	app.resolveAgentQuestion(prompt.question, question.Result{}, true)
	// This fixture has no live backend block: failed acknowledgement must retain
	// the exact question rather than consume it as if a response was accepted.
	if !firstProjection.deck.IsOpen() {
		t.Fatal("inactive question disappeared without a backend acknowledgement")
	}
	if secondProjection.deck.IsOpen() || app.ActiveSession != second {
		t.Fatal("resolving an inactive question changed the active session projection")
	}
}

func TestSessionDeckReservesNativeRegionBelowMessages(t *testing.T) {
	app := newFullTestApp(t)
	app.width, app.height = 100, 30
	app.launcher.screen = nil
	selectDeckSession(t, app, &workspace.Session{SessionID: "session", Settings: workspace.NewSessionSettingsState(setting.Settings{}, setting.Settings{}, nil)}, "agent")
	app.openSessionSettings()
	_ = app.computeContentLayout()

	if app.sessions.deckRect.Empty() {
		t.Fatal("layout did not reserve a native session deck region")
	}
	if got, want := app.sessions.deckRect.Y, app.chat.areaHeight+app.chromeTopRow(); got != want {
		t.Fatalf("deck Y=%d, want directly below messages at %d", got, want)
	}
	if region := app.classifyShellRegion(app.sessions.deckRect.X, app.sessions.deckRect.Y, false); region != regionSessionDeck {
		t.Fatalf("deck hit classified as %v", region)
	}
}

func TestSettingsProjectionLookupTargetsInactiveSession(t *testing.T) {
	app := newFullTestApp(t)
	first := &workspace.Session{SessionID: "first", Settings: workspace.NewSessionSettingsState(setting.Settings{}, setting.Settings{}, nil)}
	second := &workspace.Session{SessionID: "second", Settings: workspace.NewSessionSettingsState(setting.Settings{}, setting.Settings{}, nil)}
	firstProjection := app.sessions.projections.Get(first)
	app.sessions.projections.Get(second)
	selectDeckSession(t, app, second, "second-agent")

	owner, projection := app.sessions.projections.projectionForSettings(firstProjection.settings)
	if owner != first || projection != firstProjection {
		t.Fatal("async settings result was not routed to its owning inactive session")
	}
}

func TestBackgroundJobsUpdateOwningInactiveSessionWithoutStealingFocus(t *testing.T) {
	app := newFullTestApp(t)
	first := &workspace.Session{SessionID: "first", Settings: workspace.NewSessionSettingsState(setting.Settings{}, setting.Settings{}, nil)}
	second := &workspace.Session{SessionID: "second", Settings: workspace.NewSessionSettingsState(setting.Settings{}, setting.Settings{}, nil)}
	wsOf(app).SessionsByAgent = make(map[string]*workspace.Session)
	app.ws.SessionsByAgent()["first-agent"] = first

	selectDeckSession(t, app, first, "first-agent")
	app.openSessionSettings()
	firstProjection := app.activeSessionProjection()
	selectDeckSession(t, app, second, "second-agent")
	secondProjection := app.activeSessionProjection()
	now := time.Date(2026, 7, 21, 12, 0, 0, 0, time.UTC)
	app.updateSessionBackgroundJobs("first-agent", []commandrun.Info{{
		Handle: "tests", Command: "go test ./...", Status: commandrun.AsyncFailed, EndedAt: now, ExitCode: 1,
	}}, now)

	if app.ActiveSession != second || secondProjection.deck.IsOpen() {
		t.Fatal("inactive background update changed the active session projection")
	}
	if firstProjection.deck.Count() != 2 || firstProjection.deck.Active().ID != sessionSettingsPanelID {
		t.Fatalf("passive update displaced active panel: count=%d active=%#v", firstProjection.deck.Count(), firstProjection.deck.Active())
	}
	if !firstProjection.deckFocused || firstProjection.backgroundJobs.VisibleCount() != 1 {
		t.Fatal("passive update stole focus or failed to update its owning screen")
	}
}

func TestBackgroundJobsPanelClosesAfterCompletedRowsExpire(t *testing.T) {
	app := newFullTestApp(t)
	session := &workspace.Session{SessionID: "session", Settings: workspace.NewSessionSettingsState(setting.Settings{}, setting.Settings{}, nil)}
	wsOf(app).SessionsByAgent = make(map[string]*workspace.Session)
	app.ws.SessionsByAgent()["agent"] = session
	selectDeckSession(t, app, session, "agent")
	now := time.Date(2026, 7, 21, 12, 0, 0, 0, time.UTC)
	app.updateSessionBackgroundJobs("agent", []commandrun.Info{{
		Handle: "done", Command: "true", Status: commandrun.AsyncCompleted, EndedAt: now,
	}}, now)
	projection := app.activeSessionProjection()
	if !projection.deck.IsOpen() || projection.deckFocused {
		t.Fatal("passive background panel did not open without focus")
	}

	app.refreshSessionBackgroundJobs(now.Add(16 * time.Second))
	if projection.deck.IsOpen() {
		t.Fatal("expired background panel remained open")
	}
}

func TestBackgroundJobsDoesNotRetainFocusAfterBlockingPanelCloses(t *testing.T) {
	app := newFullTestApp(t)
	session := &workspace.Session{SessionID: "session", Settings: workspace.NewSessionSettingsState(setting.Settings{}, setting.Settings{}, nil)}
	wsOf(app).SessionsByAgent = map[string]*workspace.Session{"agent": session}
	selectDeckSession(t, app, session, "agent")
	now := time.Date(2026, 7, 21, 12, 0, 0, 0, time.UTC)
	app.updateSessionBackgroundJobs("agent", []commandrun.Info{{
		Handle: "running", Command: "go test ./...", Status: commandrun.AsyncRunning, StartedAt: now,
	}}, now)
	projection := app.activeSessionProjection()
	prompt := openTestAgentPrompt(t, app, projection, agentPromptRequest{question: "Proceed?", tool: "bash"})
	if !projection.deckFocused || projection.deck.Active().ID != prompt.panelID() {
		t.Fatal("blocking panel did not take deck focus")
	}

	app.closeProjectionPanel(projection, prompt.panelID())
	if projection.deck.Active().ID != sessionBackgroundJobsPanelID || projection.deckFocused {
		t.Fatal("passive panel retained focus after the blocker closed")
	}
}

func (m *App) closeSessionPanel(id string) {
	projection := m.activeSessionDeck()
	m.closeProjectionPanel(projection, id)
}
