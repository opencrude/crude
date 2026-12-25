package viewmodel

import (
	"strings"
	"sync/atomic"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/internal/providersim"
	"crude/tui/screens/sessionsettings"
	"crude/tui/ui"
	"crude/types/conversation"
	"crude/types/setting"
	"crude/workspace"
)

func TestConnectedModelSwitchAsksAndRemembersExactContext(t *testing.T) {
	requests := make(chan providersim.Request, 8)
	var compactions atomic.Int32
	server := providersim.New(t)
	server.Respond(func(r providersim.Request) providersim.Turn {
		if strings.Contains(string(r.Raw), "Context checkpoint, requested by Crude") {
			compactions.Add(1)
		}
		requests <- r
		return simulatedAnswer("Exact answer from " + r.Model)
	})
	owner := &onboardingJourneyOwner{}
	runtime := remoteJourneyRuntime(t, server.BaseURL(providersim.Chat), func(ws *workspace.Workspace) {
		owner.settings = ws.AppDefaults()
		ws.OnAppPreferencesCommit = owner.preferences
	})
	root := t.TempDir()
	one := newRemoteJourneyShell(t, runtime, root)
	id := remoteJourneyCreate(t, one)
	two := newRemoteJourneyShell(t, runtime, root)
	shells := []remoteJourneyShell{one, two}
	await := func(model string) {
		t.Helper()
		remoteJourneyUntil(t, shells, func() bool {
			return !one.app.ws.AgentTurnActive(id) && strings.Contains(one.app.View().RenderContent(), "Exact answer from "+model)
		})
	}
	send := func(text string) {
		one.app.composer.input.SetInput(text)
		one.app.setFocusInput()
		_, cmd := one.app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		runAppCommand(t, one.app, cmd)
	}
	reconfigure := func(model string) {
		t.Helper()
		one.app.openSessionSettings()
		form := one.app.sessionSettings()
		settings := form.ToSettings()
		before := setting.SessionPreferencesOf(settings)
		settings.Model = model
		settings.SessionOverrides = map[string]setting.Category{"default": {AccountID: "test", Model: model, ModelContextWindow: 200_000}}
		settings.SessionEdits = setting.Edits(before, setting.SessionPreferencesOf(settings))
		_, cmd := one.app.Update(sessionsettings.SaveMsg{Target: form, Settings: settings})
		runAppCommand(t, one.app, cmd)
		remoteJourneyUntil(t, shells, func() bool { return one.app.ActiveSession.Settings.Effective.Model == model })
	}
	press := func(code rune) {
		_, cmd := two.app.Update(tea.KeyPressMsg{Code: code})
		runAppCommand(t, two.app, cmd)
	}

	send("Keep the first prompt and answer verbatim")
	await("test-model")
	<-requests
	reconfigure("test-model-b")
	send("Continue with B")
	inline := func(app *App) bool {
		return len(app.agents.prompts) == 1 && app.agents.prompts[0].request.operation == conversation.ModelSwitchOperation && app.agents.prompts[0].inline
	}
	remoteJourneyUntil(t, shells, func() bool { return inline(one.app) && inline(two.app) })
	for _, shell := range shells {
		if shell.app.overlayHost.IsOpen(ui.OverlayAgentPrompt) || shell.app.overlayHost.IsOpen(ui.OverlayPreferenceConfirm) {
			t.Fatal("visible agent prompted outside its deck")
		}
	}
	if compactions.Load() != 0 || len(requests) != 0 {
		t.Fatal("a request was sent before the user chose")
	}
	paint := two.app.View().RenderContent()
	for _, want := range []string{"test-model-b", "Send a summary", "Send the whole chat", "Do not ask again", "Cancel"} {
		if !strings.Contains(paint, want) {
			t.Fatalf("missing %q in model switch dialog", want)
		}
	}
	press('w')
	if !inline(two.app) || len(requests) != 0 {
		t.Fatal("an unfocused choice answered the model switch")
	}
	press(tea.KeyEnter) // Open the pending deck without sending the draft.
	if !two.app.sessionDeckFocused() {
		t.Fatal("Enter did not focus the pending model switch")
	}
	press(tea.KeyTab) // Reader -> Do not ask again
	press(tea.KeySpace)
	if !strings.Contains(two.app.View().RenderContent(), "[x] Do not ask again") {
		t.Fatal("keyboard did not select Do not ask again in the deck")
	}
	press('w')
	if !inline(two.app) || len(requests) != 0 {
		t.Fatal("a choice key answered from the checkbox")
	}
	press(tea.KeyTab) // Do not ask again -> choices
	_, cmd := two.app.Update(tea.KeyPressMsg{Code: 'w', Text: "w"})
	runAppCommand(t, two.app, cmd)
	if two.app.issues.owner != nil {
		t.Fatalf("model switch decision failed: %+v", two.app.issues.owner.screen.Issue())
	}
	await("test-model-b")
	saved, _ := owner.ReadStartupSettings(t.Context())
	if saved.UI.ModelSwitchContext != setting.ModelSwitchKeep {
		t.Fatal("Send the whole chat did not persist")
	}
	if len(requests) != 1 {
		t.Fatalf("wrong number of requests after Send the whole chat: %d", len(requests))
	}
	b := <-requests
	for _, want := range []string{"Keep the first prompt and answer verbatim", "Exact answer from test-model", "Continue with B"} {
		if !strings.Contains(string(b.Raw), want) {
			t.Fatalf("verbatim input not sent: %q", want)
		}
	}
	if b.Model != "test-model-b" || two.app.ws.AppDefaults().UI.ModelSwitchContext != setting.ModelSwitchKeep || len(one.app.agents.prompts) != 0 {
		t.Fatal("switch outcome did not reach both windows")
	}

	reconfigure("test-model-c")
	send("Continue with C")
	await("test-model-c")
	if len(requests) != 1 || compactions.Load() != 0 || len(one.app.agents.prompts) != 0 || len(two.app.agents.prompts) != 0 {
		t.Fatal("the remembered choice prompted or compacted again")
	}
	c := <-requests
	if !strings.Contains(string(c.Raw), "Exact answer from test-model-b") {
		t.Fatal("remembered choice lost accepted context")
	}
}

func TestBackgroundModelSwitchMovesTheSameChoiceIntoAgentDeck(t *testing.T) {
	app := newPromptFamilyApp(t)
	wsOf(app).Logger = stubLogger{}
	questionDockSend(t, app, tea.WindowSizeMsg{Width: 120, Height: 40})
	app.switchToAgentView("beta")
	app.composer.input.SetInput("Draft in another agent")
	req := agentPromptRequest{kind: agentPromptConfirmation, agentID: "child-a", blockID: "model-switch", operation: conversation.ModelSwitchOperation, target: "another model"}
	app.enqueueAgentConfirmation(req)
	state := app.agents.prompt
	if state == nil || state.inline || !app.overlayHost.IsOpen(ui.OverlayAgentPrompt) || app.overlayHost.IsOpen(ui.OverlayPreferenceConfirm) {
		t.Fatal("background handoff did not use the normal agent window")
	}
	clickPresentedPromptText(t, app, "Do not ask again")
	if _, _, ok := presentedTextAt(app, "[x] Do not ask again"); !ok {
		t.Fatal("checkbox did not select before inspecting")
	}
	clickPresentedPromptText(t, app, "Inspect agent")
	if app.agents.prompt != nil || !state.inline || app.overlayHost.IsOpen(ui.OverlayAgentPrompt) || state.projection.deck.Active().Content != state.confirmation {
		t.Fatal("inspection did not move the retained screen into the deck")
	}
	if _, _, ok := presentedTextAt(app, "[x] Do not ask again"); !ok {
		t.Fatal("moving the prompt lost the remembered-choice checkbox")
	}
	if _, _, ok := presentedTextAt(app, "Inspect agent"); ok {
		t.Fatal("inline request still has the floating navigation action")
	}
}
