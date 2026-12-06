package viewmodel

import (
	"testing"

	"crude/core/shellport"
	"crude/types/setting"
	"crude/workspace"
)

func TestShellSessionSelectionDoesNotChangeAnotherShell(t *testing.T) {
	one := &workspace.Session{SessionID: "one", AgentID: "first", Settings: workspace.NewSessionSettingsState(setting.Settings{Model: "model-one"}, setting.Settings{}, nil)}
	two := &workspace.Session{SessionID: "two", AgentID: "second", Settings: workspace.NewSessionSettingsState(setting.Settings{Model: "model-two"}, setting.Settings{}, nil)}
	owner := &workspace.Workspace{
		Sessions:        []*workspace.Session{one, two},
		SessionsByID:    map[string]*workspace.Session{"one": one, "two": two},
		SessionsByAgent: map[string]*workspace.Session{"first": one, "second": two},
	}
	shared := shellport.Local(owner)
	// This tests the selected-session seam, not multi-client event transport.
	left := &App{ws: shared, FocusStack: NewFocusStack()}
	right := &App{ws: shared, FocusStack: NewFocusStack()}
	left.ActivateSessionByAgent("first")
	right.ActivateSessionByAgent("second")
	left.FocusStack.Push(FocusTree)
	right.FocusStack.Push(FocusInput)
	if left.ActiveSession != one || right.ActiveSession != two || left.sessions.modelName != "model-one" || right.sessions.modelName != "model-two" {
		t.Fatal("one shell's session/model selection changed the other")
	}
	left.ActivateSessionByAgent("unknown")
	if left.ActiveSession != one || right.ActiveSession != two || right.FocusStack.Top() != FocusInput {
		t.Fatal("invalid selection changed an existing client owner")
	}
	left.FocusStack.Clear()
	if right.FocusStack.Top() != FocusInput {
		t.Fatal("focus was cleared in another shell")
	}
}

func TestSelectedSettingsResultCannotOverwriteAnotherSession(t *testing.T) {
	app := newFullTestApp(t)
	firstID := addBackendTestOrchestrator(t, app)
	first := app.ws.SessionsByAgent()[firstID]
	secondID := addBackendTestOrchestrator(t, app)
	second := app.ws.SessionsByAgent()[secondID]
	app.ActiveSession = second
	app.sessions.modelName = "second-model"
	app.sessions.settings = setting.Settings{Model: "second-model"}
	operation, err := app.ws.PrepareMultiAgentToggle(first.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	result := selectedSessionSettingsResult{workspace: app.ws, owner: first,
		generation: app.workspaces.switchGen.Load(), result: operation.Run()}
	app.applySelectedSessionSettings(result)
	if app.sessions.modelName != "second-model" || app.sessions.settings.Model != "second-model" || app.ActiveSession != second {
		t.Fatal("background settings result replaced selected session telemetry")
	}
	if notices := app.ws.Status().Notifications(false); len(notices) != 0 {
		t.Fatalf("background settings feedback leaked into the selected session: %+v", notices)
	}
	app.workspaces.switchGen.Add(1)
	app.ActiveSession = first
	app.applySelectedSessionSettings(result)
	if app.sessions.modelName != "second-model" {
		t.Fatal("old workspace generation applied settings")
	}
}
