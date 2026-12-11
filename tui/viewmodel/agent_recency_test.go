package viewmodel

import (
	"strings"
	"sync/atomic"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/internal/providersim"
	"crude/tui/screens/statusoverview"
	"crude/tui/screens/termdock"
)

func TestPreviousAgentsUseRecencyAfterCoreRestart(t *testing.T) {
	// Identify the rows by short first prompts that fit in the Sessions
	// preview column even when the Agents sidebar takes part of the frame.
	const favoritePrompt, newerPrompt = "Favorite first", "Newer first"
	server := providersim.New(t)
	var requests atomic.Int32
	server.Respond(func(providersim.Request) providersim.Turn {
		requests.Add(1)
		return simulatedAnswer("Saved reply")
	})
	endpoint, root := server.BaseURL(providersim.Chat), t.TempDir()
	runtime := remoteJourneyRuntime(t, endpoint)
	shell := newRemoteJourneyShell(t, runtime, root)
	send := func(id, text string, count int32) {
		t.Helper()
		shell.app.composer.input.SetInput(text)
		shell.app.setFocusInput()
		_, cmd := shell.app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		runAppCommand(t, shell.app, cmd)
		remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
			node := shell.app.ws.AgentMgr().Node(id)
			return requests.Load() == count && node != nil && !node.IsActive()
		})
	}
	old := remoteJourneyCreate(t, shell)
	oldSession, oldName := shell.app.ActiveSession.SessionID, shell.app.ws.AgentMgr().Node(old).Label
	send(old, favoritePrompt, 1)
	newer := remoteJourneyCreate(t, shell)
	newSession, newName := shell.app.ActiveSession.SessionID, shell.app.ws.AgentMgr().Node(newer).Label
	send(newer, newerPrompt, 2)
	shell.app.switchToAgentView(old)
	send(old, "Return to my favorite agent", 3)

	stop := func() {
		t.Helper()
		shell.app.StopAsyncIO()
		if err := shell.app.CloseWorkspaceAttachment(); err != nil {
			t.Fatal(err)
		}
		if err := runtime.Close(); err != nil {
			t.Fatal(err)
		}
	}
	check := func(firstID, firstName, secondName, firstPrompt, secondPrompt string) {
		t.Helper()
		app := shell.app
		app.showPreviousAgents()
		rows := agentsPanel(t, app)
		first, second := panelRow(rows, firstName), panelRow(rows, secondName)
		if first < 0 || second <= first {
			t.Fatalf("Previous agents painted in the wrong order:\n%s", strings.Join(rows, "\n"))
		}
		if item, ok := app.activity.list.SelectedItem(); !ok || item.ID != sidebarItemPreviousPrefix+firstID {
			t.Fatalf("Previous Agents focused %q, want %q", item.ID, firstID)
		}
		app.toggleWorkspacePanel(termdock.PanelWorkspace)
		clickHubTab(t, app, "Sessions")
		list, ok := app.screenRectOf(statusoverview.ListID)
		if !ok || list.Empty() {
			t.Fatal("Workspace Sessions list is not on screen")
		}
		painted := make([]string, list.H)
		for y := range list.H {
			painted[y] = strings.TrimSpace(rowTextFrom(app, list.Y+y, list.X))
		}
		first, second = panelRow(painted, firstPrompt), panelRow(painted, secondPrompt)
		if first < 0 || second <= first || !strings.Contains(painted[first], firstName) || !strings.Contains(painted[second], secondName) {
			t.Fatalf("Workspace Sessions painted in the wrong order:\n%s", strings.Join(painted, "\n"))
		}
		app.toggleWorkspacePanel(termdock.PanelWorkspace)
	}
	stop()

	runtime = remoteJourneyRuntime(t, endpoint)
	shell = newRemoteJourneyShell(t, runtime, root)
	check(oldSession, oldName, newName, favoritePrompt, newerPrompt)
	shell.app.showPreviousAgents()
	rows := agentsPanel(t, shell.app)
	clickAgentsPanel(t, shell.app, rows, newName)
	clickAgentsPanel(t, shell.app, rows, newName)
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		return shell.app.ActiveSession != nil && shell.app.ActiveSession.SessionID == newSession
	})
	stop()

	runtime = remoteJourneyRuntime(t, endpoint)
	shell = newRemoteJourneyShell(t, runtime, root)
	check(newSession, newName, oldName, newerPrompt, favoritePrompt)
	if requests.Load() != 3 {
		t.Fatalf("reading a previous agent started another provider request: %d", requests.Load())
	}
}
