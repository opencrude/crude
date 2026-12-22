package viewmodel

import (
	"context"
	"os"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/agent/provider"
	"crude/core/shellport"
	settingsui "crude/tui/screens/settingspages"
	captypes "crude/types/capability"
	"crude/types/setting"
	"crude/workspace"
)

// TestOpenRouterSearchNativeCapture drives the native Settings shell.
// Enable with CRUDE_VISUAL_OPENROUTER_SEARCH=1. F2 opens Search methods.
// Click Add method, then press Enter for the account picker. It should show
// both OpenRouter accounts and omit Generic Chat. F3 replaces the roster
// with Ollama. F4 restores the original accounts. F9 quits.
func TestOpenRouterSearchNativeCapture(t *testing.T) {
	if os.Getenv("CRUDE_VISUAL_OPENROUTER_SEARCH") != "1" {
		t.Skip("requires tuishot")
	}
	app := newFullTestApp(t)
	ws := workspace.NewWorkspace(t.TempDir(), "", "tester", setting.Settings{}, stubLogger{})
	t.Cleanup(ws.Close)
	defaultConnection := provider.DefaultTemplates()["openrouter"]
	responses := provider.CloneTemplate(defaultConnection)
	responses.APIStandard = "openai-responses"
	settings := ws.AppDefaults()
	settings.Accounts = map[string]provider.Account{
		"openrouter-default":   {ID: "openrouter-default", ProviderID: "openrouter", Label: "OpenRouter Default", Connection: defaultConnection},
		"openrouter-responses": {ID: "openrouter-responses", ProviderID: "custom", Label: "OpenRouter Responses", Connection: responses},
		"generic-chat":         {ID: "generic-chat", ProviderID: "custom", Label: "Generic Chat", Connection: provider.Template{APIStandard: "openai", ProviderURL: "https://gateway.example/v1"}},
	}
	settings.Capabilities = captypes.WithDefaults(settings.Capabilities)
	ws.SetAppDefaults(settings)
	snapshot, _, _, err := ws.CapabilityAction(t.Context(), captypes.Action{Operation: "snapshot", Scope: captypes.ScopeApplication})
	if err != nil {
		t.Fatal(err)
	}
	app.capabilities.snapshot = snapshot
	app.ws = openRouterSearchVisualPort{shellport.Local(ws)}
	app.onboarding.trust.askedOwner = app.ws
	app.onboarding.trust.askedGen = app.workspaces.switchGen.Load()
	model := &openRouterSearchVisual{captureShell: captureShell{App: app}, original: settings}
	program := tea.NewProgram(model)
	app.SetProgram(program)
	defer app.SetProgram(nil)
	restore := installDetachedMessageSinkForTest(app, program.Send)
	defer restore()
	if _, err := program.Run(); err != nil {
		t.Fatal(err)
	}
}

type openRouterSearchVisualPort struct{ shellport.Workspace }

func (openRouterSearchVisualPort) PrepareDraftAccountModels(_ provider.Account, _, _ string) func(context.Context) ([]setting.ModelEntry, error) {
	return func(context.Context) ([]setting.ModelEntry, error) {
		return modelPickerFixtureModels(), nil
	}
}

type openRouterSearchVisual struct {
	captureShell
	original setting.App
}

func (v *openRouterSearchVisual) Init() tea.Cmd { return tickCmd() }

func (v *openRouterSearchVisual) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := message.(tea.KeyPressMsg); ok {
		switch key.Code {
		case tea.KeyF2:
			return v, v.App.openSearchMethodsSettings()
		case tea.KeyF3, tea.KeyF4:
			settings := v.original
			if key.Code == tea.KeyF3 {
				settings.Accounts = map[string]provider.Account{
					"ollama": {ID: "ollama", ProviderID: "ollama-cloud", Label: "Ollama", Connection: provider.Template{APIStandard: "ollama"}},
				}
			}
			message = settingsui.AccountChangeResultMsg{Settings: settings, WorkspaceGeneration: v.App.workspaces.switchGen.Load()}
		case tea.KeyF9:
			return v, tea.Quit
		}
	}
	_, command := v.App.Update(message)
	return v, command
}
