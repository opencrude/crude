package viewmodel

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"

	"crude/types/attachment"
	"crude/types/conversation"
	"crude/types/reasoning"
)

// Use sequential tuishot captures with CRUDE_VISUAL_FOLLOWUP set to questions,
// answers, thinking, thinking-raw, details or agents. F2 simulates an outside
// answer update. F4 observes the last presented frame and writes the exact
// line "READY phase=N" for await, then a GRID line with the drag cells; F9
// exits. A thinking capture drags from "Paragraph 39" to the end of
// "selectable tokens": more tokens arrive during the native held motion, and
// the copy must be the thought text between them.
func TestFollowupVisualAcceptance(t *testing.T) {
	mode := os.Getenv("CRUDE_VISUAL_FOLLOWUP")
	if mode == "" {
		t.Skip("requires a dedicated sequential tuishot terminal")
	}
	var app *App
	if mode == "questions" {
		app = newPromptFamilyApp(t)
	} else {
		app = newFullTestApp(t)
	}
	wsOf(app).Logger = stubLogger{}
	app.onboarding.trust.askedOwner = app.ws
	app.onboarding.trust.askedGen = app.workspaces.switchGen.Load()
	app.width, app.height = 160, 40
	model := &followupVisualModel{App: app, mode: mode, proof: os.Getenv("CRUDE_FOLLOWUP_PROOF")}
	switch mode {
	case "questions":
		app.switchToAgentView("beta")
		app.enqueueAgentQuestions(agentPromptRequest{agentID: "child-a", blockID: "visual-question", kind: agentPromptQuestions,
			questionsJSON: `[{"header":"Features","question":"Which features would you like to see?","options":["Agents","Editor"],"multiple":true}]`})
	case "answers":
		app.AddOrchestrator("agent")
		text := "Q1: What should the demo open with?\nA1: A clean question window [Pasted IMG1].\n\nQ2: What should viewers remember?\nA2: Select thinking text while new tokens arrive.\n\n" +
			"Q3: " + strings.TrimSpace(strings.Repeat("Which parts of the pane layout should stay fixed when the window narrows, and why? ", 4)) + "\n" +
			"A3: " + strings.TrimSpace(strings.Repeat("Keep the header and the composer fixed; let the transcript scroll under them.\n", 9))
		app.ws.AgentMgr().Node("agent").State.Messages.AppendMessage(conversation.Message{
			InternalID: "question-result", Role: conversation.RoleTool, ToolName: "question", ToolStatus: "success",
			Content: text, ToolDuration: 234 * time.Second,
			Attachments: attachment.Locate(text, []attachment.Target{{ReferenceID: "fixture-image", Label: "[Pasted IMG1]"}}),
		})
		app.syncAgentMessages("agent", false)
	case "thinking", "thinking-raw":
		app.AddOrchestrator("agent")
		app.handleAgentEvent(AgentEventMsg{AgentID: "agent", Type: "turn_started", Data: conversation.TurnIdentity{Generation: 1, ModelID: "test-model"}})
		var trace strings.Builder
		for i := range 40 {
			fmt.Fprintf(&trace, "Paragraph %02d holds evidence.\n\n", i)
		}
		model.stream(trace.String() + "selectable tokens stay here")
		app.chat.screen.SetClipboardCopy(func(text string) tea.Cmd { model.copied = text; return nil })
	case "details", "agents":
		for index := range 30 {
			app.AddOrchestrator(fmt.Sprintf("agent-%02d", index))
		}
		if mode == "details" {
			bindDetailFixture(app, "agent-29")
			runAppCommand(t, app, app.showAgentDetails("agent-29"))
		}
	default:
		t.Fatalf("unknown visual mode %q", mode)
	}
	program := tea.NewProgram(model, tea.WithWidthMethod(ansi.GraphemeWidth))
	app.SetProgram(program)
	if _, err := program.Run(); err != nil {
		t.Fatal(err)
	}
	app.StopAsyncIO()
	if model.observed == 0 {
		model.failures = append(model.failures, "no frame was observed")
	}
	// A constrained grid can show the rows in several observed frames (scroll
	// between F4 presses); each token must be painted in one of them.
	want := map[string][]string{
		"questions":    {"Which features would you like to see?", "Agents", "Editor"},
		"answers":      {"What should the demo open with?", "A clean question window", "[Pasted IMG1]", "Select thinking text", "Expand for full text"},
		"thinking":     {"Paragraph 39", "selectable tokens"},
		"thinking-raw": {"Paragraph 39", "selectable tokens"},
		"details":      {"Activity"},
		"agents":       {"Open agents (30)", "Previous agents"},
	}[mode]
	if model.outside {
		want = append(want, "[Pasted IMG2]")
	}
	for _, token := range want {
		if !strings.Contains(model.painted.String(), token) {
			model.failures = append(model.failures, "not painted: "+token)
		}
	}
	if strings.HasPrefix(mode, "thinking") && (model.copied != "Paragraph 39 holds evidence.\n\nselectable tokens" || !model.streamed) {
		model.failures = append(model.failures, fmt.Sprintf("native drag copied %q; streamed=%t", model.copied, model.streamed))
	}
	result := fmt.Sprintf("mode=%s observed=%d copied=%q failures=%v\n", mode, model.observed, model.copied, model.failures)
	if model.proof != "" {
		if err := os.WriteFile(model.proof, []byte(result), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if len(model.failures) > 0 {
		t.Fatal(result)
	}
}

type followupVisualModel struct {
	captureShell
	mode, proof, copied string
	observed            int
	painted             strings.Builder
	streamed, outside   bool
	failures            []string
}

func (m *followupVisualModel) Init() tea.Cmd { return tickCmd() }

func (m *followupVisualModel) stream(text string) {
	kind := reasoning.Summary
	if m.mode == "thinking-raw" {
		kind = reasoning.Raw
	}
	m.App.handleAgentEvent(AgentEventMsg{AgentID: "agent", Type: "thinking", Data: reasoning.Delta{Text: text, Kind: kind}})
}

func (m *followupVisualModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := msg.(tea.KeyPressMsg); ok {
		switch key.Code {
		case tea.KeyF2:
			if m.mode == "questions" && m.App.agents.prompt != nil {
				state := m.App.agents.prompt
				composer := state.question.CurrentComposer()
				composer.InsertText("An attachment arrived [Pasted IMG2]")
				m.App.composerChanged(m.App.answerComposer(state, composer))
				m.outside = true
			}
			return m, nil
		case tea.KeyF4:
			return m, m.observe()
		case tea.KeyF9:
			return m, tea.Quit
		}
	}
	_, cmd := m.App.Update(msg)
	if _, ok := msg.(tea.MouseMotionMsg); ok && strings.HasPrefix(m.mode, "thinking") && m.App.chat.screen.IsSelecting() && !m.streamed {
		m.stream(" and new evidence.\n\n" + strings.Repeat("More evidence arrives.\n\n", 12))
		m.streamed = true
	}
	return m, cmd
}

func (m *followupVisualModel) observe() tea.Cmd {
	src := m.App.compositor.CurrentSurface()
	grid := uv.NewScreenBuffer(src.Bounds().Dx(), src.Bounds().Dy())
	src.Draw(grid, grid.Bounds())
	var text strings.Builder
	fromX, fromY, toX, toY := -1, -1, -1, -1
	for y := range grid.Height() {
		var cells []string
		for x := range grid.Width() {
			cells = append(cells, grid.CellAt(x, y).Content)
		}
		line := strings.Join(cells, "")
		// Cell columns, not byte offsets: the rail glyphs are multibyte.
		column := func(token string) int {
			for x := range cells {
				if strings.HasPrefix(strings.Join(cells[x:], ""), token) {
					return x
				}
			}
			return -1
		}
		if strings.Contains(line, "Paragraph 39") {
			fromX, fromY = column("Paragraph 39"), y
		}
		if strings.Contains(line, "selectable tokens") {
			toX, toY = column("selectable tokens")+len("selectable tokens"), y
		}
		text.WriteString(line)
		text.WriteByte('\n')
	}
	m.painted.WriteString(text.String())
	if m.mode == "questions" && strings.Contains(text.String(), "(child-a)") {
		m.failures = append(m.failures, "internal ID painted in question title")
	}
	m.observed++
	path := m.proof + ".ready"
	line := fmt.Sprintf("READY phase=%d\nGRID phase=%d %dx%d from=%d,%d to=%d,%d\n", m.observed, m.observed, grid.Width(), grid.Height(), fromX, fromY, toX, toY)
	return func() tea.Msg {
		return os.WriteFile(path, []byte(line), 0600)
	}
}
