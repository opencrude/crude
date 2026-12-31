package viewmodel

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/agent/session"
	"crude/tui/screens/shellheader"
	"crude/tui/screens/termdock"
	"crude/tui/screens/workspacehub"
	"crude/workspace"
)

// headerAccountBeforeModel fails unless the header names the account before
// the model.
func headerAccountBeforeModel(t *testing.T, header, account string) {
	t.Helper()
	at, model := strings.Index(header, account), strings.Index(header, "test-model")
	if at < 0 || model < 0 || at > model {
		t.Fatalf("the header does not name the account %q before the model: %q", account, header)
	}
}

// A tester could not tell which account a session runs on: the header showed
// only the model. It now names the account the user chose, before the model.
func TestHeaderNamesTheSessionAccount(t *testing.T) {
	app := newFullTestApp(t)
	wsOf(app).Logger = stubLogger{}
	wsOf(app).RootPath = t.TempDir()
	wsOf(app).WorkspaceDir = t.TempDir()
	wsOf(app).SessionsByID = make(map[string]*workspace.Session)
	wsOf(app).SessionsByAgent = make(map[string]*workspace.Session)
	cfg := testAccountConfig()
	account := cfg.Accounts["test"]
	account.Label = "Work account"
	cfg.Accounts["test"] = account
	wsOf(app).SetBackendConfig(cfg, t.TempDir())
	owner, err := wsOf(app).CreateSession(cfg, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	orchestrator, err := wsOf(app).StartOrchestrator(owner.SessionID, sessionFactSender{ws: wsOf(app)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		app.ws.CloseAgent(orchestrator.ID)
		wsOf(app).Close()
	})
	app.AddOrchestrator(orchestrator.ID)
	app.switchToAgentView(orchestrator.ID)
	app.width, app.height = 120, 32
	app.paintShellFrame()
	header := rowText(app, 0)
	headerAccountBeforeModel(t, header, "Work account")
	if strings.Contains(header, account.APIKey+" ") || strings.Contains(header, "Unnamed account") {
		t.Fatalf("the header shows a credential or a placeholder: %q", header)
	}
}

// A connected shell reads the name from its settings replica and shows the
// same header as the local shell.
func TestConnectedHeaderNamesTheSessionAccount(t *testing.T) {
	runtime := remoteJourneyRuntimeConfig(t, "http://127.0.0.1:1", func(cfg *session.Config) {
		account := cfg.Accounts["test"]
		account.Label = "Team proxy"
		cfg.Accounts["test"] = account
	})
	root := t.TempDir()
	shell := newRemoteJourneyShell(t, runtime, root)
	id := remoteJourneyCreate(t, shell)
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		shell.app.paintShellFrame()
		return shell.app.AgentView.ActiveID() == id && strings.Contains(rowText(shell.app, 0), "Team proxy")
	})
	headerAccountBeforeModel(t, rowText(shell.app, 0), "Team proxy")
}

func TestConnectedHeaderAndAgentDetailsShowReasoningLevel(t *testing.T) {
	runtime := remoteJourneyRuntimeConfig(t, "http://127.0.0.1:1", func(cfg *session.Config) {
		profile := cfg.Agents.Profiles[cfg.Agents.ActiveProfile]
		role := profile.Categories[session.CategoryDefault]
		role.ThinkingEffort = "xhigh"
		profile.Categories[session.CategoryDefault] = role
	})
	shell := newRemoteJourneyShell(t, runtime, t.TempDir())
	id := remoteJourneyCreate(t, shell)
	app := shell.app
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		return app.AgentView.ActiveID() == id && app.ws.SessionForAgent(id).Settings.Effective.ThinkingEffort == "xhigh"
	})
	app.Update(tea.WindowSizeMsg{Width: 140, Height: 42})
	app.paintShellFrame()
	const label = "test-model xhigh"
	for action, want := range map[string]string{shellheader.ModelAction: "test-model", shellheader.EffortAction: "Extra high"} {
		r := app.headerActionRect(action)
		if r.Empty() || !strings.Contains(paneJourneyText(app, r), want) {
			t.Fatalf("missing %s: %s", action, rowText(app, app.frameTopRow()))
		}
	}
	app.toggleWorkspacePanel(termdock.PanelWorkspace)
	app.setTermDockHeight(28)
	app.paintShellFrame()
	r := app.headerActionRect(shellheader.ModelAction)
	rowJourneyClick(t, app, r.X, r.Y, tea.MouseLeft)
	if app.LastContextMenu == nil || app.LastContextMenu.Title != "Model" {
		t.Fatal("model did not open its dropdown")
	}
	chooseMenuItem(t, app, "Agent details")
	if app.hub.screen.Active() != workspacehub.TabAgents || app.hub.agents.detail == nil || app.hub.agents.detail.item.ID != "agent:"+id {
		t.Fatal("wrong Agent details target")
	}
	app.paintShellFrame()
	if !strings.Contains(app.hub.agents.details.Data().Subtitle, label) || !strings.Contains(shellText(app), label) {
		t.Fatalf("details missing %q", label)
	}
}
