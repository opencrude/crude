package viewmodel

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/agent/session"
	"crude/internal/providersim"
	"crude/tui/screens/shellheader"
	"crude/tui/ui"
	"crude/types/setting"
)

func clickAgentSelector(t *testing.T, app *App, action string) {
	t.Helper()
	app.paintShellFrame()
	r := app.headerActionRect(action)
	if r.Empty() {
		t.Fatalf("no %s on header %q", action, rowText(app, app.frameTopRow()))
	}
	rowJourneyClick(t, app, r.X+r.W-1, r.Y+r.H/2, tea.MouseLeft)
	if app.LastContextMenu == nil {
		t.Fatalf("%s did not open: %s", action, shellText(app))
	}
}

func TestAgentHeaderSelectsAccountModelAndEffort(t *testing.T) {
	server := providersim.New(t, providersim.WithCredentialModels(providersim.Chat, "team-secret", providersim.Model{ID: "team-small"}, providersim.Model{ID: "team-large"}), providersim.WithCredentialModels(providersim.Chat, "test", providersim.Model{ID: "test-model"}))
	requests := make(chan providersim.Request, 2)
	server.Respond(func(r providersim.Request) providersim.Turn { requests <- r; return simulatedAnswer("ok") })
	runtime := remoteJourneyRuntimeConfig(t, server.BaseURL(providersim.Chat), func(cfg *session.Config) {
		a := cfg.Accounts["test"]
		a.Label = "Home"
		cfg.Accounts["test"] = a
		a.ID, a.Label, a.APIKey = "work", "Office", "team-secret"
		cfg.Accounts["work"] = a
	})
	root := t.TempDir()
	one := newRemoteJourneyShell(t, runtime, root)
	app := one.app
	app.onboarding.trust.askedOwner = app.ws
	app.onboarding.trust.askedGen = app.workspaces.switchGen.Load()
	other := remoteJourneyCreate(t, one)
	id := remoteJourneyCreate(t, one)
	peer := newRemoteJourneyShell(t, runtime, root)
	app.composer.input.SetInput("unsent text")
	paneJourneySize(app, 140, 36)
	openModels := func() {
		clickAgentSelector(t, app, shellheader.AccountAction)
		chooseMenuItem(t, app, "Office")
		remoteJourneyUntil(t, []remoteJourneyShell{one}, func() bool { return strings.Contains(ansi.Strip(app.View().RenderContent()), "team-large") })
		if paint := ansi.Strip(app.View().RenderContent()); strings.Contains(paint, "team-secret") {
			t.Fatalf("the menu shows a key: %s", paint)
		}
	}
	openModels()
	rowJourneyKey(t, app, tea.KeyEsc)
	rowJourneyKey(t, app, tea.KeyEsc)
	if app.ws.AgentModelIdentity(id).AccountID != "test" {
		t.Fatal("cancelling the model selection changed accounts")
	}
	openModels()
	_, cmd := app.Update(tea.PasteMsg{Content: "large"})
	runAppCommand(t, app, cmd)
	rowJourneyKey(t, app, tea.KeyEnter)
	if got := app.ws.AgentModelIdentity(id); got.AccountID != "work" || got.ModelID != "team-large" {
		t.Fatalf("filtered selection = %+v; %s", got, shellText(app))
	}
	clickAgentSelector(t, app, shellheader.EffortAction)
	chooseMenuItem(t, app, "High")
	remoteJourneyUntil(t, []remoteJourneyShell{one, peer}, func() bool {
		got := peer.app.ws.AgentModelIdentity(id)
		return got.AccountID == "work" && got.ModelID == "team-large" && got.ThinkingEffort == "high"
	})
	app.paintShellFrame()
	if got := app.ws.AgentModelIdentity(other); got.AccountID != "test" || got.ModelID != "test-model" || got.ThinkingEffort != "" {
		t.Fatalf("other root changed: %+v", got)
	}
	if app.composer.input.Value() != "unsent text" || !strings.Contains(rowText(app, app.frameTopRow()), "Office") {
		t.Fatal("lost draft or stale header")
	}
	app.setFocusInput()
	rowJourneyKey(t, app, tea.KeyEnter)
	remoteJourneyUntil(t, []remoteJourneyShell{one, peer}, func() bool { return len(requests) > 0 && !app.ws.AgentTurnActive(id) })
	r := <-requests
	var body map[string]any
	if err := json.Unmarshal(r.Raw, &body); err != nil || r.Model != "team-large" || r.Header.Get("Authorization") != "Bearer team-secret" || body["reasoning_effort"] != "high" {
		t.Fatalf("request did not follow selection: model=%s effort=%v err=%v", r.Model, body["reasoning_effort"], err)
	}
	clickAgentSelector(t, app, shellheader.EffortAction)
	chooseMenuItem(t, app, "Default")
	clickAgentSelector(t, app, shellheader.AccountAction)
	chooseMenuItem(t, app, "Use default connection")
	if got := app.ws.AgentModelIdentity(id); got.ModelID != "test-model" || got.AccountID != "test" || got.ThinkingEffort != "" {
		t.Fatalf("did not restore inheritance: %+v", got)
	}
}

func TestAgentHeaderAccessScopedAndConfirmed(t *testing.T) {
	runtime := remoteJourneyRuntime(t, "http://127.0.0.1:1")
	root := t.TempDir()
	one := newRemoteJourneyShell(t, runtime, root)
	app := one.app
	app.onboarding.trust.askedOwner = app.ws
	app.onboarding.trust.askedGen = app.workspaces.switchGen.Load()
	other := remoteJourneyCreate(t, one)
	id := remoteJourneyCreate(t, one)
	peer := newRemoteJourneyShell(t, runtime, root)
	paneJourneySize(app, 120, 32)
	app.composer.input.SetInput("my draft")
	selectMode := func(label string) {
		clickAgentSelector(t, app, shellheader.AccessAction)
		chooseMenuItem(t, app, label)
	}
	check := func(want string) {
		t.Helper()
		remoteJourneyUntil(t, []remoteJourneyShell{one, peer}, func() bool { return app.agentAccess(id) == want && peer.app.agentAccess(id) == want })
		app.paintShellFrame()
		if app.agentAccess(other) != "Manual" || app.composer.input.Value() != "my draft" || !strings.Contains(rowText(app, app.frameTopRow()), want) {
			t.Fatalf("access leaked or not displayed: %s", shellText(app))
		}
	}
	selectMode("Auto Review")
	check("Auto Review")
	if app.ws.LoadAppSettings().Safety.AutoPermission.Enabled == "on" {
		t.Fatal("session choice affected other agents")
	}
	selectMode("Full Access")
	if app.ws.YoloForAgent(id) || app.sessionDecisionPending() || app.overlayHost.Window(fullAccessOverlay) == nil {
		t.Fatal("Full Access must wait in a modal, not the session deck")
	}
	app.forceFrame()
	warning := ui.ConfirmPromptWarning.Icon(app.rootHost.Tokens().NerdFont())
	if frame := ansi.Strip(app.View().RenderContent()); !strings.Contains(frame, warning+"  Enable Full Access for this session?") {
		t.Fatalf("Full Access should show a warning, not an error:\n%s", frame)
	}
	rowJourneyKey(t, app, tea.KeyEsc)
	check("Auto Review")
	selectMode("Full Access")
	rowJourneyKey(t, app, tea.KeyEnter)
	check("Auto Review")
	selectMode("Full Access")
	rowJourneyKey(t, app, tea.KeyLeft)
	_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, app, cmd)
	check("Full Access")
	selectMode("Manual")
	check("Manual")
	if app.ws.YoloForAgent(id) {
		t.Fatal("Manual left YOLO enabled")
	}
	selectMode("Use workspace setting")
	remoteJourneyUntil(t, []remoteJourneyShell{one, peer}, func() bool {
		return app.ws.ReviewOverrideForAgent(id) == "" && peer.app.ws.ReviewOverrideForAgent(id) == ""
	})
	check("Manual")
}

func TestAgentHeaderCompactAndStaleChoice(t *testing.T) {
	app := newFullTestApp(t)
	wsOf(app).Logger = stubLogger{}
	id := addBackendTestOrchestrator(t, app)
	other := addBackendTestOrchestrator(t, app)
	t.Cleanup(wsOf(app).CloseAllSessions)
	app.switchToAgentView(id)
	for _, width := range []int{54, 36} {
		paneJourneySize(app, width, 18)
		clickAgentSelector(t, app, shellheader.AgentAction)
		chooseMenuItem(t, app, "Reasoning effort")
		if app.LastContextMenu == nil || app.LastContextMenu.Title != "Reasoning effort" {
			t.Fatal("compact effort picker missing")
		}
		rowJourneyKey(t, app, tea.KeyEsc)
	}
	paneJourneySize(app, 144, 36)
	clickAgentSelector(t, app, shellheader.EffortAction)
	stale := menuRow(t, app.LastContextMenu.Sections[0], "High")
	app.activateAgentWindowTab(other)
	app.paintShellFrame()
	stale.Action()
	if app.LastContextMenu != nil || app.menus.command != nil {
		t.Fatal("a stale selection could edit another session")
	}
	openEditorTabs(t, app, "main.go")
	app.paintShellFrame()
	for _, action := range []string{shellheader.AccessAction, shellheader.ModelAction, shellheader.EffortAction, shellheader.AccountAction, shellheader.AgentAction} {
		if !app.headerActionRect(action).Empty() {
			t.Fatalf("editor inherited %s", action)
		}
	}
	if app.overlayHost.IsOpen(ui.OverlayContextMenu) {
		t.Fatal("stale popup remains")
	}
}

// Change a running child's effort through a connected shell while its first
// request is still in flight. Its next request, not the parent, must change.
func TestAgentHeaderLiveChildSelection(t *testing.T) {
	var rootCalls, childCalls atomic.Int32
	var parent atomic.Value
	next := make(chan providersim.Request, 2)
	gate := providersim.NewGate()
	server := providersim.New(t, providersim.WithModels(providersim.Chat, "test-model", "child-model"))
	server.Respond(func(r providersim.Request) providersim.Turn {
		if r.Model == "child-model" {
			if childCalls.Add(1) == 1 {
				return simulatedTool("child-report", "publish_report", map[string]any{"recipient_ids": []string{parent.Load().(string)}, "kind": "final", "summary": "done", "body": "done"}).WithGate(gate)
			}
			next <- r
		} else if rootCalls.Add(1) == 1 {
			return simulatedTool("spawn", "agent_start", map[string]string{"description": "Check one fact.", "category": "researcher", "isolation": "shared"})
		}
		return simulatedAnswer("done")
	})
	runtime := remoteJourneyRuntimeConfig(t, server.BaseURL(providersim.Chat), func(cfg *session.Config) {
		profile := cfg.Agents.Profiles["default"]
		profile.MultiAgent = new(true)
		profile.Categories[session.CategoryResearcher] = session.CategoryConfig{AccountID: "test", Model: "child-model", ThinkingEffort: "low", ModelSupportsTools: true}
		cfg.Agents.Enabled = true
		cfg.Agents.Profiles["default"] = profile
	})
	one := newRemoteJourneyShell(t, runtime, t.TempDir())
	defer gate.Release()
	app := one.app
	app.onboarding.trust.askedOwner = app.ws
	app.onboarding.trust.askedGen = app.workspaces.switchGen.Load()
	root := remoteJourneyCreate(t, one)
	parent.Store(root)
	paneJourneySize(app, 150, 38)
	shells := []remoteJourneyShell{one}
	app.ws.SetYoloForAgent(root, true)
	remoteJourneyUntil(t, shells, func() bool { return app.ws.YoloForAgent(root) })
	app.composer.input.SetInput("delegate this check")
	app.setFocusInput()
	rowJourneyKey(t, app, tea.KeyEnter)
	var child string
	remoteJourneyUntil(t, shells, func() bool {
		children := app.ws.AgentMgr().Node(root).Children
		if len(children) == 0 || childCalls.Load() == 0 {
			return false
		}
		child = children[0].ID
		return app.ws.AgentModelIdentity(child).ModelID == "child-model" && children[0].IsActive()
	})
	app.restoreAgent(child)
	clickAgentSelector(t, app, shellheader.EffortAction)
	chooseMenuItem(t, app, "High")
	remoteJourneyUntil(t, shells, func() bool { return app.ws.AgentMgr().Node(child).PendingConnection.ThinkingEffort == "high" })
	app.paintShellFrame()
	if got := paneJourneyText(app, app.headerActionRect(shellheader.EffortAction)); !strings.Contains(got, "High") || app.ws.AgentModelIdentity(root).ThinkingEffort != "" {
		t.Fatalf("child selection leaked: %q", got)
	}
	gate.Release()
	remoteJourneyUntil(t, shells, func() bool { return len(next) > 0 && app.ws.AgentMgr().Node(child).IsCompleted() })
	var body map[string]any
	if err := json.Unmarshal((<-next).Raw, &body); err != nil || body["reasoning_effort"] != "high" {
		t.Fatalf("child effort: %v, %v", body["reasoning_effort"], err)
	}
	// Completion can archive the tab and return focus to the parent.
	app.restoreAgent(child)
	app.activateAgentWindowTab(child)
	app.paintShellFrame()
	if app.activeAgentTabID() != child || !app.headerActionRect(shellheader.EffortAction).Empty() || !strings.Contains(rowText(app, app.frameTopRow()), "child-model") {
		t.Fatalf("completed child must show its producing model without a selector: active=%q child=%q header=%s", app.activeAgentTabID(), child, rowText(app, app.frameTopRow()))
	}
}

func TestAgentHeaderLongChoicesAndTouch(t *testing.T) {
	runtime := remoteJourneyRuntimeConfig(t, "http://127.0.0.1:1", func(cfg *session.Config) {
		a := cfg.Accounts["test"]
		a.Label = strings.Repeat("Account name ", 10)
		cfg.Accounts["test"] = a
		profile := cfg.Agents.Profiles["default"]
		main := profile.Categories["default"]
		main.Model = strings.Repeat("long-model-", 10) + "1"
		profile.Categories["default"] = main
		cfg.Safety.AutoPermission.Enabled = "on"
	})
	one := newRemoteJourneyShell(t, runtime, t.TempDir())
	app := one.app
	app.onboarding.trust.askedOwner = app.ws
	app.onboarding.trust.askedGen = app.workspaces.switchGen.Load()
	id := remoteJourneyCreate(t, one)
	paneJourneySize(app, 122, 28)
	if app.agentAccess(id) != "Auto Review" {
		t.Fatal("header ignored inherited access")
	}
	for _, action := range []string{shellheader.AccessAction, shellheader.AccountAction, shellheader.ModelAction, shellheader.EffortAction} {
		if r := app.headerActionRect(action); r.Empty() || r.X+r.W >= app.width {
			t.Fatalf("missing %s: %s", action, rowText(app, app.frameTopRow()))
		}
	}
	hostOnBrowser(t, app)
	// A narrow phone, tall enough for the reading rows and four choices.
	paneJourneySize(app, 40, 36)
	useFinger(t, app, true)
	clickAgentSelector(t, app, shellheader.AgentAction)
	paint := ansi.Strip(app.View().RenderContent())
	if !strings.Contains(paint, "Reasoning effort") || !strings.Contains(paint, "Account") {
		t.Fatalf("phone menu lost its labels:\n%s", paint)
	}
	rowJourneyKey(t, app, tea.KeyEsc)
	runAppCommand(t, app, app.executePaletteCommand(shellheader.AgentAction))
	if app.LastContextMenu == nil || app.LastContextMenu.Title != "Agent" {
		t.Fatal("Agent Controls did not open the same menu")
	}
}

func TestAgentHeaderDismissedCatalogAndCustomModel(t *testing.T) {
	one := newRemoteJourneyShell(t, remoteJourneyRuntime(t, "http://127.0.0.1:1"), t.TempDir())
	app := one.app
	app.onboarding.trust.askedOwner = app.ws
	app.onboarding.trust.askedGen = app.workspaces.switchGen.Load()
	id := remoteJourneyCreate(t, one)
	paneJourneySize(app, 130, 32)
	// The answer comes when another menu is open.
	runAppCommand(t, app, app.openAgentSelector(shellheader.ActionMsg{Action: shellheader.ModelAction, TargetID: "agent:" + id}))
	models := app.LastContextMenu
	rowJourneyKey(t, app, tea.KeyEsc)
	clickAgentSelector(t, app, shellheader.EffortAction)
	menu := app.LastContextMenu
	remoteJourneyUntil(t, []remoteJourneyShell{one}, func() bool { return strings.Contains(menuLabels(models), "Try again") })
	if app.LastContextMenu != menu || menu.Title != "Reasoning effort" {
		t.Fatal("late catalog replaced the effort dropdown")
	}
	rowJourneyKey(t, app, tea.KeyEsc)
	clickAgentSelector(t, app, shellheader.ModelAction)
	remoteJourneyUntil(t, []remoteJourneyShell{one}, func() bool {
		paint := ansi.Strip(app.View().RenderContent())
		return strings.Contains(paint, "Cannot load models") && strings.Contains(paint, "Try again")
	})
	chooseMenuItem(t, app, "Enter model ID…")
	if app.TextPrompt == nil || !app.TextPrompt.HumanOnly {
		t.Fatal("missing model input")
	}
	_, next := app.Update(tea.PasteMsg{Content: "local/custom-model"})
	runAppCommand(t, app, next)
	rowJourneyKey(t, app, tea.KeyEnter)
	if got := app.ws.AgentModelIdentity(id); got.ModelID != "local/custom-model" || got.AccountID != "test" {
		t.Fatalf("custom model was not selected: %+v", got)
	}
}

func TestAgentHeaderModelRatesAndCapabilityFilter(t *testing.T) {
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, "http://127.0.0.1:1"), t.TempDir())
	app := shell.app
	app.onboarding.trust.askedOwner = app.ws
	app.onboarding.trust.askedGen = app.workspaces.switchGen.Load()
	id := remoteJourneyCreate(t, shell)
	app.Theme.Tree.Config.UseNerdFont = new(false)
	app.rootHost.SetTheme(app.Theme)
	for _, w := range []int{38, 120} {
		paneJourneySize(app, w, 26)
		// The last answer of the account shows at once.
		app.agents.models = map[string][]setting.ModelEntry{"test": modelPickerFixtureModels()}
		app.openAgentSelector(shellheader.ActionMsg{Action: shellheader.ModelAction, TargetID: "agent:" + id})
		if app.agents.headerMenu == nil || app.LastContextMenu == nil || app.LastContextMenu.Title != "Model" {
			t.Fatalf("width %d: model picker did not open", w)
		}
		paint := ansi.Strip(app.View().RenderContent())
		for _, want := range []string{"Studio Reasoner", "test-model", "Cache/1M", "$0.20"} {
			if !strings.Contains(paint, want) {
				t.Fatalf("width %d: missing %q in\n%s", w, want, paint)
			}
		}
		_, cmd := app.Update(tea.PasteMsg{Content: "audio"})
		runAppCommand(t, app, cmd)
		paint = ansi.Strip(app.View().RenderContent())
		for _, want := range []string{"Northstar", "$8", "$40", "$0.025", "Aud"} {
			if !strings.Contains(paint, want) {
				t.Fatalf("width %d: filtered model missing %q in\n%s", w, want, paint)
			}
		}
		if strings.Contains(paint, "Studio Reasoner") || app.ws.AgentModelIdentity(id).ModelID != "test-model" {
			t.Fatalf("width %d: filtering did not isolate the visible choice or changed the saved model", w)
		}
		if w == 38 {
			rowJourneyKey(t, app, tea.KeyEsc)
			rowJourneyKey(t, app, tea.KeyEsc)
			continue
		}
		rowJourneyKey(t, app, tea.KeyEnter)
		if got := app.ws.AgentModelIdentity(id).ModelID; got != "northstar/northstar-multimodal-instruct-2026-12" {
			t.Fatalf("selected model ID = %q", got)
		}
	}
}

func TestAgentHeaderShieldsAndCheckedModel(t *testing.T) {
	models := []string{"beam"}
	for i := range 34 {
		models = append(models, fmt.Sprintf("other-model-%02d", i))
	}
	models = append(models, "test-model")
	server := providersim.New(t, providersim.WithModels(providersim.Chat, models...))
	runtime := remoteJourneyRuntimeConfig(t, server.BaseURL(providersim.Chat), func(cfg *session.Config) {
		a := cfg.Accounts["test"]
		a.Label = "Proxy"
		cfg.Accounts["test"] = a
		cfg.Safety.AutoPermission.Enabled = "on"
	})
	one := newRemoteJourneyShell(t, runtime, t.TempDir())
	app := one.app
	app.onboarding.trust.askedOwner = app.ws
	app.onboarding.trust.askedGen = app.workspaces.switchGen.Load()
	remoteJourneyCreate(t, one)
	paneJourneySize(app, 130, 27)
	for _, nerd := range []bool{true, false} {
		app.Theme.Tree.Config.UseNerdFont = &nerd
		app.rootHost.SetTheme(app.Theme)
		clickAgentSelector(t, app, shellheader.AccessAction)
		header := paneJourneyText(app, app.headerActionRect(shellheader.AccessAction))
		if !strings.Contains(header, "Auto Review") || strings.Contains(header, "\U000f0565") != nerd {
			t.Fatalf("wrong access shield: %q", header)
		}
		paint := ansi.Strip(app.View().RenderContent())
		for _, shield := range []string{"\U000f099d", "\U000f0565", "\U000f099e"} {
			if strings.Contains(paint, shield) != nerd {
				t.Fatalf("wrong shield set with Nerd Font=%v:\n%s", nerd, paint)
			}
		}
		rowJourneyKey(t, app, tea.KeyEsc)
		clickAgentSelector(t, app, shellheader.ModelAction)
		remoteJourneyUntil(t, []remoteJourneyShell{one}, func() bool { return len(app.agents.models) > 0 })
		paint = ansi.Strip(app.View().RenderContent())
		selected := false
		for _, row := range strings.Split(paint, "\n")[2:] {
			if at := strings.Index(row, "test-model"); at >= 0 && strings.Index(row, ui.CheckIcon.ForFont(nerd)) > at {
				selected = true
			}
		}
		if !selected {
			t.Fatalf("selected model or its right check is offscreen:\n%s", paint)
		}
		rowJourneyKey(t, app, tea.KeyEsc)
	}
}
