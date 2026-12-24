package viewmodel

import (
	"context"
	"os"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/agent/provider"
	"crude/core/shellport"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/ui"
	"crude/types/setting"
)

// TestOpenRouterRoutingNativeCapture mounts the real Settings shell using a
// fixed account and model catalog. Set CRUDE_VISUAL_OPENROUTER_ROUTING=1.
// F2 opens the account, F3 opens routing with Rules for focused, F9 exits.
func TestOpenRouterRoutingNativeCapture(t *testing.T) {
	if os.Getenv("CRUDE_VISUAL_OPENROUTER_ROUTING") != "1" {
		t.Skip("requires tuishot")
	}
	app := newFullTestApp(t)
	ws := wsOf(app)
	ws.RootPath = t.TempDir()
	ws.Logger = stubLogger{}
	connection := provider.CloneTemplate(provider.DefaultTemplates()["openrouter"])
	connection.OpenRouter = &provider.OpenRouterRouting{
		Default: provider.OpenRouterRule{
			Only: []string{"deepinfra", "novita"}, Order: []string{"deepinfra", "novita"},
			DataCollection: "deny", MaxInputPrice: new(1.75),
		},
		Models: map[string]provider.OpenRouterRule{
			"northstar/northstar-multimodal-instruct-2026-12": {
				Only: []string{"deepinfra"}, ZDR: true, MaxInputPrice: new(0.75),
			},
		},
	}
	cfg := ws.AppDefaults()
	if os.Getenv("CRUDE_VISUAL_SETTINGS_WINDOW") == "1" {
		cfg.UI.SettingsWindow = new(true)
	}
	cfg.Accounts = map[string]provider.Account{
		"openrouter-demo": {ID: "openrouter-demo", ProviderID: "openrouter", Label: "Studio gateway", APIKey: "fixture", Connection: connection},
	}
	ws.SetAppDefaults(cfg)
	app.ws = openRouterRoutingVisualPort{app.ws}
	app.onboarding.trust.askedOwner = app.ws
	app.onboarding.trust.askedGen = app.workspaces.switchGen.Load()
	model := &openRouterRoutingVisual{captureShell{App: app}}
	program := tea.NewProgram(model)
	app.SetProgram(program)
	defer app.SetProgram(nil)
	restore := installDetachedMessageSinkForTest(app, program.Send)
	defer restore()
	if _, err := program.Run(); err != nil {
		t.Fatal(err)
	}
}

type openRouterRoutingVisualPort struct{ shellport.Workspace }

func (openRouterRoutingVisualPort) PrepareOpenRouterDirectory(_ provider.Account, model string) func(context.Context) (provider.OpenRouterDirectory, error) {
	return func(context.Context) (provider.OpenRouterDirectory, error) {
		if model == "" {
			return provider.OpenRouterDirectory{Providers: []string{"deepinfra", "novita", "studio"}}, nil
		}
		return provider.OpenRouterDirectory{Providers: []string{"deepinfra", "novita"}, Endpoints: []provider.OpenRouterEndpoint{
			{Tag: "deepinfra", Input: new(0.5e-6), Output: new(1.5e-6), CacheRead: new(0.1e-6), Uptime: new(99.9)},
			{Tag: "novita", Input: new(0.7e-6), Output: new(1.8e-6), Uptime: new(100.0)},
		}}, nil
	}
}

func (openRouterRoutingVisualPort) PrepareDraftAccountModels(provider.Account, string, string) func(context.Context) ([]setting.ModelEntry, error) {
	return func(context.Context) ([]setting.ModelEntry, error) { return modelPickerFixtureModels(), nil }
}

type openRouterRoutingVisual struct{ captureShell }

func (v *openRouterRoutingVisual) Init() tea.Cmd { return tickCmd() }

func (v *openRouterRoutingVisual) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := message.(tea.KeyPressMsg); ok {
		switch key.Code {
		case tea.KeyF2, tea.KeyF3:
			body, _ := v.App.openSettingsAt(setting.ScopeApplication, settingsui.PageAccounts, "openrouter-demo")
			if body != nil && key.Code == tea.KeyF3 {
				open := body.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.openrouter"})
				v.App.markSettingsChanged(body)
				return v, tea.Batch(open.Cmd, v.App.settings.drainSurfaceCommands())
			}
			return v, v.App.settings.drainSurfaceCommands()
		case tea.KeyF9:
			return v, tea.Quit
		}
	}
	_, command := v.App.Update(message)
	return v, command
}
