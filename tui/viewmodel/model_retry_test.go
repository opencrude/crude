package viewmodel

import (
	"encoding/json"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/agent/session"
	"crude/core/coreprotocol"
	"crude/internal/providersim"
	"crude/tui/screens/sessionsettings"
	"crude/tui/ui"
	"crude/types/control"
	"crude/types/setting"
)

func TestConnectedSessionSettingsReplacePendingProviderRetry(t *testing.T) {
	const question = "Resume this turn on the new model."
	const answer = "Answered on the replacement model."
	server := providersim.New(t)
	server.Respond(func(r providersim.Request) providersim.Turn {
		if r.Model == "test-model" {
			return providersim.HTTPError(providersim.RateLimit).WithRetryHint(providersim.RetryAfterSeconds(120))
		}
		return simulatedAnswer(answer)
	})
	runtime := remoteJourneyRuntime(t, server.BaseURL(providersim.Chat))
	shell := newRemoteJourneyShell(t, runtime, t.TempDir())
	id := remoteJourneyCreate(t, shell)
	app := shell.app
	app.composer.input.SetInput(question)
	app.setFocusInput()
	_, submit := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, app, submit)
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		return strings.Contains(app.View().RenderContent(), "Retrying request")
	})

	app.openSessionSettings()
	form := app.sessionSettings()
	settings := form.ToSettings()
	before := setting.SessionPreferencesOf(settings)
	settings.SessionOverrides = map[string]setting.Category{"default": {Model: "test-model-b"}}
	settings.SessionEdits = setting.Edits(before, setting.SessionPreferencesOf(settings))
	_, save := app.Update(sessionsettings.SaveMsg{Target: form, Settings: settings})
	runAppCommand(t, app, save)
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		paint := app.View().RenderContent()
		return !app.ws.AgentTurnActive(id) && strings.Contains(paint, answer) && !strings.Contains(paint, "Retrying request")
	})

	requests := server.Requests()
	if len(requests) != 2 || requests[0].Model != "test-model" || requests[1].Model != "test-model-b" ||
		!strings.Contains(string(requests[1].Raw), question) {
		t.Fatalf("the connected shell did not continue its original request on the new model: %v requests", len(requests))
	}
}

func TestConnectedSessionSettingsApplyAutoWhileATurnIsRunning(t *testing.T) {
	first := providersim.NewGate()
	defer first.Release()
	server := providersim.New(t)
	server.Respond(func(r providersim.Request) providersim.Turn {
		if r.Index == 1 {
			return providersim.CallTools(providersim.ToolCall{ID: "plan-check", Name: "get_plan", Arguments: "{}"}).WithoutUsage().WithGate(first)
		}
		return simulatedAnswer("Checked the plan.")
	})
	runtime := remoteJourneyRuntimeConfig(t, server.BaseURL(providersim.Chat), func(cfg *session.Config) {
		profile := cfg.Agents.Profiles["default"]
		main := profile.Categories[session.CategoryDefault]
		percent := 80
		main.ContextCompactionPercent = &percent
		profile.Categories[session.CategoryDefault] = main
		cfg.Agents.Profiles["default"] = profile
	})
	root := t.TempDir()
	one := newRemoteJourneyShell(t, runtime, root)
	id := remoteJourneyCreate(t, one)
	two := newRemoteJourneyShell(t, runtime, root)
	shells := []remoteJourneyShell{one, two}

	app := one.app
	app.composer.input.SetInput("Check the plan.")
	app.setFocusInput()
	_, submit := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, app, submit)
	remoteJourneyUntil(t, shells, func() bool {
		return app.ws.AgentTurnActive(id) && len(server.Requests()) == 1
	})

	runAppCommand(t, app, app.executeSlashCommand("/settings"))
	invoke := func(suffix string, op ui.ControlOperation) {
		t.Helper()
		in, descriptor, node := invokeDeckControl(t, one, suffix, op)
		result := requestShellForTest(t, runtime, shells, one, "shell.control", in, func(e *coreprotocol.ControlEnvelope) {
			e.Descriptor = descriptor
			e.Descriptor.ID = "shell.control"
			e.Request.Target.ResourceID = in.ComponentID
			e.Request.Target.SessionID = node.Target.SessionID
			e.Request.Preconditions = control.Preconditions{Revision: &node.Revision, OpenEpoch: &node.OpenEpoch}
		})
		if result.State != control.Applied {
			t.Fatalf("%s: %+v", suffix, result)
		}
	}
	invoke("session-settings/form/default", ui.ControlOperation{Verb: "activate"})
	invoke("session-settings/form/context-compaction-percent", ui.ControlOperation{Verb: "set_value", Value: json.RawMessage(`"Auto"`)})
	invoke("session-settings/actions/apply", ui.ControlOperation{Verb: "activate"})
	form := app.sessionSettings()
	save := form.HandleAction(ui.EventContext{}, ui.Action{ID: "session-settings.save"})
	if save.Cmd == nil {
		t.Fatal("the Settings deck did not offer to save")
	}
	_, cmd := app.Update(save.Cmd())
	runAppCommand(t, app, cmd)
	remoteJourneyUntil(t, shells, func() bool {
		for _, shell := range shells {
			owner := shell.app.ws.SessionForAgent(id)
			if owner == nil || owner.Settings == nil {
				return false
			}
			choice := owner.Settings.Effective.Agents.Categories["default"].ContextCompactionPercent
			if choice == nil || *choice != setting.AutomaticCompaction {
				return false
			}
		}
		return true
	})
	if !app.ws.AgentTurnActive(id) || len(server.Requests()) != 1 {
		t.Fatal("the save cancelled or replaced the request in flight")
	}
	first.Release()
	remoteJourneyUntil(t, shells, func() bool {
		return !app.ws.AgentTurnActive(id) && len(server.Requests()) == 2
	})
}
