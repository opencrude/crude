package viewmodel

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/internal/termstream"
	"crude/tui/hostterm"
	"crude/tui/screens/decision"
	"crude/types/setting"

	"crude/tui/screens/question"
	"crude/tui/screens/shellchat"
	"crude/tui/surface"
	"crude/tui/ui"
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

func TestPhoneSessionSettingsOwnsPaneWithoutLosingDraft(t *testing.T) {
	app, projection := setupSessionDeckApp(t)
	app.composer.input.SetInput("keep this draft")
	app.setFocusInput()
	// A short phone: the app bar and the tab bar are touch targets too.
	app.Update(tea.WindowSizeMsg{Width: 42, Height: 26})
	useFinger(t, app, true)
	runAppCommand(t, app, app.executeSlashCommandWithRefs("/settings", nil))
	app.paintShellFrame()
	if !app.composer.rect.Empty() || !app.chat.rect.Empty() || app.sessions.deckRect.Empty() || app.softKeyboardWanted() {
		t.Fatalf("settings must have the pane, not a keyboard: chat=%+v composer=%+v deck=%+v keyboard=%v",
			app.chat.rect, app.composer.rect, app.sessions.deckRect, app.softKeyboardWanted())
	}
	// The app bar names the page and goes back; the page has no title or
	// Back of its own.
	title := func(want string) {
		t.Helper()
		target := app.headerScreen.ActionBounds("phone.session-settings-back")
		if bar := shellBufferRow(app, target.Y+target.H/2); !strings.Contains(bar, want) || strings.Count(shellText(app), want) != 1 {
			t.Fatalf("the app bar says %q, want %q once:\n%s", bar, want, shellText(app))
		}
	}
	back := func() {
		t.Helper()
		target := app.headerScreen.ActionBounds("phone.session-settings-back")
		if target.Empty() {
			t.Fatalf("the app bar has no Back:\n%s", shellText(app))
		}
		rowJourneyClick(t, app, target.X+target.W/2, target.Y+target.H/2, tea.MouseLeft)
		app.paintShellFrame()
	}
	title("Session Settings")
	questionDockClickText(t, app, app.sessions.deckRect, "Main Agent")
	app.paintShellFrame()
	title("Main Agent")
	if text := shellText(app); !strings.Contains(text, "Apply") || strings.Contains(text, "Back") || app.softKeyboardWanted() {
		t.Fatalf("role page not ready: %s", text)
	}
	questionDockClickText(t, app, app.sessions.deckRect, "Account")
	if app.softKeyboardWanted() {
		t.Fatal("opening the picker covered the choices with the keyboard")
	}
	questionDockClickText(t, app, app.sessions.deckRect, "Search accounts")
	if !app.softKeyboardWanted() {
		t.Fatal("tapping the filter did not request the keyboard")
	}
	back()
	title("Main Agent")
	if app.softKeyboardWanted() {
		t.Fatal("Back left the keyboard open")
	}
	questionDockClickText(t, app, app.sessions.deckRect, "Summarize a chat at")
	if !app.softKeyboardWanted() {
		t.Fatal("the focused settings editor did not request the keyboard")
	}
	app.Update(tea.WindowSizeMsg{Width: 42, Height: 14})
	app.paintShellFrame()
	if !strings.Contains(shellText(app), "Summarize a chat at") {
		t.Fatalf("keyboard covered the field: %s", shellText(app))
	}
	back()
	title("Session Settings")
	back()
	if projection.deck.IsOpen() || app.composer.rect.Empty() || app.composer.input.Value() != "keep this draft" {
		t.Fatal("Back did not return to the original draft")
	}
}

// scrollDeckTo scrolls the session deck, as a finger does, until label shows.
func scrollDeckTo(t *testing.T, app *App, label string) {
	t.Helper()
	r := app.sessions.deckRect
	for range 40 {
		if strings.Contains(shellText(app), label) {
			return
		}
		app.Update(tea.MouseWheelMsg{X: r.X + r.W/2, Y: r.Y + r.H/2, Button: tea.MouseWheelDown})
		questionDockPaint(app)
	}
	t.Fatalf("scrolling never showed %q:\n%s", label, shellText(app))
}

func TestPhoneDrawerSessionSettingsRetainsEdits(t *testing.T) {
	app, projection := setupSessionDeckApp(t)
	app.registerOverlayHandlers()
	app.Update(tea.WindowSizeMsg{Width: 42, Height: 32})
	useFinger(t, app, true)
	// A chat's app bar holds Back; a swipe opens the drawer.
	_, cmd := app.Update(hostterm.GestureMsg{Name: termstream.GestureSwipeRight})
	runAppCommand(t, app, cmd)
	if !app.drawerOpen() {
		t.Fatal("the swipe did not open the drawer")
	}
	settleDrawer(t, app)
	entry := drawerRow(t, app, "Session Settings")
	rowJourneyClick(t, app, entry.X+2, entry.Y+1, tea.MouseLeft)
	if app.drawerOpen() || !projection.deckFocused || projection.deck.Active().ID != sessionSettingsPanelID {
		t.Fatal("a tap did not open this session's settings")
	}
	questionDockClickText(t, app, app.sessions.deckRect, "Main Agent")
	scrollDeckTo(t, app, "Keep word for word")
	questionDockClickText(t, app, app.sessions.deckRect, "Keep word for word")
	questionDockSend(t, app, tea.PasteMsg{Content: "13700"})
	app.openSessionSettings()
	questionDockPaint(app)
	if !strings.Contains(shellText(app), "13700") {
		t.Fatalf("reopening settings replaced the edit:\n%s", shellText(app))
	}
}

func TestPhoneSessionSettingsSaveReachesConnectedSession(t *testing.T) {
	runtime := remoteJourneyRuntime(t, "http://127.0.0.1:1")
	sh := newRemoteJourneyShell(t, runtime, t.TempDir())
	id := remoteJourneyCreate(t, sh)
	app := sh.app
	app.onboarding.trust.askedOwner = app.ws
	app.onboarding.trust.askedGen = app.workspaces.switchGen.Load()
	app.Update(tea.WindowSizeMsg{Width: 42, Height: 32})
	useFinger(t, app, true)
	runAppCommand(t, app, app.executeSlashCommandWithRefs("/settings", nil))
	questionDockPaint(app)
	tap := func(label string) {
		t.Helper()
		questionDockClickText(t, app, app.sessions.deckRect, label)
	}
	tap("Main Agent")
	scrollDeckTo(t, app, "Keep word for word")
	tap("Keep word for word")
	questionDockSend(t, app, tea.PasteMsg{Content: "999"})
	tap("Apply")
	if !strings.Contains(shellText(app), "1,000") || !app.softKeyboardWanted() {
		t.Fatalf("invalid value not available for correction:\n%s", shellText(app))
	}
	questionDockSend(t, app, tea.PasteMsg{Content: "9"})
	tap("Apply")
	tap("Save")
	remoteJourneyUntil(t, []remoteJourneyShell{sh}, func() bool {
		owner := app.ws.SessionForAgent(id)
		if owner == nil || owner.Settings == nil || app.sessionDeckFocused() {
			return false
		}
		value := owner.Settings.Effective.Agents.Categories["default"].ContextRetentionTokens
		return value != nil && *value == 9999
	})
	app.openSessionSettings()
	questionDockPaint(app)
	tap("Main Agent")
	scrollDeckTo(t, app, "9999") // the saved value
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
	if !firstProjection.deckFocused || app.sessions.projections.jobs.VisibleCount() != 1 {
		t.Fatal("passive update stole focus or failed to update its owning screen")
	}
}

func TestBackgroundJobTimeStaysWholeOnTheClock(t *testing.T) {
	app := newFullTestApp(t)
	session := &workspace.Session{SessionID: "session", Settings: workspace.NewSessionSettingsState(setting.Settings{}, setting.Settings{}, nil)}
	wsOf(app).SessionsByAgent = make(map[string]*workspace.Session)
	app.ws.SessionsByAgent()["agent"] = session
	selectDeckSession(t, app, session, "agent")
	start := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	app.updateSessionBackgroundJobs("agent", []commandrun.Info{{
		Handle: "ifevariants", Command: "bash variants.sh", Status: commandrun.AsyncRunning, StartedAt: start,
	}}, start)
	host := app.activeSessionProjection().deckHost
	for _, step := range []struct {
		age  time.Duration
		want string
	}{{0, "0s"}, {4*time.Minute + 3*time.Second, "4m 03s"}, {time.Hour, "1h 00m 00s"}, {10 * time.Hour, "10h 00m 00s"}} {
		app.refreshSessionBackgroundJobs(start.Add(step.age))
		host.Resize(110, 8)
		host.Layout()
		buf := surface.NewCellBuffer(110, 8)
		host.Paint(buf)
		var painted strings.Builder
		for y := range 8 {
			for x := range 110 {
				painted.WriteRune(max(' ', buf.Get(x, y).Char))
			}
			painted.WriteByte('\n')
		}
		if !strings.Contains(painted.String(), step.want) {
			t.Fatalf("age=%s: the deck does not show %q:\n%s", step.age, step.want, painted.String())
		}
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
		t.Fatal("the jobs panel did not open without focus")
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
	if projection.deck.Active() == nil || projection.deck.Active().ID != sessionBackgroundJobsPanelID || projection.deckFocused {
		t.Fatal("passive panel retained focus after the blocker closed")
	}
}

func (m *App) closeSessionPanel(id string) {
	projection := m.activeSessionDeck()
	m.closeProjectionPanel(projection, id)
}

// Completed commands remain addressable. Repeated notices with the same
// inventory should not pay for projecting and sorting the entire table again.
func BenchmarkBackgroundCommandNotice(b *testing.B) {
	app := newFullTestApp(b)
	wsOf(app).SessionsByAgent = map[string]*workspace.Session{"root": {SessionID: "bench", AgentID: "root", Settings: workspace.NewSessionSettingsState(setting.Settings{}, setting.Settings{}, nil)}}
	app.AddOrchestrator("root")
	now := time.Now()
	jobs := make([]commandrun.Info, 2000)
	for i := range jobs {
		jobs[i] = commandrun.Info{Handle: fmt.Sprintf("build-%04d", len(jobs)-i), Status: commandrun.AsyncFailed, Command: "build", StartedAt: now.Add(-time.Hour), EndedAt: now.Add(-time.Minute)}
	}
	jobs[0].Status = commandrun.AsyncRunning
	jobs[0].EndedAt = time.Time{}
	app.updateSessionBackgroundJobs("root", jobs, now)
	if app.sessions.projections.jobs.RunningCount() != 1 {
		b.Fatal("missing active job")
	}
	b.ReportAllocs()
	for b.Loop() {
		app.updateSessionBackgroundJobs("root", jobs, now)
	}
}

// The compact chat view has an icon with a number in place of the table of the
// jobs. The icon opens the table, and the full view always has it.
func TestCompactChatHasAnIconForItsJobs(t *testing.T) {
	app := newFullTestApp(t)
	session := &workspace.Session{SessionID: "session", Settings: workspace.NewSessionSettingsState(setting.Settings{}, setting.Settings{}, nil)}
	wsOf(app).SessionsByAgent = map[string]*workspace.Session{"agent": session}
	selectDeckSession(t, app, session, "agent")
	app.chat.view = setting.ChatViewCompact
	now := time.Date(2026, 7, 21, 12, 0, 0, 0, time.UTC)
	jobs := []commandrun.Info{{Handle: "server", Command: "serve", Status: commandrun.AsyncRunning, StartedAt: now}, {Handle: "build", Command: "build", Status: commandrun.AsyncRunning, StartedAt: now}}
	app.updateSessionBackgroundJobs("agent", jobs, now)
	deck := app.activeSessionProjection().deck
	if got := app.chatAsides("agent"); deck.IsOpen() || len(got) != 1 || got[0].Count != 2 || got[0].Open || got[0].Target != "agent" {
		t.Fatalf("open %v, icons %+v", deck.IsOpen(), got)
	}
	app.handleHostAction(&ui.Action{ID: shellchat.JobsAction, Payload: "agent"})
	if !deck.IsOpen() || !app.chatAsides("agent")[0].Open {
		t.Fatal("the control does not open the table")
	}
	app.handleHostAction(&ui.Action{ID: shellchat.JobsAction, Payload: "agent"})
	if deck.IsOpen() {
		t.Fatal("the control does not close the table")
	}
	app.chat.view = setting.ChatViewFull
	app.refreshSessionBackgroundJobs(now.Add(time.Second))
	if !deck.IsOpen() || len(app.chatAsides("agent")) != 0 {
		t.Fatal("the full view does not have the table")
	}
	app.chat.view = setting.ChatViewCompact
	app.refreshSessionBackgroundJobs(now.Add(2 * time.Second))
	if deck.IsOpen() {
		t.Fatal("the table stays open in the compact view")
	}
}
