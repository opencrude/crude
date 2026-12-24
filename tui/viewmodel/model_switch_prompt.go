package viewmodel

import (
	"encoding/json"

	tea "charm.land/bubbletea/v2"

	"crude/types/conversation"
	"crude/types/setting"
)

func (m *App) resolveModelSwitch(state *agentPromptState, choice string, remember bool) tea.Cmd {
	if !conversation.ModelSwitchChoice(choice) || state.confirmation.DecisionPending() {
		return nil
	}
	req := state.request
	current := func() bool {
		node := m.ws.AgentMgr().Node(req.agentID)
		return m.agents.promptForScreen(state.confirmation) == state && node != nil && node.State != nil && node.State.PendingBlockID == req.blockID
	}
	if !current() {
		return nil
	}
	resolve := func() tea.Cmd {
		if !m.ws.ResolveConfirmation(req.agentID, req.blockID, choice) {
			state.confirmation.SetDecisionPending(false)
			m.agentPromptChanged(state)
			m.Feedback.NotifyError("This change of model does not wait for a choice any more.")
			return nil
		}
		m.removeAgentPrompt(state)
		m.openNextAgentPrompt()
		return nil
	}
	if !remember || choice == conversation.ModelSwitchCancel {
		return resolve()
	}
	mode := setting.ModelSwitchCompact
	if choice == conversation.ModelSwitchKeep {
		mode = setting.ModelSwitchKeep
	}
	value, _ := json.Marshal(mode)
	state.confirmation.SetDecisionPending(true)
	m.agentPromptChanged(state)
	return m.saveRememberedChoice("model_switch_context", value, current, resolve, func() {
		state.confirmation.SetDecisionPending(false)
		state.confirmation.ClearRememberChoice()
		m.agentPromptChanged(state)
	})
}
