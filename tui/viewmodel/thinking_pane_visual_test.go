package viewmodel

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/types/conversation"
	"crude/types/reasoning"
)

// An open model streams a 200 KB Markdown thought, 400 bytes per frame, into
// a live thinking pane between earlier turns. The capture checks the pane's
// scrollbar, that a wheel over the transcript scrolls the chat through the
// pane, and that the shell stays responsive. F5 ends the thought, F6 expands
// it into its done pane and F9 exits. With CRUDE_VISUAL_THINKING=slow,
// replay a raw thought that adds one line each second. The restored mode
// starts a Markdown burst in a tab opened before conversation projection.
// No provider is called.
func TestThinkingPaneVisualAcceptance(t *testing.T) {
	mode := os.Getenv("CRUDE_VISUAL_THINKING")
	if mode != "1" && mode != "slow" && mode != "burst" && mode != "restored" {
		t.Skip("requires sequential scripts/tuishot.ps1 in a dedicated terminal")
	}
	app := newFullTestApp(t)
	wsOf(app).Logger = stubLogger{}
	app.width, app.height = 160, 44
	// The fixture starts after dismissing the unrelated trust question.
	app.onboarding.trust.askedOwner = app.ws
	app.onboarding.trust.askedGen = app.workspaces.switchGen.Load()
	if mode == "restored" {
		app.ws.RegisterAgentRoot("open")
		app.restoreAgent("open")
	}
	app.AddOrchestrator("open")
	agent := app.ws.AgentMgr().Node("open").State
	for i := range 12 {
		agent.Messages.AppendMessage(conversation.Message{Role: conversation.RoleUser, Content: fmt.Sprintf("Question %d about the scroll owner", i), Time: time.Now()})
		agent.Messages.AppendMessage(conversation.Message{Role: conversation.RoleThinking, Content: markdownThinking(3_000), Time: time.Now(),
			ThinkingDuration: 42 * time.Second, ThinkingDisplay: reasoning.Display{Kind: reasoning.Provisional}})
		agent.Messages.AppendMessage(conversation.Message{Role: conversation.RoleAssistant, Content: fmt.Sprintf("Answer %d: the pane keeps its own scrollbar.", i), Time: time.Now()})
	}
	app.syncAgentMessages("open", false)
	app.handleAgentEvent(AgentEventMsg{Type: "turn_started", AgentID: "open", Data: conversation.TurnIdentity{Generation: 1, ModelID: "open-model"}})
	model := &thinkingPaneVisualModel{captureShell: captureShell{App: app}, text: markdownThinking(200_000), kind: reasoning.Provisional, pace: 16 * time.Millisecond, chunk: 400}
	if mode == "burst" || mode == "restored" {
		model.chunk, model.pace = 4096, 4*time.Millisecond
	}
	if mode == "slow" {
		model.text = strings.Repeat("The scrollbar belongs to this thinking pane.\n", 28)
		model.kind, model.pace = reasoning.Raw, time.Second
	}
	program := tea.NewProgram(model, tea.WithWidthMethod(ansi.GraphemeWidth))
	app.SetProgram(program)
	if _, err := program.Run(); err != nil {
		t.Fatal(err)
	}
}

type thinkingPaneVisualModel struct {
	captureShell
	text  string
	sent  int
	chunk int
	kind  reasoning.Kind
	pace  time.Duration
}

type thinkingPaneVisualTick struct{}

func (m *thinkingPaneVisualModel) next() tea.Cmd {
	return tea.Tick(m.pace, func(time.Time) tea.Msg { return thinkingPaneVisualTick{} })
}

// Init starts the shell's own frame clock beside the stream, as the product does.
func (m *thinkingPaneVisualModel) Init() tea.Cmd {
	return tea.Batch(tickCmd(), m.next())
}

func (m *thinkingPaneVisualModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case thinkingPaneVisualTick:
		if m.sent >= len(m.text) {
			return m, nil
		}
		end := min(len(m.text), m.sent+m.chunk)
		if m.kind == reasoning.Raw {
			end = m.sent + strings.IndexByte(m.text[m.sent:], '\n') + 1
		}
		m.App.handleAgentEvent(AgentEventMsg{Type: "thinking", AgentID: "open", Data: reasoning.Delta{Text: m.text[m.sent:end], Kind: m.kind}})
		m.sent = end
		return m, m.next()
	case tea.KeyPressMsg:
		switch msg.Code {
		case tea.KeyF5:
			m.sent = len(m.text)
			m.App.handleAgentEvent(AgentEventMsg{Type: "done", AgentID: "open", Data: map[string]any{"content": "Done.", "reason": "completed"}})
			return m, nil
		case tea.KeyF6:
			m.App.Update(tea.KeyPressMsg{Code: 'e', Mod: tea.ModCtrl | tea.ModAlt})
			return m, nil
		case tea.KeyF9:
			return m, tea.Quit
		}
	}
	_, cmd := m.App.Update(msg)
	return m, cmd
}
