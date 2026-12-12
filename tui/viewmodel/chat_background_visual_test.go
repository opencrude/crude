package viewmodel

import (
	"os"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/types/conversation"
	"crude/types/reasoning"
	"crude/workspace/subpane"
)

// Opt-in production-shell fixture for scripts/tuishot.sh. It uses no provider
// calls or user data. F2 toggles Board disclosure, F3 switches light/dark, F4
// settles thinking, and F9 exits.
func TestChatBackgroundVisualAcceptance(t *testing.T) {
	if os.Getenv("CRUDE_VISUAL_CHAT_BACKGROUNDS") != "1" {
		t.Skip("requires sequential scripts/tuishot.sh in a dedicated terminal")
	}
	app := newFullTestApp(t)
	wsOf(app).Logger = stubLogger{}
	app.width, app.height = 160, 40
	app.AddOrchestrator("background-owner")
	state := app.ws.AgentMgr().Node("background-owner").State
	state.Messages.AppendMessage(conversation.Message{Role: conversation.RoleAssistant,
		Content: "Regular replies stay on the chat background. Special elements form distinct full-width bands."})
	for _, c := range specialChatBackgroundCases()[:3] {
		for _, message := range c.messages {
			state.Messages.AppendMessage(message)
		}
	}
	pane := app.ws.PaneMgr().Ensure("visual-child", subpane.PaneAgent, "Asha · Researcher")
	pane.Messages.AppendMessage(conversation.Message{
		Role: conversation.RoleTool, ToolName: "read_file", ToolArgs: "parser.go", ToolStatus: conversation.ToolStatusSuccess,
	})
	app.subPaneProjections.Get(pane.ID, pane.Type)
	app.subPaneProjections.SyncFromWorkspace(pane.ID, pane.Messages, false)
	state.Messages.AppendMessage(conversation.Message{InternalID: "spawn", Role: conversation.RoleTool, SubPaneID: pane.ID})
	app.syncAgentMessages(state.ID, false)
	app.handleAgentEvent(AgentEventMsg{AgentID: state.ID, Type: "thinking",
		Data: reasoning.Delta{Kind: reasoning.Raw,
			Text: strings.Repeat("Inspect the exact source and retained evidence before choosing the authoritative owner.\n", 40)}})
	model := &chatBackgroundVisualModel{captureShell: captureShell{App: app}, ownerID: state.ID}
	program := tea.NewProgram(model, tea.WithWidthMethod(ansi.GraphemeWidth))
	app.SetProgram(program)
	if _, err := program.Run(); err != nil {
		t.Fatal(err)
	}
}

type chatBackgroundVisualModel struct {
	captureShell
	ownerID string
	light   bool
}

func (m *chatBackgroundVisualModel) Init() tea.Cmd { return nil }

func (m *chatBackgroundVisualModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := msg.(tea.KeyPressMsg); ok {
		switch key.Code {
		case tea.KeyF2:
			m.App.subPaneProjections.Existing(m.ownerID).renderer.ToggleDisclosure("board")
			return m, nil
		case tea.KeyF3:
			m.light = !m.light
			preset := "dark"
			if m.light {
				preset = "light"
			}
			m.App.ApplyThemePreset(preset)
			return m, nil
		case tea.KeyF4:
			m.App.handleAgentEvent(AgentEventMsg{AgentID: m.ownerID, Type: "done",
				Data: map[string]any{"reason": "completed"}})
			renderer := m.App.subPaneProjections.Existing(m.ownerID).renderer
			for _, message := range m.App.ws.AgentMgr().Node(m.ownerID).State.Messages.Messages() {
				if message.Role == conversation.RoleThinking {
					renderer.ToggleDisclosure(message.InternalID)
				}
			}
			return m, nil
		case tea.KeyF9:
			return m, tea.Quit
		}
	}
	_, cmd := m.App.Update(msg)
	return m, cmd
}

// TestDesktopActivityVisualAcceptance drives the actual shell paint used by
// tuishot. The test never launches a desktop server or sends a real click.
func TestDesktopActivityVisualAcceptance(t *testing.T) {
	if os.Getenv("CRUDE_VISUAL_MCP_ACTIVITY") != "1" {
		t.Skip("requires sequential tuishot capture")
	}
	app := newEditorPaintApp(t, t.TempDir())
	app.Tree.Visible = false
	app.AddOrchestrator("desktop-work")
	app.onboarding.trust.askedOwner, app.onboarding.trust.askedGen = app.ws, app.workspaces.switchGen.Load()
	state := app.ws.AgentMgr().Node("desktop-work").State
	for _, message := range []conversation.Message{{InternalID: "ask", Role: conversation.RoleUser, Content: "Inspect the settings window."}, {InternalID: "click", Role: conversation.RoleTool, ToolName: "mcp__desktop__Click", ToolStatus: "success", Content: "Clicked the settings tab."}, {InternalID: "think", Role: conversation.RoleThinking, Content: "Check the visible selection."}, {InternalID: "shot", Role: conversation.RoleTool, ToolName: "mcp__desktop__Screenshot", ToolStatus: "success", Content: "Captured the settings window."}, {InternalID: "failed", Role: conversation.RoleTool, ToolName: "mcp__desktop__App", ToolStatus: "error", Content: "Window not found."}} {
		state.Messages.AppendMessage(message)
	}
	app.syncAgentMessages(state.ID, false)
	m := &desktopActivityCapture{captureShell: captureShell{App: app}}
	program := tea.NewProgram(m, tea.WithWidthMethod(ansi.GraphemeWidth))
	app.SetProgram(program)
	if _, err := program.Run(); err != nil {
		t.Fatal(err)
	}
	if !m.seen {
		t.Fatal("desktop group or failed call was not painted")
	}
}

type desktopActivityCapture struct {
	captureShell
	seen bool
}

func (m *desktopActivityCapture) Init() tea.Cmd { return tickCmd() }
func (m *desktopActivityCapture) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := msg.(tea.KeyPressMsg); ok && key.Code == tea.KeyF9 {
		return m, tea.Quit
	}
	_, cmd := m.App.Update(msg)
	if !m.seen && m.App.mainSurf != nil {
		screen := bufferPlain(m.App.mainSurf.Buffer())
		if strings.Contains(screen, "Used 2 MCP tools") && strings.Contains(screen, "MCP App") {
			m.seen = true
			return m, tea.Batch(cmd, func() tea.Msg { return os.WriteFile(os.Getenv("CRUDE_CAPTURE_EVIDENCE"), []byte("grouped\n"), 0600) })
		}
	}
	return m, cmd
}
