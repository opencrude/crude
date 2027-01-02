package viewmodel

import (
	"encoding/json"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/agent/session"
	"crude/internal/providersim"
	"crude/tui/screens/shellheader"
	"crude/types/statuscenter"
)

func persistentShell(t *testing.T, model string) (remoteJourneyShell, string, <-chan providersim.Request) {
	t.Helper()
	server := providersim.New(t, providersim.WithModelCatalog(providersim.Codex, providersim.Model{ID: model, Persistent: true, ServiceTiers: []string{"priority"}}, providersim.Model{ID: "ordinary"}))
	requests := make(chan providersim.Request, 8)
	var started atomic.Bool
	server.Respond(func(r providersim.Request) providersim.Turn {
		requests <- r
		if strings.Contains(string(r.Raw), "WATCH_FOR_FEEDBACK") && started.CompareAndSwap(false, true) {
			return simulatedTool("sleep-one", "wait", map[string]any{"seconds": 45})
		}
		return simulatedAnswer("ok")
	})
	runtime := remoteJourneyRuntimeConfig(t, server.BaseURL(providersim.Codex), func(cfg *session.Config) {
		a := cfg.Accounts["test"]
		a.Connection.APIStandard = "codex"
		a.Label = "ChatGPT"
		cfg.Accounts["test"] = a
	})
	one := newRemoteJourneyShell(t, runtime, t.TempDir())
	app := one.app
	app.onboarding.trust.askedOwner = app.ws
	app.onboarding.trust.askedGen = app.workspaces.switchGen.Load()
	id := remoteJourneyCreate(t, one)
	paneJourneySize(app, 130, 34)
	app.setFocusInput()
	return one, id, requests
}

func TestPersistentHeaderAndSlashReachCodexOnly(t *testing.T) {
	one, id, requests := persistentShell(t, "test-model")
	app := one.app
	send := func(text string) {
		app.composer.input.SetInput(text)
		app.setFocusInput()
		rowJourneyKey(t, app, tea.KeyEnter)
	}
	check := func(want string, on bool) {
		t.Helper()
		generation := app.ws.AgentActivity(id).Status.TurnGeneration
		send("one task")
		select {
		case req := <-requests:
			var body struct {
				Reasoning struct {
					Effort string `json:"effort"`
				} `json:"reasoning"`
				Instructions string `json:"instructions"`
			}
			if err := json.Unmarshal(req.Raw, &body); err != nil || body.Reasoning.Effort != want || strings.Contains(string(req.Raw), "persistent_mode") != on {
				t.Fatalf("effort %q, persistent prompt=%v, want %q/%v", body.Reasoning.Effort, strings.Contains(string(req.Raw), "persistent_mode"), want, on)
			}
		case <-time.After(8 * time.Second):
			t.Fatal("no inference")
		}
		remoteJourneyUntil(t, []remoteJourneyShell{one}, func() bool {
			status := app.ws.AgentActivity(id).Status
			return status.TurnGeneration > generation && status.Phase == statuscenter.AgentCompleted
		})
	}
	clickAgentSelector(t, app, shellheader.EffortAction)
	chooseMenuItem(t, app, "High")
	app.composer.input.SetInput("unfinished draft")
	clickAgentSelector(t, app, shellheader.EffortAction)
	chooseMenuItem(t, app, "Persistent")
	if app.LastContextMenu == nil {
		t.Fatal("missing supported models")
	}
	if _, ok := contextMenuItem(app.LastContextMenu, "ordinary"); ok {
		t.Fatal("unsupported model offered")
	}
	chooseMenuItem(t, app, "test-model")
	app.paintShellFrame()
	if !strings.Contains(rowText(app, app.frameTopRow()), "∞ Persistent") || app.agentAccess(id) != "Manual" || app.composer.input.Value() != "unfinished draft" {
		t.Fatal(rowText(app, app.frameTopRow()))
	}
	check("disabled", true)
	send("/persistent")
	app.paintShellFrame()
	if strings.Contains(rowText(app, app.frameTopRow()), "∞") { // the path of the folder has the name of this test
		t.Fatal("mode stayed on")
	}
	check("high", false)
	send("/persistent")
	if app.LastContextMenu == nil {
		t.Fatal("missing picker after ordinary turn")
	}
	chooseMenuItem(t, app, "test-model")
	paneJourneySize(app, 42, 18)
	app.paintShellFrame()
	if !strings.Contains(rowText(app, app.frameTopRow()), "∞") {
		t.Fatal("compact mode invisible", rowText(app, app.frameTopRow()))
	}
}

func TestPersistentVisualAcceptance(t *testing.T) {
	if os.Getenv("CRUDE_VISUAL_PERSISTENT") != "1" {
		t.Skip("requires tuishot")
	}
	sh, _, _ := persistentShell(t, "test-model")
	sh.app.Tree.Visible = false
	model := &persistentVisual{App: sh.app}
	program := tea.NewProgram(model, tea.WithWidthMethod(ansi.GraphemeWidth))
	sh.app.SetProgram(program)
	if _, err := program.Run(); err != nil {
		t.Fatal(err)
	}
}

type persistentVisual struct{ captureShell }

func (m *persistentVisual) Init() tea.Cmd { return tickCmd() }

func (m *persistentVisual) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if k, ok := msg.(tea.KeyPressMsg); ok && k.Code == tea.KeyF9 {
		return m, tea.Quit
	}
	_, cmd := m.App.Update(msg)
	return m, cmd
}

func TestPersistentRestWakesForSteering(t *testing.T) {
	one, id, requests := persistentShell(t, "test-model")
	app := one.app
	send := func(text string) {
		app.composer.input.SetInput(text)
		app.setFocusInput()
		rowJourneyKey(t, app, tea.KeyEnter)
	}
	send("/persistent")
	chooseMenuItem(t, app, "test-model")
	send("WATCH_FOR_FEEDBACK")
	remoteJourneyUntil(t, []remoteJourneyShell{one}, func() bool { return app.ws.AgentActivity(id).Status.Detail == "Resting" })
	status := app.ws.AgentActivity(id).Status
	if len(requests) != 1 {
		t.Fatal("unexpected requests during rest")
	}
	<-requests
	send("KEEP_THE_ORIGINAL_TASK")
	remoteJourneyUntil(t, []remoteJourneyShell{one}, func() bool { return len(requests) > 0 })
	next := <-requests
	if !strings.Contains(string(next.Raw), "KEEP_THE_ORIGINAL_TASK") || !strings.Contains(string(next.Raw), "WATCH_FOR_FEEDBACK") || !strings.Contains(string(next.Raw), "persistent_mode") {
		t.Fatal("same-turn steering or mode was lost")
	}
	remoteJourneyUntil(t, []remoteJourneyShell{one}, func() bool { return app.ws.AgentActivity(id).Status.Phase == statuscenter.AgentCompleted })
	if app.ws.AgentActivity(id).Status.TurnGeneration != status.TurnGeneration {
		t.Fatal("steering started a second turn")
	}
}

func TestPersistentRequiresExplicitEligibleRoute(t *testing.T) {
	one, id, requests := persistentShell(t, "supported-model")
	app := one.app
	pick := func() {
		t.Helper()
		app.composer.input.SetInput("/persistent keep this text")
		app.setFocusInput()
		rowJourneyKey(t, app, tea.KeyEnter)
		if app.LastContextMenu == nil || app.composer.input.Value() != "keep this text" {
			t.Fatal("picker lost the rest of the draft")
		}
		if item, ok := contextMenuItem(app.LastContextMenu, "supported-model"); !ok || item.Detail != "Switch and enable" {
			t.Fatal("switch not explicit")
		}
	}
	pick()
	rowJourneyKey(t, app, tea.KeyEscape)
	if got := app.ws.AgentModelIdentity(id); got.ModelID != "test-model" || persistentSelected(app.ActiveSession, got) {
		t.Fatal("cancel changed the route")
	}
	pick()
	chooseMenuItem(t, app, "supported-model")
	if got := app.ws.AgentModelIdentity(id); got.ModelID != "supported-model" || !persistentSelected(app.ActiveSession, got) {
		t.Fatal("eligible model not applied", got.ModelID)
	}
	clickAgentSelector(t, app, shellheader.ModelAction)
	remoteJourneyUntil(t, []remoteJourneyShell{one}, func() bool { return strings.Contains(menuLabels(app.LastContextMenu), "ordinary") })
	chooseMenuItem(t, app, "ordinary")
	if got := app.ws.AgentModelIdentity(id); got.ModelID != "ordinary" || persistentSelected(app.ActiveSession, got) || len(requests) != 0 || app.agentAccess(id) != "Manual" {
		t.Fatal("model selection started inference, changed access or retained Persistent on the wrong model")
	}
}

// A proxy can serve Responses without offering ChatGPT's signed-in catalog.
// Crude must keep the actual connection and effort, not send a made-up value.
func TestPersistentProxyKeepsModelAndEffort(t *testing.T) {
	server := providersim.New(t)
	requests := make(chan providersim.Request, 8)
	server.Respond(func(r providersim.Request) providersim.Turn { requests <- r; return simulatedAnswer("done") })
	runtime := remoteJourneyRuntimeConfig(t, server.BaseURL(providersim.Responses), func(cfg *session.Config) {
		a := cfg.Accounts["test"]
		a.ProviderID = "proxy"
		a.Connection.APIStandard = "openai-responses"
		a.Label = "Proxy"
		cfg.Accounts["test"] = a
	})
	one := newRemoteJourneyShell(t, runtime, t.TempDir())
	app := one.app
	app.onboarding.trust.askedOwner = app.ws
	app.onboarding.trust.askedGen = app.workspaces.switchGen.Load()
	id := remoteJourneyCreate(t, one)
	paneJourneySize(app, 130, 34)
	app.setFocusInput()
	clickAgentSelector(t, app, shellheader.EffortAction)
	chooseMenuItem(t, app, "High")
	app.composer.input.SetInput("unfinished draft")
	clickAgentSelector(t, app, shellheader.EffortAction)
	chooseMenuItem(t, app, "Persistent")
	check := func(on bool) {
		t.Helper()
		app.paintShellFrame()
		got := app.ws.AgentModelIdentity(id)
		if got.AccountID != "test" || got.ModelID != "test-model" || persistentSelected(app.ActiveSession, got) != on || strings.Contains(rowText(app, app.frameTopRow()), "∞ Persistent") != on || app.agentAccess(id) != "Manual" {
			t.Fatalf("Persistent=%v not reflected for proxy: %s", on, rowText(app, app.frameTopRow()))
		}
		if app.composer.input.Value() != "unfinished draft" || app.LastContextMenu != nil || len(requests) != 0 {
			t.Fatal("mode change damaged the draft, sent a request or opened an unrelated account picker")
		}
		generation := app.ws.AgentActivity(id).Status.TurnGeneration
		app.setFocusInput()
		rowJourneyKey(t, app, tea.KeyEnter)
		select {
		case req := <-requests:
			var body struct {
				Reasoning struct {
					Effort string `json:"effort"`
				} `json:"reasoning"`
				Model string `json:"model"`
			}
			if err := json.Unmarshal(req.Raw, &body); err != nil || body.Model != "test-model" || body.Reasoning.Effort != "high" || strings.Contains(string(req.Raw), "persistent_mode") != on {
				t.Fatalf("Persistent=%v: model %q, effort %q, guidance=%v", on, body.Model, body.Reasoning.Effort, strings.Contains(string(req.Raw), "persistent_mode"))
			}
		case <-time.After(8 * time.Second):
			t.Fatal("no inference")
		}
		remoteJourneyUntil(t, []remoteJourneyShell{one}, func() bool {
			status := app.ws.AgentActivity(id).Status
			return status.TurnGeneration > generation && status.Phase == statuscenter.AgentCompleted
		})
	}
	check(true)
	app.composer.input.SetInput("/persistent unfinished draft")
	app.setFocusInput()
	rowJourneyKey(t, app, tea.KeyEnter)
	check(false)
}
