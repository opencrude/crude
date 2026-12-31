package viewmodel

import (
	"strings"
	"testing"

	"crude/tui/surface"
	"crude/tui/ui"
	"crude/workspace"
	"crude/workspace/agentstate"
	"crude/workspace/subpane"
)

func TestAgentConfirmationUsesGlobalModalAndRespectsYolo(t *testing.T) {
	app := newFullTestApp(t)
	app.AddOrchestrator("root")
	req := agentPromptRequest{kind: agentPromptConfirmation, agentID: "root", blockID: "b1", question: "Allow write?", risk: "project-write"}
	app.enqueueAgentConfirmation(req)
	if app.agents.prompt == nil || !app.overlayHost.IsOpen(ui.OverlayAgentPrompt) {
		t.Fatal("confirmation did not open as the app-level modal")
	}
	app.finishAgentPrompt()
	id := addBackendTestOrchestrator(t, app)
	t.Cleanup(wsOf(app).CloseAllSessions)
	if !app.ws.SetYoloForAgent(id, true) {
		t.Fatal("could not enable session YOLO")
	}
	req.agentID = id
	app.enqueueAgentConfirmation(req)
	if app.agents.prompt != nil || app.overlayHost.IsOpen(ui.OverlayAgentPrompt) {
		t.Fatal("YOLO confirmation was incorrectly presented")
	}
}

// The Git settings can keep an answer for the person. A YOLO session then shows
// the question too, without an offer of Auto Review, and Allow answers it.
func TestPersonDecidesInAYoloSession(t *testing.T) {
	app := newFullTestApp(t)
	id := addBackendTestOrchestrator(t, app)
	t.Cleanup(wsOf(app).CloseAllSessions)
	if !app.ws.SetYoloForAgent(id, true) {
		t.Fatal("could not enable session YOLO")
	}
	app.applyAgentEffects(id, agentstate.Effects{Prompt: &agentstate.Prompt{BlockID: "push", Operation: "Push", Tool: "crude_control",
		Question: "Push 2 commits to origin/main?", Target: "Fix the date\nAdd the page", Risk: "network", PersonDecides: true}})
	if len(app.agents.prompts) != 1 {
		t.Fatal("YOLO hid a question that only the person answers")
	}
	state := app.agents.prompts[0]
	if state.offerAutoReview {
		t.Fatal("the question offers Auto Review, which cannot answer it")
	}
	app.openNextAgentPrompt()
	if len(app.agents.prompts) != 1 {
		t.Fatal("the next look at the queue dropped the question")
	}
}

func TestActiveAgentConfirmationStaysInline(t *testing.T) {
	app := newFullTestApp(t)
	app.width, app.height = 120, 30
	app.AddOrchestrator("root")
	session := &workspace.Session{SessionID: "root-session"}
	app.ActiveSession = session
	wsOf(app).SessionsByAgent = map[string]*workspace.Session{"root": session}
	app.paintShellFrame()
	app.enqueueAgentConfirmation(agentPromptRequest{kind: agentPromptConfirmation, agentID: "root", blockID: "inline", question: "Allow write?"})
	projection := app.activeSessionProjection()
	if len(app.agents.prompts) != 1 || !app.agents.prompts[0].inline || projection == nil || projection.deck.Active() == nil || projection.deck.Active().ID != app.agents.prompts[0].panelID() {
		t.Fatalf("active prompt was not retained inline: state=%+v panel=%v", app.agents.prompt, projection)
	}
	if app.overlayHost.IsOpen(ui.OverlayAgentPrompt) {
		t.Fatal("inline confirmation also opened the global modal")
	}
}

func TestSubAgentConfirmationRoutesThroughOwningSession(t *testing.T) {
	app := newFullTestApp(t)
	app.width, app.height = 120, 30
	app.AddOrchestrator("root")
	session := &workspace.Session{SessionID: "root-session"}
	app.ActiveSession = session
	wsOf(app).SessionsByAgent = map[string]*workspace.Session{"root": session}
	pane := app.ws.PaneMgr().Ensure("child", subpane.PaneAgent, "child")
	childState := agentstate.New("child", pane.Messages, app.ws.Logger())
	app.ws.AgentMgr().AddSubAgent("child", "root", "Child", "model", "researcher", childState)
	app.syncAgentWindowTabs()
	app.switchToAgentView("child")
	app.paintShellFrame()
	app.enqueueAgentConfirmation(agentPromptRequest{kind: agentPromptConfirmation, agentID: "child", blockID: "child-block", question: "Allow child write?"})
	_, projection := app.sessionProjectionForAgent("child")
	if projection == nil || len(app.agents.prompts) != 1 || app.agents.prompts[0].request.agentID != "child" || app.agents.prompts[0].request.blockID != "child-block" {
		t.Fatalf("child prompt owner lost: projection=%+v", projection)
	}
	if !app.agents.prompts[0].inline {
		t.Fatal("visible child prompt was not rendered inline")
	}
	app.enqueueAgentConfirmation(agentPromptRequest{kind: agentPromptConfirmation, agentID: "root", blockID: "root-block", question: "Allow root write?"})
	deck := projection.deck
	if deck.Count() != 2 {
		t.Fatalf("expected two inline prompts, got %d", deck.Count())
	}
	for _, nerd := range []bool{false, true} {
		app.Theme.Tree.Config.UseNerdFont = &nerd
		app.rootHost.SetTheme(app.Theme)
		deck.SetTokens(app.rootHost.Tokens())
		deck.Layout(ui.LayoutContext{}, ui.Rect{W: 80, H: 12})
		buf := surface.NewCellBuffer(80, 12)
		deck.Children()[0].Paint(buf, 0, 0, ui.PaintContext{})
		var row strings.Builder
		for x := range 80 {
			row.WriteRune(buf.Get(x, 1).Char)
		}
		if !strings.Contains(row.String(), "Child: Confirmation") || strings.Contains(row.String(), "●") || strings.Contains(row.String(), ui.IconText(agentApprovalIcon.Nerd, "Child:")) != nerd || !buf.Get(1, 1).FG.Equal(app.rootHost.Tokens().Color(ui.ColorWarning)) {
			t.Fatalf("nerd %v prompt strip: %q", nerd, row.String())
		}
	}
}

func TestAgentPromptsQueueInsteadOfOverwriting(t *testing.T) {
	app := newFullTestApp(t)
	app.AddOrchestrator("root")
	app.enqueueAgentConfirmation(agentPromptRequest{kind: agentPromptConfirmation, agentID: "root", blockID: "one", question: "one"})
	app.enqueueAgentConfirmation(agentPromptRequest{kind: agentPromptConfirmation, agentID: "root", blockID: "two", question: "two"})
	if app.agents.prompt == nil || app.agents.prompt.request.blockID != "one" || len(app.agents.prompts) != 2 {
		t.Fatalf("prompt state=%+v pending=%d", app.agents.prompt, len(app.agents.prompts))
	}
	app.resolvePromptConfirmation(app.agents.prompt.confirmation, "deny")
	if app.agents.prompt == nil || app.agents.prompt.request.blockID != "two" {
		t.Fatal("resolving first prompt did not reveal the queued prompt")
	}
}
