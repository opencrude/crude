package viewmodel

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreprotocol"
	"crude/internal/terminalvt"
	"crude/tui/screens/decision"
	"crude/tui/screens/problems"
	"crude/tui/screens/question"
	"crude/tui/screens/shellterm"
	"crude/tui/screens/termdock"
	"crude/tui/ui"
	"crude/workspace"
)

// These journeys use rendered controls and App.Update, not the deck policy
// helpers, to exercise the chrome that must remain usable while an agent waits.
func questionDockJourneyApp(t *testing.T) (*App, *agentPromptState) {
	t.Helper()
	app, _ := newRealShellApp(t)
	selectDeckSession(t, app, &workspace.Session{SessionID: "question-family"}, "agent")
	_, _ = app.Update(tea.WindowSizeMsg{Width: 160, Height: 50})
	app.composer.input.SetInput("private composer draft\n  keep its whitespace")
	_, cmd := app.Update(AgentMsg(AgentEventMsg{AgentID: "agent", Type: "blocking", Data: map[string]any{
		"block_id": "question-navigation", "operation": "questions", "tool": "question",
		"questions_json": `[{"header":"Navigation","question":"Which release should we prepare?"}]`,
	}}))
	runAppCommand(t, app, cmd)
	questionDockPaint(app)
	if len(app.agents.prompts) != 1 || app.agents.prompts[0].question == nil || !app.agents.prompts[0].inline {
		t.Fatal("real blocking event did not mount the owning family's question dock")
	}
	return app, app.agents.prompts[0]
}

func questionDockPaint(app *App) {
	app.forceFrame()
	_ = app.View()
}

func questionDockSend(t *testing.T, app *App, msg tea.Msg) {
	t.Helper()
	_, cmd := app.Update(msg)
	runAppCommand(t, app, cmd)
	questionDockPaint(app)
}

func questionDockClick(t *testing.T, app *App, x, y int) {
	t.Helper()
	questionDockSend(t, app, tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	questionDockSend(t, app, tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
}

func questionDockTextPoint(t *testing.T, app *App, rect ui.Rect, text string) (int, int) {
	t.Helper()
	needle := []rune(text)
	for y := rect.Y; y < rect.Y+rect.H; y++ {
		for x := rect.X; x+len(needle) <= rect.X+rect.W; x++ {
			match := true
			for i, r := range needle {
				if app.mainSurf.Buffer().Get(x+i, y).Char != r {
					match = false
					break
				}
			}
			if match {
				return x, y
			}
		}
	}
	t.Fatalf("rendered control %q missing from %+v:\n%s", text, rect, paneJourneyText(app, rect))
	return 0, 0
}

func questionDockClickText(t *testing.T, app *App, rect ui.Rect, text string) {
	t.Helper()
	x, y := questionDockTextPoint(t, app, rect, text)
	questionDockClick(t, app, x, y)
}

func questionDockClickInput(t *testing.T, app *App, prompt *agentPromptState) {
	t.Helper()
	r, ok := prompt.projection.deckHost.ScreenRect(question.InputID)
	if !ok || r.Empty() {
		t.Fatal("question write-in is not mounted")
	}
	questionDockClick(t, app, app.sessions.deckRect.X+r.X, app.sessions.deckRect.Y+r.Y)
	if !prompt.projection.deckFocused {
		t.Fatal("returning to the question did not restore deck keyboard ownership")
	}
}

func questionDockAssertRetained(t *testing.T, app *App, prompt *agentPromptState, answer, draft string) {
	t.Helper()
	if app.agents.promptForScreen(prompt.question) != prompt || !prompt.projection.deck.IsOpen() || prompt.question.Answer(0) != answer {
		t.Fatal("shell navigation discarded the exact pending question or answer")
	}
	if app.composer.input.Value() != draft {
		t.Fatalf("shell navigation changed the composer: %q", app.composer.input.Value())
	}
	if node := app.ws.AgentMgr().Node("agent"); node == nil || node.State.PendingBlockID != "question-navigation" {
		t.Fatal("navigation answered, denied, or stopped the pending agent")
	}
}

func TestQuestionDockJourneyWorkspacePanelHideSwitchAndKeys(t *testing.T) {
	app, prompt := questionDockJourneyApp(t)
	draft := app.composer.input.Value()
	questionDockClickInput(t, app, prompt)
	questionDockSend(t, app, tea.PasteMsg{Content: "release candidate"})
	if !strings.Contains(paneJourneyText(app, app.sessions.deckRect), "release candidate") {
		t.Fatal("question answer did not paint before leaving the dock")
	}
	footer, ok := app.rootHost.ScreenRect(app.footerScreen.ID())
	if !ok {
		t.Fatal("footer is not mounted")
	}
	questionDockClickText(t, app, footer, "Problems")
	if !app.termDockVisible() || app.terminals.dock.ActivePanel() != termdock.PanelProblems || !app.termDockOwnsKeys() {
		t.Fatal("footer did not reveal and focus Problems while a question was pending")
	}
	r, ok := app.rootHost.ScreenRect(problems.FilterID)
	if !ok {
		t.Fatal("Problems search is not mounted")
	}
	questionDockClick(t, app, r.X, r.Y)
	questionDockSend(t, app, tea.KeyPressMsg{Code: 'z', Text: "z"})
	if !strings.Contains(paneJourneyText(app, r), "z") || prompt.question.Answer(0) != "release candidate" {
		t.Fatal("focused workspace-panel keys were stolen by the question")
	}
	questionDockClickText(t, app, footer, "Workspace")
	if app.terminals.dock.ActivePanel() != termdock.PanelWorkspace || !app.termDockVisible() {
		t.Fatal("footer could not switch from Problems to Notices")
	}
	header, ok := app.rootHost.ScreenRect(termdock.HeaderID)
	if !ok {
		t.Fatal("workspace panel header is not mounted")
	}
	questionDockClickText(t, app, header, (ui.ActionIcon{Text: "_", Nerd: "\ueab4"}).ForFont(app.rootHost.Tokens().NerdFont()))
	if app.termDockVisible() {
		t.Fatal("workspace panel Hide was swallowed by the question dock")
	}
	questionDockAssertRetained(t, app, prompt, "release candidate", draft)
	questionDockClickText(t, app, footer, "Problems")
	questionDockSend(t, app, tea.KeyPressMsg{Code: tea.KeyEsc})
	if app.termDockVisible() {
		t.Fatal("Esc in an unrelated workspace panel was stolen by the question")
	}
	questionDockClickInput(t, app, prompt)
	questionDockSend(t, app, tea.KeyPressMsg{Code: tea.KeyEnd, Mod: tea.ModCtrl})
	questionDockSend(t, app, tea.PasteMsg{Content: " retained"})
	questionDockAssertRetained(t, app, prompt, "release candidate retained", draft)
	questionDockSend(t, app, tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModCtrl})
	if !prompt.question.Reviewing() || !strings.Contains(paneJourneyText(app, app.sessions.deckRect), "Review answers") {
		t.Fatal("answer completion did not enter the retained review step")
	}
	questionDockClickText(t, app, footer, "Workspace")
	header, _ = app.rootHost.ScreenRect(termdock.HeaderID)
	questionDockClickText(t, app, header, (ui.ActionIcon{Text: "_", Nerd: "\ueab4"}).ForFont(app.rootHost.Tokens().NerdFont()))
	if !prompt.question.Reviewing() || !strings.Contains(paneJourneyText(app, app.sessions.deckRect), "release candidate retained") {
		t.Fatal("workspace panel navigation discarded the review or its answer")
	}
	questionDockAssertRetained(t, app, prompt, "release candidate retained", draft)
}

func TestQuestionDockJourneyDeliberateComposerFocusKeepsDraftUnsubmitted(t *testing.T) {
	app, prompt := questionDockJourneyApp(t)
	questionDockClickInput(t, app, prompt)
	questionDockSend(t, app, tea.PasteMsg{Content: "answer remains separate"})
	draft := app.composer.input.Value()
	questionDockClickText(t, app, app.composer.rect, "private composer draft")
	if prompt.projection.deckFocused {
		t.Fatal("deliberate composer press did not leave question focus")
	}
	questionDockSend(t, app, tea.KeyPressMsg{Code: tea.KeyEnd, Mod: tea.ModCtrl})
	questionDockSend(t, app, tea.KeyPressMsg{Code: 'x', Text: "x"})
	if app.composer.input.Value() != draft+"x" {
		t.Fatal("deliberate composer focus did not edit the retained draft")
	}
	beforeRevision := app.composer.input.DraftRevision()
	beforeMessages := app.ws.AgentMgr().Node("agent").State.Messages.Version()
	questionDockSend(t, app, tea.KeyPressMsg{Code: tea.KeyEnter})
	if app.composer.input.DraftRevision() != beforeRevision || app.ws.AgentMgr().Node("agent").State.Messages.Version() != beforeMessages {
		t.Fatal("Enter submitted or changed the composer while the question was pending")
	}
	questionDockAssertRetained(t, app, prompt, "answer remains separate", draft+"x")
	questionDockClickInput(t, app, prompt)
	questionDockAssertRetained(t, app, prompt, "answer remains separate", draft+"x")
}

func TestQuestionDockJourneyTabMinimizeRestoreAndEditorInput(t *testing.T) {
	app, prompt := questionDockJourneyApp(t)
	draft := app.composer.input.Value()
	questionDockClickInput(t, app, prompt)
	questionDockSend(t, app, tea.PasteMsg{Content: "kept answer"})
	path := openMultiLineEditor(t, app, "package retained\n")
	ed := app.EditorState.Editor
	questionDockPaint(app)
	clickMainTab(t, app, app.agentTabTitle("agent"), false)
	questionDockPaint(app)
	clickMainTab(t, app, app.editorTabTitle(path), false)
	before := ed.Value()
	questionDockSend(t, app, tea.KeyPressMsg{Code: 'x', Text: "x"})
	if ed.Value() == before || !ed.Modified() || !strings.Contains(paneJourneyText(app, app.editor.rect), "x") {
		t.Fatal("deliberately selected editor did not receive and paint the next key")
	}
	clickMainTab(t, app, app.agentTabTitle("agent"), true)
	questionDockPaint(app)
	if !app.AgentView.IsHidden("agent") || app.ws.AgentMgr().Node("agent") == nil || app.Win.TabByTitle(app.agentTabTitle("agent")) != nil {
		t.Fatal("closing the question owner's tab did not minimize the live agent")
	}
	if !app.sessions.deckRect.Empty() || app.overlayHost.IsOpen(ui.OverlayAgentPrompt) {
		t.Fatal("minimizing a retained dock promoted it to a global modal")
	}
	questionDockAssertRetained(t, app, prompt, "kept answer", draft)
	questionDockSend(t, app, tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl | tea.ModShift})
	if !app.sidebarHostVisible() || app.activity.view != activityAgents {
		t.Fatal("Agents sidebar shortcut was swallowed by the pending question")
	}
	questionDockClickText(t, app, ui.Rect{W: app.sidebarHitWidth(), H: app.height}, app.agentLabel(app.ws.AgentMgr().Node("agent")))
	// Resource rows use explicit double activation rather than a command-row click.
	questionDockSend(t, app, tea.KeyPressMsg{Code: tea.KeyEnter})
	if app.AgentView.IsHidden("agent") || app.activeAgentTabID() != "agent" || app.sessions.deckRect.Empty() {
		t.Fatal("Agents sidebar did not restore the minimized question owner")
	}
	questionDockClickInput(t, app, prompt)
	questionDockAssertRetained(t, app, prompt, "kept answer", draft)
	if !strings.Contains(paneJourneyText(app, app.sessions.deckRect), "kept answer") {
		t.Fatal("restored dock did not repaint its retained answer")
	}
}

func TestQuestionDockJourneyTerminalKeysAndExplicitPromptFocus(t *testing.T) {
	app, prompt := questionDockJourneyApp(t)
	draft := app.composer.input.Value()
	screen := app.ensureTermScreen("navigation-terminal", "Navigation PTY")
	screen.SetControlled(true)
	var sent []shellterm.Command
	screen.SetCommand(func(command shellterm.Command) tea.Cmd {
		sent = append(sent, command)
		return nil
	})
	app.terminals.dock.Mount("navigation-terminal", screen)
	app.terminals.dock.ShowPanel(termdock.PanelTerminal)
	app.setTermDockFocused(true)
	questionDockPaint(app)
	// This UI-boundary probe records neutral screen commands rather than
	// executing them against an invented PTY/lease. Native PTY routing has its
	// separate terminal-controls integration suite.
	send := func(msg tea.Msg) {
		_, _ = app.Update(msg)
		questionDockPaint(app)
	}
	// The question must not take input from the terminal. The user can then
	// explicitly focus the question and enter its answer.
	send(tea.PasteMsg{Content: "terminal first"})
	if prompt.question.Answer(0) != "" || len(sent) != 1 ||
		sent[0].Kind != shellterm.CommandPaste || string(sent[0].Paste) != "terminal first" {
		t.Fatal("the pending question took input away from the focused terminal")
	}
	questionDockClickInput(t, app, prompt)
	send(tea.PasteMsg{Content: "answer before terminal"})
	if prompt.question.Answer(0) != "answer before terminal" || len(sent) != 1 {
		t.Fatal("explicit question focus did not own its answer")
	}
	r, ok := app.rootHost.ScreenRect(screen.ID())
	if !ok || r.Empty() {
		t.Fatal("terminal body is not mounted")
	}
	send(tea.MouseClickMsg{X: r.X + 2, Y: r.Y, Button: tea.MouseLeft})
	send(tea.MouseReleaseMsg{X: r.X + 2, Y: r.Y, Button: tea.MouseLeft})
	send(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	send(tea.PasteMsg{Content: "terminal paste"})
	if !app.terminalDockOwnsKeys() || len(sent) != 3 || sent[1].Kind != shellterm.CommandKey || sent[1].Key.Code != 'c' || sent[2].Kind != shellterm.CommandPaste || string(sent[2].Paste) != "terminal paste" {
		t.Fatalf("deliberate terminal input was captured by the question: %+v", sent)
	}
	send(tea.KeyPressMsg{Code: tea.KeyEsc, Mod: tea.ModCtrl | tea.ModShift})
	send(tea.KeyPressMsg{Code: '$', BaseCode: ']', Mod: tea.ModCtrl})
	if len(sent) != 5 ||
		sent[3].Kind != shellterm.CommandKey || sent[3].Key.Code != terminalvt.KeyEscape || sent[3].Key.Mod != terminalvt.ModCtrl|terminalvt.ModShift ||
		sent[4].Kind != shellterm.CommandKey || sent[4].Key.Code != '$' || sent[4].Key.Mod != terminalvt.ModCtrl {
		t.Fatalf("the terminal did not get the original chords: %+v", sent)
	}
	questionDockAssertRetained(t, app, prompt, "answer before terminal", draft)
	r, ok = prompt.projection.deckHost.ScreenRect(question.InputID)
	if !ok {
		t.Fatal("retained question write-in is not mounted")
	}
	send(tea.MouseClickMsg{X: app.sessions.deckRect.X + r.X, Y: app.sessions.deckRect.Y + r.Y, Button: tea.MouseLeft})
	send(tea.MouseReleaseMsg{X: app.sessions.deckRect.X + r.X, Y: app.sessions.deckRect.Y + r.Y, Button: tea.MouseLeft})
	send(tea.KeyPressMsg{Code: tea.KeyEnd, Mod: tea.ModCtrl})
	send(tea.PasteMsg{Content: " again"})
	questionDockAssertRetained(t, app, prompt, "answer before terminal again", draft)
}

func TestQuestionDockJourneyCapturesSurviveAndTrueModalsShield(t *testing.T) {
	t.Run("workspace_divider_drag_crosses_question", func(t *testing.T) {
		app, prompt := questionDockJourneyApp(t)
		footer, _ := app.rootHost.ScreenRect(app.footerScreen.ID())
		questionDockClickText(t, app, footer, "Problems")
		r, ok := app.rootHost.ScreenRect(termdock.DividerID)
		if !ok {
			t.Fatal("workspace divider is not mounted")
		}
		before := app.terminals.dockHeight
		questionDockSend(t, app, tea.MouseClickMsg{X: r.X + 5, Y: r.Y, Button: tea.MouseLeft})
		if !app.rootHost.HasPointerCapture() {
			t.Fatal("workspace divider did not capture while question was pending")
		}
		questionDockSend(t, app, tea.MouseMotionMsg{X: r.X + 5, Y: r.Y - 3, Button: tea.MouseLeft})
		questionDockSend(t, app, tea.MouseReleaseMsg{X: r.X + 5, Y: r.Y - 3, Button: tea.MouseLeft})
		if app.terminals.dockHeight <= before || app.rootHost.HasPointerCapture() {
			t.Fatal("pending question interrupted the divider's captured motion/release")
		}
		questionDockAssertRetained(t, app, prompt, "", app.composer.input.Value())
	})
	t.Run("dirty_close_popup_remains_modal", func(t *testing.T) {
		app, prompt := questionDockJourneyApp(t)
		path := openMultiLineEditor(t, app, "package dirty\n")
		questionDockPaint(app)
		questionDockSend(t, app, tea.KeyPressMsg{Code: 'x', Text: "x"})
		questionDockSend(t, app, tea.KeyPressMsg{Code: 'w', Mod: tea.ModCtrl})
		if app.editor.dirtyPromptPath != path || !app.overlayHost.IsOpen(ui.OverlayDirtyClose) {
			t.Fatal("dirty editor did not open its safe close decision")
		}
		footer, _ := app.rootHost.ScreenRect(app.footerScreen.ID())
		questionDockClickText(t, app, footer, "Problems")
		questionDockSend(t, app, tea.KeyPressMsg{Code: tea.KeyF12, Mod: tea.ModAlt})
		if app.termDockVisible() || app.editor.dirtyPromptPath != path || app.windowManager.Focused() != app.overlayHost.Window(ui.OverlayDirtyClose) {
			t.Fatal("nonmodal prompt policy bypassed a true dirty-close modal")
		}
		questionDockAssertRetained(t, app, prompt, "", app.composer.input.Value())
	})
	// Session decisions (goal resume on open, plan implementation, YOLO) are
	// docked offers, not shell modals: the bottom workspace dock stays fully
	// usable and the offer stays pending until explicitly answered.
	for _, tc := range []struct {
		name string
		open func(*App)
	}{
		{"goal_resume", func(app *App) {
			app.openSessionDecision(app.AgentView.ActiveID(), "Goal", decision.Spec{Purpose: "goal_resume", Title: "Resume the goal?",
				Confirm: decision.Answer{Label: "Resume goal", Shortcut: "y"}, Cancel: decision.Answer{Label: "Not now", Shortcut: "n"}}, true)
		}},
		{"yolo", func(app *App) { app.openSessionYoloPanel() }},
	} {
		t.Run(tc.name+"_decision_leaves_bottom_dock_usable", func(t *testing.T) {
			app, _ := newRealShellApp(t)
			wsOf(app).Logger = stubLogger{}
			selectDeckSession(t, app, &workspace.Session{SessionID: "decision-family"}, "agent")
			_, _ = app.Update(tea.WindowSizeMsg{Width: 160, Height: 50})
			tc.open(app)
			questionDockPaint(app)
			projection := app.activeSessionProjection()
			if panel := projection.deck.Active(); panel == nil || panel.ID != sessionDecisionPanelID {
				t.Fatal("fixture did not mount the session decision")
			}
			footer, _ := app.rootHost.ScreenRect(app.footerScreen.ID())
			questionDockClickText(t, app, footer, "Problems")
			if !app.termDockVisible() {
				t.Fatal("pending session decision swallowed the footer's bottom-dock click")
			}
			r, ok := app.rootHost.ScreenRect(termdock.DividerID)
			if !ok {
				t.Fatal("workspace divider is not mounted")
			}
			before := app.terminals.dockHeight
			questionDockSend(t, app, tea.MouseClickMsg{X: r.X + 5, Y: r.Y, Button: tea.MouseLeft})
			questionDockSend(t, app, tea.MouseMotionMsg{X: r.X + 5, Y: r.Y - 3, Button: tea.MouseLeft})
			questionDockSend(t, app, tea.MouseReleaseMsg{X: r.X + 5, Y: r.Y - 3, Button: tea.MouseLeft})
			if app.terminals.dockHeight <= before || app.rootHost.HasPointerCapture() {
				t.Fatal("pending session decision blocked the dock divider drag")
			}
			if !app.terminalSummonAllowed() {
				t.Fatal("pending session decision blocked terminal summon")
			}
			header, _ := app.rootHost.ScreenRect(termdock.HeaderID)
			questionDockClickText(t, app, header, (ui.ActionIcon{Text: "_", Nerd: "\ueab4"}).ForFont(app.rootHost.Tokens().NerdFont()))
			if app.termDockVisible() {
				t.Fatal("pending session decision blocked the dock's own hide control")
			}
			if panel := projection.deck.Active(); panel == nil || panel.ID != sessionDecisionPanelID || projection.decisionAgentID == "" {
				t.Fatal("using the dock answered or discarded the pending decision")
			}
			if app.ws.YoloForAgent(app.AgentView.ActiveID()) {
				t.Fatal("navigation enabled YOLO without an explicit answer")
			}
			// Non-modal for the human is not permission for automation: a
			// core restart cannot slip past the unanswered decision.
			const reason = "a question or decision is waiting for your answer"
			if got := app.coreRestartBlocked(); got != reason {
				t.Fatalf("core restart did not explain the unanswered decision: %q", got)
			}
			// The update path uses the same blocker and must not send a
			// restart request or consume the unanswered decision either.
			original := app.ws
			updates := &updateTestWorkspace{connectionHealthWorkspace: &connectionHealthWorkspace{Workspace: original}, update: coreprotocol.UpdateStatus{State: coreprotocol.UpdateReady, Latest: "v1.1.0"}}
			app.ws = updates
			t.Cleanup(func() { app.ws = original })
			if cmd := app.runUpdateAction(coreprotocol.UpdateRestartMethod); cmd == nil || !app.overlayHost.IsOpen(updateWorkOverlay) {
				t.Fatal("restart did not open the list of unfinished work")
			}
			// The returned command schedules a check, not a restart. Exercise
			// that check while the decision is still unanswered.
			app.Update(updateWorkTickMsg{owner: app.updateUI.restart.owner})
			if app.updateUI.restart.requested || len(updates.actions) != 0 {
				t.Fatal("update restart passed an unanswered decision")
			}
			if _, _, ok := presentedTextAt(app, "A question or decision is waiting for your answer."); !ok {
				t.Fatal("restart did not show the decision in the waiting list")
			}
			if panel := projection.deck.Active(); panel == nil || panel.ID != sessionDecisionPanelID || projection.decisionAgentID == "" {
				t.Fatal("update restart consumed the unanswered decision")
			}
		})
	}
}
