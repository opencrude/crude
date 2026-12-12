package viewmodel

import (
	"context"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/internal/providersim"
	"crude/tui/screens/question"
)

// Native input is supplied only by sequential scripts/tuishot.ps1/.sh. The
// fixture uses the real framed core, question tool, replicas, App, and renderer;
// only provider text is deterministic. F2 starts a mixed question request, F3
// an extreme-length request, and F9 verifies the reviewed response and exits.
func TestQuestionFlowVisualAcceptance(t *testing.T) {
	if os.Getenv("CRUDE_VISUAL_QUESTIONS") != "1" {
		t.Skip("requires the dedicated sequential tuishot terminal")
	}
	var continuations atomic.Int32
	server := providersim.New(t)
	server.Respond(func(request providersim.Request) providersim.Turn {
		answered, extreme := false, false
		for _, message := range request.Messages {
			answered = answered || message.Role == "tool"
			extreme = extreme || message.Role == "user" && strings.Contains(simulatedText(message.Parts), "extreme-length")
		}
		if answered {
			continuations.Add(1)
			return simulatedAnswer("REVIEWED ANSWERS RECEIVED. The request continued only after explicit Submit.")
		}
		items := []question.Item{
			{Header: "Release", Question: "Which release should we prepare?", Options: []string{"Stable", "Preview"}},
			{Header: "Deployment scope", Question: "Should the improved script only upload already-built release files, keeping configuration and unrelated files untouched, or should it also build the release and restart services? Please consider rollback safety, availability, production secrets, and independent application configuration before choosing. This entire question must remain readable inside its bounded dock.", Options: []string{"Upload already-built releases only, preserving service state and all existing configuration files.", "Upload and restart services after verifying the uploaded release and retaining the previous release for rollback.", "Build, upload, and restart services; keep every configuration file and unrelated deployment artifact unchanged."}, Multiple: true},
			{Header: "Release notes", Question: "Write any additional requirements. Multiple paragraphs and long responses are welcome; review them before sending."},
		}
		if extreme {
			items = []question.Item{{Header: "Long reading", Question: "QUESTION_BEGIN\n" + strings.Repeat("This is complete question content, not an ellipsis or hidden overflow.\n", 600) + "QUESTION_END", Options: []string{"OPTION_BEGIN " + strings.Repeat("a long option with spaces and a full readable ending ", 150) + "OPTION_END", "Short answer"}}}
		}
		return simulatedTool("native-question", "question", map[string]any{"questions": items})
	})
	runtime := remoteJourneyRuntime(t, server.BaseURL(providersim.Chat))
	shell := newRemoteJourneyShell(t, runtime, t.TempDir())
	id := remoteJourneyCreate(t, shell)
	shell.app.composer.input.SetInput("Private composer draft stays intact")
	model := &questionFlowVisualModel{captureShell: captureShell{App: shell.app}, t: t, agentID: id, continuations: &continuations}
	program := tea.NewProgram(model, tea.WithWidthMethod(ansi.GraphemeWidth))
	model.App.SetProgram(program)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		for {
			select {
			case msg := <-shell.fifo:
				program.Send(msg)
			case <-ctx.Done():
				return
			}
		}
	}()
	if _, err := program.Run(); err != nil {
		t.Fatal(err)
	}
}

type questionFlowVisualModel struct {
	captureShell
	t             *testing.T
	agentID       string
	continuations *atomic.Int32
	seededDraft   bool
}

func (m *questionFlowVisualModel) Init() tea.Cmd { return nil }

func (m *questionFlowVisualModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := msg.(tea.KeyPressMsg); ok {
		switch key.Code {
		case tea.KeyF2, tea.KeyF3:
			goal := "Ask the mixed question fixture"
			if key.Code == tea.KeyF3 {
				goal = "Ask the extreme-length question fixture"
			}
			return m, m.App.submitInput(m.agentID, goal, nil)
		case tea.KeyF9:
			text := "QUESTION_VISUAL_SUCCESS"
			if m.continuations.Load() != 1 || len(m.App.agents.prompts) != 0 || m.App.composer.input.Value() != "Private composer draft stays intact" {
				m.t.Errorf("question flow incomplete: continuations=%d pending=%d draft=%q", m.continuations.Load(), len(m.App.agents.prompts), m.App.composer.input.Value())
				text = "QUESTION_VISUAL_FAILED"
			}
			if path := os.Getenv("CRUDE_QUESTION_VISUAL_PROOF"); path != "" {
				if err := os.WriteFile(path, []byte(text), 0600); err != nil {
					m.t.Error(err)
				}
			}
			return m, tea.Quit
		}
	}
	_, command := m.App.Update(msg)
	if !m.seededDraft && len(m.App.agents.prompts) > 0 {
		// Seed an unrelated unsubmitted draft after the fixture input's real
		// admission consumed its initial composer. Question lifecycle must not
		// own or rewrite this new draft.
		m.App.composer.input.SetInput("Private composer draft stays intact")
		m.seededDraft = true
	}
	return m, command
}
