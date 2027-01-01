package viewmodel

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/internal/providersim"
	"crude/tui/screens/question"
	"crude/tui/screens/shellchat"
	"crude/tui/ui"
	"crude/types/statuscenter"
)

// An agent asks and ends its turn. Every window shows the question, the person can
// write something else or put the question aside, and the answer starts the next
// turn and closes the question in every window.
func TestOpenQuestionJourneyInTwoWindows(t *testing.T) {
	server := providersim.New(t)
	server.Respond(func(r providersim.Request) providersim.Turn {
		switch r.Index {
		case 1:
			return providersim.CallTools(providersim.ToolCall{ID: "ask", Name: "question",
				Arguments: `{"questions":[{"header":"Store","question":"Which database?","options":["SQLite","Postgres"]}]}`})
		case 2:
			return simulatedAnswer("I stop here until you answer.")
		}
		return simulatedAnswer("Postgres it is.")
	})
	runtime := remoteJourneyRuntime(t, server.BaseURL(providersim.Chat))
	root := t.TempDir()
	one := newRemoteJourneyShell(t, runtime, root)
	id := remoteJourneyCreate(t, one)
	two := newRemoteJourneyShell(t, runtime, root)
	shells := []remoteJourneyShell{one, two}
	remoteJourneyUntil(t, shells, func() bool { return two.app.AgentView.ActiveID() == id })
	one.app.composer.input.SetInput("Build the store.")
	one.app.setFocusInput()
	_, cmd := one.app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, one.app, cmd)
	phase := func(shell remoteJourneyShell) statuscenter.AgentPhase {
		return shell.app.ws.AgentActivity(id).Status.Phase
	}
	remoteJourneyUntil(t, shells, func() bool {
		return one.app.openQuestionPrompt(id) != nil && two.app.openQuestionPrompt(id) != nil &&
			phase(one) == statuscenter.AgentQuestion && phase(two) == statuscenter.AgentQuestion
	})

	app := one.app
	prompt := app.openQuestionPrompt(id)
	remoteJourneyUntil(t, shells, func() bool { return prompt.inline })
	if app.activeFamilyHasAgentPrompt() || app.sessionDeckBlocking() {
		t.Fatal("the open question blocks the composer")
	}
	asides := app.chatAsides(id)
	if len(asides) != 1 || asides[0].Action != shellchat.QuestionsAction || !asides[0].Open || asides[0].Count != 1 {
		t.Fatalf("icons %+v", asides)
	}
	deck := app.activeSessionProjection().deck
	toggle := func() { app.handleHostAction(&ui.Action{ID: shellchat.QuestionsAction, Payload: id}) }
	if toggle(); deck.IsOpen() || app.openQuestionPrompt(id) != prompt || app.chatAsides(id)[0].Open {
		t.Fatal("the icon does not put the question aside")
	}
	if app.openNextAgentPrompt(); deck.IsOpen() || app.agents.prompt != nil {
		t.Fatal("a question that the person put aside came back by itself")
	}
	if toggle(); !deck.IsOpen() || !prompt.inline {
		t.Fatal("the icon does not show the question again")
	}

	app.resolveAgentQuestion(prompt.question, question.Result{Answers: map[string]string{"1": "Postgres"}, Questions: map[string]string{"1": "Which database?"}}, false)
	remoteJourneyUntil(t, shells, func() bool {
		return one.app.openQuestionPrompt(id) == nil && two.app.openQuestionPrompt(id) == nil && len(server.Requests()) == 3 &&
			phase(one) == statuscenter.AgentCompleted && phase(two) == statuscenter.AgentCompleted
	})
	if raw := string(server.Requests()[2].Raw); !strings.Contains(raw, `Which database?\n\nPostgres`) {
		t.Fatal("the answer did not reach the agent")
	}
	found := false
	for _, msg := range two.app.ws.AgentMgr().Node(id).State.Messages.Messages() {
		found = found || msg.Role == "user" && strings.HasSuffix(msg.Content, "\n\nPostgres")
	}
	if !found {
		t.Fatal("the other window does not show the answer")
	}
}
