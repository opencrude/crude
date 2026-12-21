package viewmodel

import (
	"os"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/types/conversation"
	"crude/types/reasoning"
	"crude/workspace/agentstate"
)

// TestModelHandoffVisualAcceptance drives the real shell through a model
// change without a provider request, for scripts/tuishot.sh. The root works
// while its child waits for a parent's model change. F5 opens the child's
// details (pending model), F3 starts the Errand handoff of the root (strip),
// F4 settles it (transcript row) and F9 exits.
func TestModelHandoffVisualAcceptance(t *testing.T) {
	if os.Getenv("CRUDE_VISUAL_MODEL_HANDOFF") != "1" {
		t.Skip("dedicated sequential terminal capture")
	}
	app, ws := newRealShellApp(t)
	app.Tree.Visible = false
	app.onboarding.trust.askedOwner, app.onboarding.trust.askedGen = app.ws, app.workspaces.switchGen.Load()
	app.AddOrchestrator("root")
	node := ws.AgentMgr.Node("root")
	node.Model, node.Label = "gpt-6.2-sol", "Main Agent"
	node.State.Messages.AppendMessage(conversation.Message{Role: conversation.RoleAssistant,
		Content: "I read the release notes. Settings now select another model; the next request uses it after Errand prepares the context."})
	app.syncAgentMessages(node.ID, false)
	ws.ApplyAgentEvent(agentstate.Event{AgentID: "child", Type: "sub_agent_started", Data: map[string]string{"agent_id": "child", "parent_id": "root", "agent_name": "Reviewer", "category": "researcher", "model": "gpt-6.2-sol"}})
	ws.ApplyAgentEvent(agentstate.Event{AgentID: "child", Type: "thinking", Data: reasoning.Delta{Text: "Checking the diff.", Kind: reasoning.Provisional}})
	ws.ApplyAgentEvent(agentstate.Event{AgentID: "child", Type: "connection_pending", Data: conversation.TurnIdentity{ModelID: "glm-5.3-flash:cloud"}})
	model := &modelHandoffVisualModel{App: app}
	program := tea.NewProgram(model, tea.WithWidthMethod(ansi.GraphemeWidth))
	app.SetProgram(program)
	if _, err := program.Run(); err != nil {
		t.Fatal(err)
	}
}

type modelHandoffVisualModel struct{ captureShell }

func (*modelHandoffVisualModel) Init() tea.Cmd { return tickCmd() }

func (m *modelHandoffVisualModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	data := map[string]any{"request_id": "visual-handoff", "trigger": "model_change", "role": "root",
		"model_id": "ollama/deepseek-v4.1-flash", "writer": "errand", "stage": 2, "completed_stages": 1,
		"stage_count": 4, "stage_label": "Distilling work", "before_tokens": 182000}
	if key, ok := msg.(tea.KeyPressMsg); ok {
		switch key.Code {
		case tea.KeyF5:
			bindDetailFixture(m.App, "root")
			cmd := m.App.showAgentDetails("child")
			m.App.forceFrame()
			return m, cmd
		case tea.KeyF3:
			_, cmd := m.App.Update(AgentMsg{AgentID: "root", Type: "context_compaction_started", Data: data})
			m.App.forceFrame()
			return m, cmd
		case tea.KeyF4:
			data["stage"], data["completed_stages"], data["after_tokens"] = 4, 4, 14000
			_, cmd := m.App.Update(AgentMsg{AgentID: "root", Type: "context_compacted", Data: data})
			m.App.forceFrame()
			return m, cmd
		case tea.KeyF9:
			return m, tea.Quit
		}
	}
	_, cmd := m.App.Update(msg)
	return m, cmd
}
