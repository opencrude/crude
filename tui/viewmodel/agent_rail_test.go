package viewmodel

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/agent/provider"
	"crude/tui/ui"
	"crude/workspace"
)

// railApp is a shell with an agent program, a service and the program that
// Crude drives itself, which has no session of its own.
func railApp(t *testing.T) *App {
	t.Helper()
	app, ws := newRealShellApp(t)
	config := testAccountConfig()
	config.Accounts = map[string]provider.Account{
		"router": {ID: "router", ProviderID: "openrouter", Label: "Router", APIKey: "key", Connection: provider.Template{Name: "OpenRouter", ProviderURL: "http://127.0.0.1:1", APIStandard: "openai", AuthType: provider.AuthProtocol}},
		"claude": {ID: "claude", ProviderID: "acp", Label: "Claude", Connection: provider.Template{Name: "Claude", ProviderURL: "acp:claude-acp", APIStandard: provider.AgentProtocolID, AuthType: provider.AuthNone}},
	}
	ws.SetBackendConfig(config, t.TempDir())
	app.activity.agents.known = false
	return app
}

// The rail shows who is signed in, agent programs first, while the window has
// room for it and the person wants it.
func TestAgentRailNeedsAccountsAndRoom(t *testing.T) {
	app := railApp(t)
	app.Update(tea.WindowSizeMsg{Width: 150, Height: 40})
	_ = app.View()
	if app.agentRailWidth() == 0 {
		t.Fatal("a wide window has no rail")
	}
	var names []string
	for _, agent := range app.activity.agents.accounts {
		names = append(names, agent.Name)
	}
	if got := strings.Join(names, ","); got != "Claude,Router" {
		t.Fatalf("the rail has %s", got)
	}
	app.Update(tea.WindowSizeMsg{Width: agentRailShell - 1, Height: 40})
	_ = app.View()
	if app.agentRailWidth() != 0 {
		t.Fatal("a narrow window gives its columns to the rail")
	}
}

// Without a model for the main agent, + asks which account starts the agent
// and keeps the message of the start page. A named role is not such a request.
func TestNewAgentAsksForAnAccount(t *testing.T) {
	app := railApp(t)
	app.registerOverlayHandlers()
	if _, ok := app.chooseAgentAccount(newAgentRequest{role: "errand", first: "hello"}); ok {
		t.Fatal("a named role asks for an account")
	}
	if _, ok := app.chooseAgentAccount(newAgentRequest{first: "hello"}); !ok || !app.overlayHost.IsOpen(ui.OverlayContextMenu) {
		t.Fatal("nothing asks for the account")
	}
	_ = app.View()
	st, _, _ := app.contextMenuLevel(0)
	labels := menuLabels(st)
	for _, want := range []string{"Claude", "Router", "Choose for every new agent…"} {
		if !strings.Contains(labels, want) {
			t.Errorf("no %q in %s", want, labels)
		}
	}
}

// The menu beside + starts everything that a tab can hold.
func TestNewTabMenuStartsEveryKindOfTab(t *testing.T) {
	app := railApp(t)
	labels := menuLabels(app.newTabMenu(app.Win.ActiveGroup()))
	for _, want := range []string{"New agent", "New incognito agent", "New agent with", "Restore agent", "Claude", "Router", "New terminal", "New file", "Open file…"} {
		if !strings.Contains(labels, want) {
			t.Errorf("no %q in %s", want, labels)
		}
	}
}

// A main agent without an account is the common first start. The core answers
// that it needs one, and the + asks instead of opening Settings.
func TestNewAgentWithoutAnAccountAsksInsteadOfSettings(t *testing.T) {
	app := railApp(t)
	app.registerOverlayHandlers()
	for _, result := range []workspace.NewSessionResult{{Error: "no account", NeedsAccount: true}, {Error: "no model", NeedsModel: true}} {
		app.sessions.lifecyclePending = true
		app.applyRemoteSession(remoteSessionReadyMsg{owner: app.ws, sequence: app.sessions.lifecycleSequence, result: &result})
		if !app.overlayHost.IsOpen(ui.OverlayContextMenu) || app.activeSettingsPage() != nil {
			t.Fatalf("%+v: the account menu is open: %v, Settings: %v", result, app.overlayHost.IsOpen(ui.OverlayContextMenu), app.activeSettingsPage() != nil)
		}
		app.overlayHost.Close(ui.OverlayContextMenu)
	}
}
