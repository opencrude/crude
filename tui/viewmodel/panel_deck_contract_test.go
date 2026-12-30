package viewmodel

import (
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/confirmation"
	"crude/tui/screens/decision"
	"crude/tui/screens/question"
	"crude/types/conversation"
	"crude/types/setting"
	"crude/workspace"
	"crude/workspace/commandrun"
)

func setupSessionDeckApp(t *testing.T) (*App, *sessionProjection) {
	t.Helper()
	app := newFullTestApp(t)
	app.width = 100
	app.height = 30
	app.launcher.screen = nil
	session := &workspace.Session{
		SessionID: "session",
		Settings:  workspace.NewSessionSettingsState(setting.Settings{}, setting.Settings{}, nil),
	}
	selectDeckSession(t, app, session, "agent")

	return app, app.activeSessionProjection()
}

// TestPanelDeckViewmodelContractTable documents session PanelDeck keyboard/mouse
// capture, blocking policy, passive background jobs, and focus restoration.
func TestPanelDeckViewmodelContractTable(t *testing.T) {
	t.Run("session_settings_captures_keys_and_esc_closes_once", func(t *testing.T) {
		app, projection := setupSessionDeckApp(t)
		app.openSessionSettings()
		if !app.sessionDeckCapturesInput() || !projection.deckFocused {
			t.Fatal("interactive settings panel should capture deck input")
		}
		app.composer.input.SetInput("leak-test")
		app.dispatchKeyPress(tea.KeyPressMsg{Code: 'x', Text: "x"})
		if app.composer.input.Value() != "leak-test" {
			t.Fatal("keys must not leak to chat input while settings focused")
		}

		_, cmd := app.dispatchKeyPress(tea.KeyPressMsg{Code: tea.KeyEsc})
		if cmd != nil {
			if msg := cmd(); msg != nil {
				app.Update(msg)
			}
		}
		if projection.deck.IsOpen() {
			t.Fatal("Esc on root settings form should close panel (form.exit.backward)")
		}
		if app.sessionDeckCapturesInput() {
			t.Fatal("closed deck must release input capture")
		}
	})

	t.Run("confirmation_initial_focus_blocks_composer_not_shell_pointer", func(t *testing.T) {
		app, projection := setupSessionDeckApp(t)
		openTestAgentPrompt(t, app, projection, agentPromptRequest{question: "Proceed?", tool: "bash"})
		if !app.sessionDeckBlocking() || !app.sessionDeckCapturesInput() {
			t.Fatal("confirmation must be blocking and capture input")
		}
		app.composer.input.SetInput("should-not-reach")
		app.dispatchKeyPress(tea.KeyPressMsg{Code: 'a', Text: "a"})
		if app.composer.input.Value() != "should-not-reach" {
			t.Fatal("blocking confirmation leaked key to chat input")
		}
		app.paintShellFrame()
		if region := app.classifyShellRegion(app.chat.rect.X+2, app.chat.rect.Y, false); region != regionChat {
			t.Fatalf("transcript click classified as %v, want chat", region)
		}
	})

	t.Run("agent_prompt_allows_transcript_pointer_reading", func(t *testing.T) {
		app, projection := setupSessionDeckApp(t)
		for range 40 {
			app.appendActiveMessage(conversation.ChatMessage{
				Role:    conversation.RoleAssistant,
				Content: "transcript remains readable while an agent waits for an answer",
				Time:    time.Now(),
			})
		}
		app.syncAgentMessages("agent", false)
		openTestAgentPrompt(t, app, projection, agentPromptRequest{question: "Proceed?", tool: "bash"})
		app.paintShellFrame()

		if app.chat.rect.Empty() || app.sessions.deckRect.Empty() {
			t.Fatalf("invalid shell geometry: chat=%+v deck=%+v", app.chat.rect, app.sessions.deckRect)
		}
		scroll := app.chat.screen.ScrollModel()
		if scroll.MaxOffset() <= 0 {
			t.Fatal("test requires scrollable content behind the blocking panel")
		}
		beforeOffset := scroll.Offset()
		x, y := app.chat.rect.X+app.Theme.Spacing.PadLR+2, app.chat.rect.Y+1

		_, _ = app.dispatchMouseWheel(tea.MouseWheelMsg{X: x, Y: y, Button: tea.MouseWheelUp})
		if got := scroll.Offset(); got >= beforeOffset {
			t.Fatalf("pending prompt must allow chat navigation: offset=%d before=%d", got, beforeOffset)
		}
		_, _ = app.dispatchMouseClick(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
		if projection.deckFocused || !app.rootHost.HasPointerCapture() {
			t.Fatal("deliberate transcript press must release deck focus and start reading selection")
		}
		_, _ = app.dispatchMouseRelease(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
		_, _ = app.dispatchMouseClick(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseRight})
		if app.LastContextMenu == nil {
			t.Fatal("pending prompt must not suppress transcript context actions")
		}
		if !projection.deck.IsOpen() || !app.sessionDeckBlocking() {
			t.Fatal("reading the transcript discarded the pending decision")
		}
	})

	t.Run("confirmation_y_closes_without_input_leak", func(t *testing.T) {
		app, projection := setupSessionDeckApp(t)
		openTestAgentPrompt(t, app, projection, agentPromptRequest{question: "Proceed?", tool: "bash"})
		projection.deckHost.Resize(100, 12)
		projection.deckHost.Layout()
		app.applyPendingSessionDeckFocus(projection)
		if projection.deckHost.Focused() != confirmation.ActionsID {
			t.Fatalf("confirmation focus=%q want %q", projection.deckHost.Focused(), confirmation.ActionsID)
		}
		app.composer.input.SetInput("must-not-leak")
		_, cmd := app.dispatchKeyPress(tea.KeyPressMsg{Code: 'y', Text: "y"})
		if cmd != nil {
			if msg := cmd(); msg != nil {
				app.Update(msg)
			}
		}
		if projection.deck.IsOpen() {
			t.Fatal("resolved confirmation should close deck panel")
		}
		if app.composer.input.Value() != "must-not-leak" {
			t.Fatal("confirmation y leaked key to chat input")
		}
		app.handleAgentEvent(AgentEventMsg{AgentID: "agent", Type: "blocking_complete"})
		if got := app.composer.input.Value(); got != "must-not-leak" {
			t.Fatalf("confirmation completion discarded the composer draft: %q", got)
		}
	})

	t.Run("question_esc_returns_to_rail_then_retains_failed_reply_without_input_leak", func(t *testing.T) {
		app, projection := setupSessionDeckApp(t)
		prompt := openTestAgentPrompt(t, app, projection, agentPromptRequest{kind: agentPromptQuestions, questionsJSON: `[{"question":"Continue?","options":["yes","no"]}]`})
		questionOwner := prompt.question
		if !app.sessionDeckBlocking() {
			t.Fatal("question panel must block")
		}
		projection.deckHost.Resize(100, 12)
		projection.deckHost.Layout()
		app.applyPendingSessionDeckFocus(projection)
		app.composer.input.SetInput("blocked")
		// First Esc: the answer pane hands focus to the buttons (one question
		// has no rail) without denying anything.
		_, cmd := app.dispatchKeyPress(tea.KeyPressMsg{Code: tea.KeyEsc})
		if cmd != nil {
			if msg := cmd(); msg != nil {
				app.Update(msg)
			}
		}
		if !projection.deck.IsOpen() {
			t.Fatal("esc in the answer pane must not close the panel")
		}
		if projection.deckHost.Focused() != question.ActionsID {
			t.Fatalf("esc focus=%q want %q", projection.deckHost.Focused(), question.ActionsID)
		}
		// Second Esc, now on the buttons, is the explicit deny path.
		_, cmd = app.dispatchKeyPress(tea.KeyPressMsg{Code: tea.KeyEsc})
		if cmd != nil {
			if msg := cmd(); msg != nil {
				app.Update(msg)
			}
		}
		// This backend-less fixture cannot acknowledge cancellation. Retain the
		// exact question and its focus until an accepted owner reply arrives.
		if !projection.deck.IsOpen() || app.agents.promptForScreen(questionOwner) != prompt || prompt.question != questionOwner || !app.sessionDeckBlocking() || !app.sessionDeckCapturesInput() {
			t.Fatal("failed question acknowledgement consumed its panel or input ownership")
		}
		if projection.deckHost.Focused() != question.ActionsID {
			t.Fatalf("failed reply changed the focus to %q", projection.deckHost.Focused())
		}
		if app.composer.input.Value() != "blocked" {
			t.Fatal("question cancel leaked key to chat input")
		}
	})

	t.Run("yolo_esc_resolves_disabled_once", func(t *testing.T) {
		app, projection := setupSessionDeckApp(t)
		projection.decisionAgentID = "agent"
		app.openSessionYoloPanel()
		projection.deckHost.Resize(100, 12)
		projection.deckHost.Layout()
		app.applyPendingSessionDeckFocus(projection)
		if projection.deckHost.Focused() != decision.ActionsID {
			t.Fatalf("YOLO focus=%q want %q", projection.deckHost.Focused(), decision.ActionsID)
		}
		app.composer.input.SetInput("must-not-leak")
		_, cmd := app.dispatchKeyPress(tea.KeyPressMsg{Code: tea.KeyEsc})
		if cmd != nil {
			if msg := cmd(); msg != nil {
				app.Update(msg)
			}
		}
		if projection.deck.IsOpen() {
			t.Fatal("YOLO Esc should close panel")
		}
		if app.ws.YoloForAgent(app.AgentView.ActiveID()) {
			t.Fatal("YOLO Esc must resolve disabled")
		}
		if app.composer.input.Value() != "must-not-leak" {
			t.Fatal("YOLO Esc leaked key to chat input")
		}
	})

	t.Run("background_jobs_passive_no_focus_steal", func(t *testing.T) {
		app, projection := setupSessionDeckApp(t)
		app.openSessionSettings()
		now := time.Date(2026, 7, 21, 12, 0, 0, 0, time.UTC)
		app.updateSessionBackgroundJobs("agent", []commandrun.Info{{
			Handle: "tests", Command: "go test ./...", Status: commandrun.AsyncRunning, StartedAt: now,
		}}, now)
		if projection.deck.Active().ID != sessionSettingsPanelID {
			t.Fatalf("passive jobs must not displace interactive panel: active=%q", projection.deck.Active().ID)
		}
		if !projection.deckFocused {
			t.Fatal("passive jobs must not steal deck focus")
		}
	})

	t.Run("last_panel_close_restores_input_ownership", func(t *testing.T) {
		app, projection := setupSessionDeckApp(t)
		app.openSessionSettings()
		app.closeSessionPanel(sessionSettingsPanelID)
		if projection.deck.IsOpen() || app.sessionDeckCapturesInput() {
			t.Fatal("closing last panel should leave deck empty and release capture")
		}
		app.composer.input.ClearInput()
		app.dispatchKeyPress(tea.KeyPressMsg{Code: 'h', Text: "h"})
		if app.composer.input.Value() != "h" {
			t.Fatalf("input should accept keys after deck close, got %q", app.composer.input.Value())
		}
	})

	t.Run("session_switch_preserves_independent_decks", func(t *testing.T) {
		app := newFullTestApp(t)
		first := &workspace.Session{SessionID: "first", Settings: workspace.NewSessionSettingsState(setting.Settings{}, setting.Settings{}, nil)}
		second := &workspace.Session{SessionID: "second", Settings: workspace.NewSessionSettingsState(setting.Settings{}, setting.Settings{}, nil)}
		selectDeckSession(t, app, first, "first-agent")
		app.openSessionSettings()
		firstDeck := app.activeSessionProjection()
		selectDeckSession(t, app, second, "second-agent")
		app.openSessionSettings()
		secondDeck := app.activeSessionProjection()
		if firstDeck == secondDeck || !firstDeck.deck.IsOpen() || !secondDeck.deck.IsOpen() {
			t.Fatal("each session should retain an independent open deck")
		}
		app.closeSessionPanel(sessionSettingsPanelID)
		selectDeckSession(t, app, first, "first-agent")
		if !firstDeck.deck.IsOpen() {
			t.Fatal("switching back should restore first session deck state")
		}
	})

	t.Run("blocking_wins_over_editor_focus", func(t *testing.T) {
		app, _ := setupSessionDeckApp(t)
		openMultiLineEditor(t, app, "package main\n")
		ed := app.EditorState.Editor
		before := ed.Value()
		app.composer.input.SetInput("must-not-leak")
		app.enqueueAgentConfirmation(agentPromptRequest{agentID: "agent", blockID: "editor-block", question: "Proceed?"})
		if app.agents.prompt == nil || app.agents.prompt.inline || app.focusTarget() != FocusFloatingWindow {
			t.Fatal("blocking request must capture over the selected editor in its modal")
		}
		app.dispatchKeyPress(tea.KeyPressMsg{Code: 'x', Text: "x"})
		if ed.Value() != before || app.composer.input.Value() != "must-not-leak" {
			t.Fatal("blocking request leaked a key to editor or composer")
		}
	})

	t.Run("settings_tab_navigation_documented_via_form", func(t *testing.T) {
		app, projection := setupSessionDeckApp(t)
		app.openSessionSettings()
		app.applyPendingSessionDeckFocus(projection)
		_, _ = app.dispatchKeyPress(tea.KeyPressMsg{Code: tea.KeyTab})
		if !projection.deck.IsOpen() || !app.sessionDeckCapturesInput() {
			t.Fatal("settings deck should remain focused for Tab navigation")
		}
	})

	t.Run("yolo_has_no_tab_navigation", func(t *testing.T) {
		app, projection := setupSessionDeckApp(t)
		app.openSessionYoloPanel()
		host := projection.deckHost
		res := host.Handle(tea.KeyPressMsg{Code: tea.KeyTab})
		if res.Action != nil && res.Action.ID == "ui.focus" {
			t.Fatal("YOLO blocking panel uses action buttons only; Tab does not cycle fields")
		}
	})
}
