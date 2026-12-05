package viewmodel

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/internal/providersim"
	"crude/tui/screens/sessionsettings"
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
	app.Input.SetInput(question)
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
