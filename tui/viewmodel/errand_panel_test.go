package viewmodel

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"crude/tui/screens/termdock"
	"crude/tui/ui"
	"crude/types/setting"
	"crude/workspace"
	"crude/workspace/agentstate"
)

func seedNamedErrandPanel(t *testing.T, app *App) {
	t.Helper()
	ws := wsOf(app)
	ws.Logger = stubLogger{}
	ws.AgentMgr.AddOrchestrator("workspace-agent", agentstate.New("workspace-agent", nil, nil)).Label = "Naveen"
	sess := &workspace.Session{SessionID: "workspace-session", AgentID: "workspace-agent",
		Settings: &workspace.SessionSettingsState{Effective: setting.Settings{SessionMainAgent: "errand"}}}
	if ws.SessionsByAgent == nil {
		ws.SessionsByAgent = make(map[string]*workspace.Session)
	}
	ws.SessionsByAgent["workspace-agent"] = sess
	app.AgentView.SetHidden("workspace-agent", true)
}

func TestWorkspaceErrandPanelPlacementAndNamedAgentAbsence(t *testing.T) {
	for _, size := range [][2]int{{160, 40}, {80, 24}} {
		for _, placement := range []string{"dock", "tab", "window"} {
			t.Run(fmt.Sprint(size)+placement, func(t *testing.T) {
				app := newFullTestApp(t)
				app.width, app.height = size[0], size[1]
				root, err := os.MkdirTemp("", "panel") // the header shows the path, and the test's own folder names Errand
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.RemoveAll(root) })
				wsOf(app).RootPath = root
				app.AddOrchestrator("main")
				app.ActiveSession = workspace.NewSession("main", t.TempDir(), nil, stubLogger{})
				wsOf(app).SessionsByAgent = map[string]*workspace.Session{"main": app.ActiveSession}
				app.maybeHydrateComposerDraft()
				seedNamedErrandPanel(t, app)
				app.composer.input.SetInput("private draft")
				app.setActivity(activityAgents, true)
				app.toggleWorkspacePanel(termdock.PanelWorkspace)
				if placement != "dock" {
					action := termdock.ActionOpenAsTab
					if placement == "window" {
						action = termdock.ActionOpenAsWindow
					}
					app.handleHostAction(&ui.Action{ID: action, Payload: termdock.PanelWorkspace})
				}
				app.paintShellFrame()
				if strings.Contains(rowText(app, app.frameTopRow()), "Errand") {
					t.Fatal("rejected Errand application-rail button is still visible")
				}
				ordinary := 0
				for _, item := range app.workspaceAgentItems() {
					if item.ID == "agent:workspace-agent" || item.Label == "Naveen" || item.Label == "Errand" {
						t.Fatalf("workspace agent remains in the normal panel list: %+v", item)
					}
					if strings.HasPrefix(item.ID, "agent:") {
						ordinary++
					}
				}
				if ordinary != 1 {
					t.Fatalf("Errand changed the number of ordinary chats: %d", ordinary)
				}
				requireErrandAbsentFromAgentList(t, app)
				if _, exists := app.screenRectOf("workspace-hub/errand"); exists {
					t.Fatal("duplicate Errand control in Workspace")
				}
				openErrandRail(t, app)
				if app.AgentView.ActiveID() != "workspace-agent" {
					t.Fatal("rail menu did not open the existing named Errand")
				}
				app.restoreAgent("main")
				if app.composer.input.Value() != "private draft" {
					t.Fatal("opening Errand lost the original session draft", app.composer.input.Value())
				}
			})
		}
	}
}
