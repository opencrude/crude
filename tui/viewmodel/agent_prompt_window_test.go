package viewmodel

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/tui/ui"
)

// The floating request names its agent without the internal agent ID, and
// an attachment that finishes storing after the window was painted reaches
// the screen at once: the window is marked for a new render and laid out
// again, instead of waiting for the pointer to move.
func TestFloatingQuestionTitleAndOutsideChangesRepaint(t *testing.T) {
	app := newPromptFamilyApp(t)
	wsOf(app).Logger = stubLogger{}
	questionDockSend(t, app, tea.WindowSizeMsg{Width: 160, Height: 40})
	app.switchToAgentView("beta")
	app.enqueueAgentQuestions(agentPromptRequest{agentID: "child-a", blockID: "q", kind: agentPromptQuestions,
		questionsJSON: `[{"header":"Features","question":"Which features would you like to see?","options":["Agents","Editor"],"multiple":true}]`})
	state := app.agents.prompt
	if state == nil || state.question == nil || state.inline {
		t.Fatal("setup: the request did not open in the floating window")
	}
	fw := app.overlayHost.Window(ui.OverlayAgentPrompt)
	frame, ok := fw.Content.(*ui.WindowFrameWidget)
	if !ok {
		t.Fatal("setup: the request window has no frame")
	}
	if title := frame.Frame().Title(); title != "Questions: child-a" {
		t.Fatalf("window title = %q, want the agent name without its ID", title)
	}
	questionDockPaint(app)
	if fw.IsContentDirty() {
		t.Fatal("setup: the painted window is still waiting for a render")
	}

	composer := state.question.CurrentComposer()
	composer.InsertText("[Pasted IMG2]")
	app.composerChanged(app.answerComposer(state, composer))
	if !fw.IsContentDirty() {
		t.Fatal("an outside change to the request left the window's last render on screen")
	}
	for _, want := range []string{"Which features would you like to see?", "Agents", "Editor", "[Pasted IMG2]"} {
		if _, _, ok := presentedTextAt(app, want); !ok {
			t.Fatalf("%q is not on screen after the change", want)
		}
	}
	if _, _, ok := presentedTextAt(app, "(child-a)"); ok {
		t.Fatal("the window still shows the agent ID")
	}
	if !strings.Contains(state.question.Result().Answers["1"], "[Pasted IMG2]") {
		t.Fatalf("the answer did not take the change: %+v", state.question.Result().Answers)
	}
}

// Header navigation does not depend on which rows fit the agent list.
func TestAgentDetailsCanTargetOffscreenAgent(t *testing.T) {
	app := newFullTestApp(t)
	wsOf(app).Logger = stubLogger{}
	app.width, app.height = 140, 30
	for index := range 30 {
		app.AddOrchestrator(fmt.Sprintf("agent-%02d", index))
	}
	questionDockSend(t, app, tea.WindowSizeMsg{Width: 140, Height: 30})
	bindDetailFixture(app, "agent-29")
	runAppCommand(t, app, app.showAgentDetails("agent-29"))
	if app.hub.agents.detail == nil || app.hub.agents.detail.item.ID != "agent:agent-29" {
		t.Fatal("setup: the header did not open the agent's details")
	}
	label := app.agentLabel(app.ws.AgentMgr().Node("agent-29"))
	for _, want := range []string{label, "Activity"} {
		if _, _, ok := presentedTextAt(app, want); !ok {
			t.Fatalf("%q is not on screen after the header opened agent-29", want)
		}
	}
}

// On a phone a request of another agent is the same card as one above its
// chat: each choice is as high as a finger needs.
func TestPhoneRequestSheetIsTheTouchCard(t *testing.T) {
	app := newPromptFamilyApp(t)
	wsOf(app).Logger = stubLogger{}
	questionDockSend(t, app, tea.WindowSizeMsg{Width: 45, Height: 47})
	useFinger(t, app, true)
	app.switchToAgentView("beta")
	app.enqueueAgentQuestions(agentPromptRequest{agentID: "child-a", blockID: "q", kind: agentPromptQuestions,
		questionsJSON: `[{"question":"Which format?","options":["Summary","Report"]}]`})
	if state := app.agents.prompt; state == nil || state.inline {
		t.Fatal("setup: the request did not open in the floating window")
	}
	app.presentPhoneSheets()
	questionDockPaint(app)
	_, first, ok := presentedTextAt(app, "Summary")
	_, second, found := presentedTextAt(app, "Report")
	if !ok || !found || second-first != ui.PhoneTargetRows {
		t.Fatalf("the choices stand on rows %d and %d", first, second)
	}
}

// On its side a phone is wide and short: the sheet has the question, a choice
// and every decision at once.
func TestPhoneRequestSheetOnItsSideShowsTheQuestion(t *testing.T) {
	app := newPromptFamilyApp(t)
	wsOf(app).Logger = stubLogger{}
	hostOnBrowser(t, app)
	questionDockSend(t, app, tea.WindowSizeMsg{Width: 94, Height: 15})
	useFinger(t, app, true)
	app.switchToAgentView("beta")
	app.enqueueAgentQuestions(agentPromptRequest{agentID: "child-a", blockID: "q", kind: agentPromptQuestions,
		questionsJSON: `[{"question":"Which format should I use for the sample report?","options":["Summary","Full report"]},{"question":"Which tone?","options":["Short","Long"]}]`})
	app.presentPhoneSheets()
	questionDockPaint(app)
	for _, text := range []string{"Which format", "Summary", "Type your own answer", "Next", "Inspect agent", "Cancel"} {
		if _, _, ok := presentedTextAt(app, text); !ok {
			t.Errorf("the sheet does not show %q:\n%s", text, ansi.Strip(app.View().RenderContent()))
		}
	}
}
