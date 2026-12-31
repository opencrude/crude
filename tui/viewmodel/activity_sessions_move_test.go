package viewmodel

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"crude/workspace/projectstore"

	tea "charm.land/bubbletea/v2"

	"crude/agent/provider"
	"crude/agent/sessiondb"
	"crude/tui/rendering"
	"crude/tui/screens/termdock"
	"crude/tui/screens/workspacehub"
	"crude/types/conversation"
)

func seedWorkspaceSession(t *testing.T, app *App, id, title string) {
	t.Helper()
	path, err := projectstore.SessionDBPath(app.ws.RootPath(), id)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sessiondb.OpenAndMigrate(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if err := sessiondb.Create(db, sessiondb.SessionMeta{
		ID: id, ProjectPath: app.ws.RootPath(), ProjectName: "Test project", CreatedAt: time.Now().UnixNano(),
		Provider: "openai", AccountID: "test", FirstPrompt: sql.NullString{String: title, Valid: true}, Model: "test-model", TurnCount: 3,
	}); err != nil {
		t.Fatal(err)
	}
	if err := wsOf(app).WorkspaceDB.RegisterSession(id, app.ws.RootPath(), "Test project", "test-model", "test-provider"); err != nil {
		t.Fatal(err)
	}
	if err := wsOf(app).WorkspaceDB.UpdateSessionMeta(id, 3, 6, title, "last prompt", 0); err != nil {
		t.Fatal(err)
	}
}

// seedSavedAgent saves a previous agent with a name, as a row shows its
// name and never the first prompt.
func seedSavedAgent(t *testing.T, app *App, id, name string) {
	t.Helper()
	seedWorkspaceSession(t, app, id, name)
	if err := wsOf(app).WorkspaceDB.SetAgentName(id, name); err != nil {
		t.Fatal(err)
	}
}

func TestWorkspaceAgentsPageOpensAPreviousAgent(t *testing.T) {
	for _, keyboard := range []bool{false, true} {
		t.Run(mapBool(keyboard, "keyboard", "mouse"), func(t *testing.T) {
			app := newTransitionApp(t)
			t.Cleanup(wsOf(app).Close)
			app.width, app.height = 160, 36
			seedSavedAgent(t, app, "saved-session", "Fix compiler warnings")
			app.toggleWorkspacePanel(termdock.PanelWorkspace)
			clickHubTab(t, app, "Chats")
			if strings.Contains(rowText(app, app.height-1), "Previous agents") {
				t.Fatal("Previous agents must not have a footer button")
			}
			// Find the painted row, not coordinates from the layout under test.
			x, y := -1, -1
			for row := 0; row < app.height-2; row++ {
				text := rowText(app, row)
				if prefix, _, found := strings.Cut(text, "Fix compiler warnings"); found {
					x, y = rendering.VisibleWidth(prefix), row
					if !strings.Contains(text, "3 prompts") {
						t.Fatalf("the wide row does not add the prompt count: %q", text)
					}
					break
				}
			}
			if x < 0 {
				t.Fatal("the Agents page does not paint the saved agent")
			}
			var painted strings.Builder
			for row := 0; row < app.height-2; row++ {
				painted.WriteString(rowText(app, row))
				painted.WriteByte('\n')
			}
			if text := painted.String(); !strings.Contains(text, "Last 7 days") && !strings.Contains(text, "Today") && !strings.Contains(text, "Older") || strings.Contains(text, "Resume session") || strings.Contains(text, "Previous Sessions") {
				t.Fatalf("the page is not the Agents list:\n%s", text)
			}
			// One click or Enter on the row opens its details, not the agent.
			if keyboard {
				app.rootHost.Focus(app.hub.agents.FocusOrder()[1])
				_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyHome})
				runAppCommand(t, app, cmd)
				_, cmd = app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
				runAppCommand(t, app, cmd)
			} else {
				_, cmd := app.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
				runAppCommand(t, app, cmd)
				_, cmd = app.Update(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
				runAppCommand(t, app, cmd)
			}
			app.paintShellFrame()
			if app.hub.agents.detail == nil || app.ActiveSession != nil && app.ActiveSession.SessionID == "saved-session" {
				t.Fatal("the row did not open its details")
			}
			// The actions are a footer under the page, as on the Memory
			// details: Back, Open agent, Delete on the panel's last row.
			findRow := func(text string) (int, int, bool) {
				for row := 0; row < app.height; row++ {
					if prefix, _, found := strings.Cut(rowText(app, row), text); found {
						return rendering.VisibleWidth(prefix), row, true
					}
				}
				return 0, 0, false
			}
			_, titleY, titled := findRow("Fix compiler warnings")
			backX, backY, back := findRow("[ Back ]")
			openX, openY, open := findRow("[ Open chat ]")
			_, deleteY, deleted := findRow("[ Delete ]")
			panel, _ := app.screenRectOf(workspacehub.AgentDetailsID)
			if !titled || !back || !open || !deleted || backY != openY || openY != deleteY || backY <= titleY || backY != panel.Y+panel.H-1 || openX <= backX {
				var frame strings.Builder
				for row := 0; row < app.height; row++ {
					frame.WriteString(rowText(app, row))
					frame.WriteByte('\n')
				}
				t.Fatalf("the details footer is not under the page (title %d, footer %d, panel %+v):\n%s", titleY, backY, panel, frame.String())
			}
			if keyboard {
				// Tab leaves the page for the footer; Right reaches Open agent.
				for _, key := range []tea.KeyPressMsg{{Code: tea.KeyTab}, {Code: tea.KeyRight}, {Code: tea.KeyEnter}} {
					_, cmd := app.Update(key)
					runAppCommand(t, app, cmd)
				}
			} else {
				for _, msg := range []tea.Msg{tea.MouseClickMsg{X: openX + 2, Y: openY, Button: tea.MouseLeft}, tea.MouseReleaseMsg{X: openX + 2, Y: openY, Button: tea.MouseLeft}} {
					_, cmd := app.Update(msg)
					runAppCommand(t, app, cmd)
				}
			}
			if app.ActiveSession == nil || app.ActiveSession.SessionID != "saved-session" || app.terminals.dock.IsOpen() {
				t.Fatal("opening did not activate the saved agent and return to chat")
			}
			if app.ws.AgentMgr().Node("agent-1") == nil {
				t.Fatal("opening a saved agent discarded the existing agent")
			}
		})
	}
}

func TestWorkspaceResumeAfterNewSessionPaintsHydratedHistoryImmediately(t *testing.T) {
	app, ws := newRealShellApp(t)
	t.Cleanup(ws.Close)

	seedWorkspaceSession(t, app, "saved-session", "Saved work")
	path, err := projectstore.SessionDBPath(app.ws.RootPath(), "saved-session")
	if err != nil {
		t.Fatal(err)
	}
	db, err := sessiondb.OpenAndMigrate(path)
	if err != nil {
		t.Fatal(err)
	}
	message := provider.NewTextMessage("assistant", "hydrated workspace session is visible")
	if _, err := sessiondb.ReplaceMessagesWithMeta(db, "saved-session", []provider.ChatMessage{message}, []int{1}, []sessiondb.DisplayMeta{{SnapshotVersion: sessiondb.ConversationSnapshotVersion, DisplayRole: "assistant",
		Snapshots: []conversation.Message{{Role: "assistant", Content: message.Content.String()}}}}); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	runAppCommand(t, app, app.launcherNewSession())
	_ = app.View()
	if text := chatAreaText(app); strings.Contains(text, "hydrated workspace session is visible") {
		t.Fatalf("precondition: new session already shows saved history: %q", text)
	}

	app.refreshWorkspaceSessions(true)
	runAppCommand(t, app, app.openWorkspaceAgent("saved-session"))
	_ = app.View()

	if app.ActiveSession == nil || app.ActiveSession.SessionID != "saved-session" {
		t.Fatalf("saved session was not activated: %+v", app.ActiveSession)
	}
	if text := chatAreaText(app); !strings.Contains(text, "hydrated workspace session is visible") {
		t.Fatalf("first frame after Workspace resume stayed blank; content=%q", text)
	}
}

func TestWorkspaceAgentsSearchRefreshAndEmptyState(t *testing.T) {
	blank := newFullTestApp(t)
	blank.width, blank.height = 160, 60
	blank.toggleWorkspacePanel(termdock.PanelWorkspace)
	clickHubTab(t, blank, "Chats")
	var empty strings.Builder
	for y := range blank.height {
		empty.WriteString(rowText(blank, y) + "\n")
	}
	if !strings.Contains(empty.String(), "No chats yet") {
		t.Fatalf("missing inline empty state:\n%s", empty.String())
	}
	app := newTransitionApp(t)
	t.Cleanup(wsOf(app).Close)
	app.width, app.height = 160, 36
	app.toggleWorkspacePanel(termdock.PanelWorkspace)
	clickHubTab(t, app, "Chats")
	seedSavedAgent(t, app, "first", "Fix compiler warnings")
	seedSavedAgent(t, app, "second", "Improve documentation")
	app.workspaces.sessions.readAt = time.Time{}
	app.workspaces.sessions.stale = true
	app.hub.lastSecond = 0
	app.syncWorkspacePanels()
	app.paintShellFrame()
	app.rootHost.Focus(app.hub.agents.filterID())
	for _, r := range "compiler" {
		app.rootHost.Handle(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	app.paintShellFrame()
	var painted strings.Builder
	for y := 0; y < app.height; y++ {
		painted.WriteString(rowText(app, y))
	}
	if !strings.Contains(painted.String(), "Fix compiler warnings") || strings.Contains(painted.String(), "Improve documentation") {
		t.Fatal("Workspace search does not filter agent rows")
	}
	panel := app.hub.agents.list
	selected, ok := panel.SelectedItem()
	if !ok || selected.ID != "session:first" {
		t.Fatalf("filtered selection=%+v", selected)
	}
	app.workspaces.sessions.readAt = time.Time{}
	app.workspaces.sessions.stale = true
	app.hub.lastSecond = 0
	app.syncWorkspacePanels()
	if selected, ok = panel.SelectedItem(); !ok || selected.ID != "session:first" {
		t.Fatal("refresh lost the agent search/selection")
	}
	wsOf(app).RootPath = t.TempDir()
	if cmd := app.openWorkspaceAgent("first"); cmd != nil || app.ActiveSession != nil && app.ActiveSession.SessionID == "first" {
		t.Fatal("stale agent action crossed workspace boundaries")
	}
}
