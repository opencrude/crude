package viewmodel

import (
	"testing"

	"crude/tui/screens/question"
	"crude/tui/ui"
	"crude/types/statuscenter"
	"crude/workspace"
	"crude/workspace/agentstate"
	"crude/workspace/subpane"
)

func assertSelectedTab(t *testing.T, app *App, title string) {
	t.Helper()
	active := app.Win.ActiveTab()
	if active == nil || active.Title != title {
		t.Fatalf("selected tab=%v, want %q", active, title)
	}
}

// Backend events can arrive while another agent or an editor is selected.
// The prompt, not an unsolicited tab switch, is the interaction surface.
func TestBackgroundAgentEventsPreserveSelectedTabAndPromptOwner(t *testing.T) {
	app, ws := newRealShellApp(t)
	defer ws.Close()
	app.AddOrchestrator("root")
	app.AddOrchestrator("other")
	if app.AgentView.ActiveID() != "other" {
		t.Fatal("precondition: other agent selected")
	}

	app.handleAgentEvent(AgentEventMsg{AgentID: "root", Type: "blocking", Data: map[string]string{
		"block_id": "root-permission", "question": "Allow write?", "operation": "write", "tool": "edit_file",
	}})
	assertSelectedTab(t, app, app.agentTabTitle("other"))
	if app.AgentView.ActiveID() != "other" || app.agents.prompt == nil || app.agents.prompt.inline ||
		app.agents.prompt.request.agentID != "root" || app.agents.prompt.request.blockID != "root-permission" ||
		!app.overlayHost.IsOpen(ui.OverlayAgentPrompt) {
		t.Fatalf("background permission did not retain owner/modal: selected=%q prompt=%+v", app.AgentView.ActiveID(), app.agents.prompt)
	}
	// A modal can accept a decision for its original owner even though a
	// backend-less test workspace reports that delivery is no longer active.
	app.resolvePromptConfirmation(app.agents.prompt.confirmation, "deny")
	assertSelectedTab(t, app, app.agentTabTitle("other"))
	if app.agents.prompt != nil || app.overlayHost.IsOpen(ui.OverlayAgentPrompt) {
		t.Fatal("resolved permission left a modal open")
	}

	app.handleAgentEvent(AgentEventMsg{AgentID: "root", Type: "safety_alert", Data: map[string]any{
		"risk": "destructive", "reason": "test alert",
	}})
	assertSelectedTab(t, app, app.agentTabTitle("other"))
	notice, ok := wsOf(app).Status.LatestUnread(statuscenter.SeverityWarning)
	if app.AgentView.ActiveID() != "other" || !ok || notice.Owner.ID != "root" || notice.Summary != "test alert" {
		t.Fatal("background safety alert changed navigation or lost its owning notification")
	}

	path := openEditorTabs(t, app, "main.go")[0]
	assertSelectedTab(t, app, app.editorTabTitle(path))
	app.composer.input.SetInput("retain background question draft")
	ed := app.EditorState.Editor
	editorText := ed.Value()
	app.handleAgentEvent(AgentEventMsg{AgentID: "root", Type: "blocking", Data: map[string]any{
		"block_id": "root-question", "operation": "questions", "questions_json": `[{"question":"Which option?","options":["A","B"]}]`,
	}})
	assertEditorStillPainted(t, app, path)
	if app.agents.prompt == nil || app.agents.prompt.inline || app.agents.prompt.request.agentID != "root" ||
		app.agents.prompt.request.blockID != "root-question" || app.agents.prompt.question == nil ||
		!app.overlayHost.IsOpen(ui.OverlayAgentPrompt) {
		t.Fatalf("background question did not retain modal and owner: %+v", app.agents.prompt)
	}
	owner := app.agents.prompt.question
	prompt := app.agents.prompt
	focus := app.focusTarget()
	app.resolveAgentQuestion(owner, question.Result{}, true)
	assertEditorStillPainted(t, app, path)
	// There is no live backend block in this fixture, so failed delivery cannot
	// consume the question or release its focus/draft/editor ownership.
	if app.agents.prompt != prompt || app.agents.prompt.question != owner || !app.overlayHost.IsOpen(ui.OverlayAgentPrompt) {
		t.Fatal("question disappeared without backend acknowledgement")
	}
	if app.focusTarget() != focus || app.composer.input.Value() != "retain background question draft" || app.EditorState.Editor != ed || ed.Value() != editorText {
		t.Fatal("failed question acknowledgement changed focus, composer, or editor")
	}
	// Explicitly dismiss the fixture prompt before testing later navigation.
	app.dismissAgentPromptBlock("root", "root-question")

	// Explicit navigation remains authoritative after unattended events.
	app.switchToAgentView("root")
	assertSelectedTab(t, app, app.agentTabTitle("root"))
	if app.AgentView.ActiveID() != "root" || app.EditorState.ActiveView != "" {
		t.Fatal("explicit agent navigation did not select its painted view")
	}
}

func TestLateBackgroundAgentInitializationPreservesEditorSelection(t *testing.T) {
	app, ws := newRealShellApp(t)
	defer ws.Close()
	app.AddOrchestrator("root")
	path := openEditorTabs(t, app, "main.go")[0]
	app.ws.AgentMgr().AddOrchestrator("late", nil)
	app.handleAgentEvent(AgentEventMsg{AgentID: "late", Type: "phase", Data: map[string]any{"name": "waiting_provider"}})
	assertEditorStillPainted(t, app, path)
	if app.AgentView.ActiveID() != "" || app.ws.AgentMgr().Node("late").State == nil {
		t.Fatal("late initialization selected an agent or lost its state")
	}
}

func TestBackgroundChildPromptPreservesParentTab(t *testing.T) {
	app := newFullTestApp(t)
	app.AddOrchestrator("root")
	session := &workspace.Session{SessionID: "root-family"}
	wsOf(app).SessionsByAgent = map[string]*workspace.Session{"root": session}
	app.ActiveSession = session
	pane := app.ws.PaneMgr().Ensure("child", subpane.PaneAgent, "child")
	app.ws.AgentMgr().AddSubAgent("child", "root", "Child", "model", "researcher",
		agentstate.New("child", pane.Messages, app.ws.Logger()))
	app.syncAgentWindowTabs()
	app.handleAgentEvent(AgentEventMsg{AgentID: "child", Type: "blocking", Data: map[string]string{
		"block_id": "child-permission", "question": "Allow child write?", "operation": "write",
	}})
	assertSelectedTab(t, app, app.agentTabTitle("root"))
	if app.AgentView.ActiveID() != "root" || len(app.agents.prompts) != 1 || !app.agents.prompts[0].inline ||
		app.agents.prompts[0].request.agentID != "child" || app.overlayHost.IsOpen(ui.OverlayAgentPrompt) {
		t.Fatalf("child permission stole parent or lost family dock: %+v", app.agents.prompts)
	}
}
