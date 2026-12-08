package viewmodel

import (
	tea "charm.land/bubbletea/v2"

	"crude/agent/provider"
	"crude/workspace/agentstate"
)

// Test drivers. Production code submits input and settles agents through the
// prepared-input path and the domain event reducer; these helpers give tests a
// short entry to the same paths.

func (m *App) submitInput(sessionID, text string, refIDs []string) tea.Cmd {
	return m.submitPreparedInput(sessionID, provider.InputWithRefs(text, refIDs), m.composer.input.DraftRevision())
}

// handleSubAgentCompleted applies a completion event like production does.
func (m *App) handleSubAgentCompleted(evt agentstate.Event) {
	if evt.AgentID == "" {
		if data, ok := evt.Data.(map[string]string); ok {
			evt.AgentID = data["agent_id"]
		}
	}
	change := m.ws.ApplyAgentEvent(evt)
	if change.Accepted {
		m.presentAgentReduction(change)
	}
}

func (m *App) finishAgentPrompt() {
	m.removeAgentPrompt(m.agents.prompt)
	m.openNextAgentPrompt()
}

func (m *App) completeSubAgent(agentID string) {
	node := m.ws.AgentMgr().Node(agentID)
	if node == nil || node.State == nil || node.Parent == nil {
		return
	}
	status := node.State.Status
	if status == "" || status == "running" {
		status = "completed"
	}
	change := m.ws.ApplyAgentEvent(agentstate.Event{AgentID: agentID, Type: "sub_agent_completed", Data: map[string]string{"agent_id": agentID, "status": status}})
	if change.Accepted {
		m.archiveSubAgentTab(agentID)
	}
}

func (m *App) agentForView() *agentstate.State {
	if n := m.AgentView.ActiveNode(); n != nil && n.State != nil {
		return n.State
	}
	for _, n := range m.ws.AgentMgr().AllNodes() {
		if n.State != nil {
			return n.State
		}
	}
	return nil
}
