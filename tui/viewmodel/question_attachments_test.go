package viewmodel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/internal/providersim"
	filepickerscreen "crude/tui/screens/filepicker"
	"crude/tui/screens/question"
	"crude/tui/ui"
	"crude/types/statuscenter"
)

// A question answer uses the session composer's engine: a large paste becomes
// an attachment chip, Ctrl+O attaches a file to the question on screen, each
// question keeps its own draft, and Submit delivers every attachment's content
// to the model in the question's tool result.
func TestQuestionAnswerAttachmentsReachTheModel(t *testing.T) {
	const pasteMarker, fileMarker = "PASTED_LOG_MARKER", "ATTACHED_FILE_MARKER"
	toolResults := make(chan string, 2)
	server := providersim.New(t)
	server.Respond(func(r providersim.Request) providersim.Turn {
		// Chat Completions tool messages carry text only, so the encoder moves
		// multi-part tool evidence into the next user message. Read both.
		for index, message := range r.Messages {
			if message.Role == "tool" {
				var evidence strings.Builder
				for _, later := range r.Messages[index:] {
					evidence.WriteString(simulatedText(later.Parts))
					evidence.WriteString("\n")
				}
				toolResults <- evidence.String()
				return simulatedAnswer("Thanks")
			}
		}
		return simulatedTool("ask", "question", map[string]any{"questions": []question.Item{
			{Header: "Log", Question: "Paste the failing log"},
			{Header: "Build", Question: "Which build failed?", Options: []string{"Debug", "Release"}},
		}})
	})
	root := t.TempDir()
	notes := filepath.Join(root, "notes.txt")
	if err := os.WriteFile(notes, []byte(fileMarker+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, server.BaseURL(providersim.Chat)), root)
	app := shell.app
	shells := []remoteJourneyShell{shell}
	id := remoteJourneyCreate(t, shell)
	app.width, app.height = 140, 40
	app.composer.input.SetInput("Ask me")
	app.setFocusInput()
	_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, app, cmd)
	remoteJourneyUntil(t, shells, func() bool { return len(app.agents.prompts) == 1 && app.agents.prompts[0].question != nil })
	state := app.agents.prompts[0]
	// This connected fixture drains events without a Bubble Tea clock.
	letPromptAppear(app)
	screen := state.question
	// The user just pressed Enter, so the question opens in the deck without
	// taking the caret; Enter in the empty composer then moves focus to it.
	if !state.inline || app.sessionDeckCapturesInput() {
		t.Fatal("the active agent's question did not open in its deck, or it took focus from the user")
	}
	app.paintShellFrame()
	_, cmd = app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, app, cmd)
	if !app.sessionDeckCapturesInput() {
		t.Fatal("Enter in the composer did not move focus to the waiting question")
	}
	// Each event follows a painted frame, as in the running shell: the deck
	// host mounts and focuses its panel when it is painted.
	deliver := func(msg tea.Msg) {
		t.Helper()
		app.paintShellFrame()
		_, cmd := app.Update(msg)
		runAppCommand(t, app, cmd)
		remoteJourneyUntil(t, shells, func() bool { return true })
	}

	// Question 1: a paste too long for the line becomes an attachment chip.
	log := pasteMarker + "\n" + strings.Repeat("stack frame at module.function(file.go:42)\n", 40)
	deliver(tea.PasteMsg{Content: log})
	first := screen.CurrentComposer()
	if first == nil || len(first.ReferencedIDs()) != 1 || strings.Contains(first.Value(), pasteMarker) {
		t.Fatalf("large paste was not attached as a chip: refs=%v value=%q", first.ReferencedIDs(), first.Value())
	}
	if answer := screen.Answer(0); answer == "" {
		t.Fatal("the attachment chip did not become the answer")
	}

	// Question 2: Ctrl+O from the choices attaches to this question's write-in.
	deliver(tea.KeyPressMsg{Code: tea.KeyEnter})
	if screen.Current() != 1 {
		t.Fatalf("Enter did not go to the next question: %d", screen.Current())
	}
	deliver(tea.KeyPressMsg{Code: 'o', Mod: tea.ModCtrl})
	app.paintShellFrame()
	if app.FilePicker == nil || !app.FilePicker.IsOpen() {
		t.Fatal("Ctrl+O in a question did not open Attach files")
	}
	runAppCommand(t, app, app.beginDirectoryAsyncLoad(app.FilePicker, app.ws.RootPath()))
	app.forceFrame()
	_ = app.View()
	app.FilePicker.FocusTree()
	for steps := 0; app.FilePicker.FocusedPath() != notes; steps++ {
		if steps > 8 {
			t.Fatalf("picker did not expose %s", notes)
		}
		_, _ = app.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	}
	// Enter marks the file; Select (the picker's primary action) attaches it.
	_, cmd = app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	toggle := paneOwnershipResult(t, cmd)
	if _, ok := toggle.(filepickerscreen.ToggleMsg); !ok {
		t.Fatalf("picker returned %T", toggle)
	}
	_, _ = app.Update(toggle)
	selection := app.FilePicker.HandleAction(ui.EventContext{}, ui.Action{ID: "filepicker.select"}).Cmd()
	if _, ok := selection.(filepickerscreen.SelectMsg); !ok {
		t.Fatalf("picker returned %T", selection)
	}
	deliver(selection)
	second := screen.CurrentComposer()
	if second == nil || second == first || len(second.ReferencedIDs()) != 1 || screen.Answer(1) == "" {
		t.Fatalf("file did not attach to question 2: refs=%v answer=%q", second.ReferencedIDs(), screen.Answer(1))
	}
	if len(first.ReferencedIDs()) != 1 {
		t.Fatal("question 1 lost its own attachment")
	}
	if app.composer.input.Value() != "" || len(app.composer.input.ReferencedIDs()) != 0 {
		t.Fatalf("answer attachments leaked into the session composer: %q", app.composer.input.Value())
	}

	if app.agents.prompt != nil || len(app.agents.prompts) != 1 || !app.sessionDeckCapturesInput() {
		t.Fatal("Attach files did not return to the same question deck")
	}

	result := screen.Result()
	if len(result.References["1"]) != 1 || len(result.References["2"]) != 1 {
		t.Fatalf("result does not carry each answer's attachments: %+v", result.References)
	}
	// Review, then Submit: the actions the deck's buttons emit.
	screen.HandleAction(ui.EventContext{}, ui.Action{ID: "question.next"})
	if !screen.Reviewing() {
		t.Fatal("last question did not open the review")
	}
	runAppCommand(t, app, screen.HandleAction(ui.EventContext{}, ui.Action{ID: "question.submit"}).Cmd)
	var got string
	remoteJourneyUntil(t, shells, func() bool {
		select {
		case got = <-toolResults:
			return true
		default:
			return false
		}
	})
	for _, want := range []string{pasteMarker, fileMarker, "Attachments that the user added to A1:", "Attachments that the user added to A2:"} {
		if !strings.Contains(got, want) {
			t.Fatalf("tool result is missing %q:\n%s", want, got)
		}
	}
	remoteJourneyUntil(t, shells, func() bool { return app.ws.AgentActivity(id).Status.Phase == statuscenter.AgentCompleted })
}
