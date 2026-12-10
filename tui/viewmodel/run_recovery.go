package viewmodel

import (
	tea "charm.land/bubbletea/v2"

	settingsui "crude/tui/screens/settingspages"
	"crude/types/setting"
	"crude/types/usertext"
)

type recoveryRetryResultMsg struct {
	agentID, incidentID string
	generation          uint64
	err                 error
}

type recoveryCancelResultMsg recoveryRetryResultMsg

func (m *App) canRetryAgentRecovery(agentID string) bool {
	if m.ws.AgentMgr() == nil {
		return false
	}
	node := m.ws.AgentMgr().Node(agentID)
	if node == nil {
		return false
	}
	_, ok := node.State.ActionableRecovery()
	return ok
}

func (m *App) retryAgentRecovery(agentID string) tea.Cmd {
	if !m.canRetryAgentRecovery(agentID) {
		if m.Feedback != nil {
			m.Feedback.NotifyInfo("This agent has no stopped run to continue.")
		}
		return nil
	}
	status := m.ws.AgentMgr().Node(agentID).State.RecoveryStatus()
	run := m.ws.PrepareAgentRecovery(agentID, status.ID, status.Generation)
	if run == nil {
		return nil
	}
	generation := m.workspaces.switchGen.Load()
	return func() tea.Msg {
		return recoveryRetryResultMsg{agentID: agentID, incidentID: status.ID, generation: generation, err: run()}
	}
}

func (m *App) applyRecoveryRetryResult(result recoveryRetryResultMsg) {
	if result.generation != m.workspaces.switchGen.Load() || m.ws.AgentMgr() == nil || m.Feedback == nil {
		return
	}
	if node := m.ws.AgentMgr().Node(result.agentID); node == nil || node.State == nil ||
		node.State.RecoveryStatus().ID != result.incidentID {
		return
	}
	if result.err != nil {
		m.Feedback.NotifyInfo(usertext.Failure("Crude did not continue the run", result.err))
	}
	// Success comes from the owner's recovery event, never an optimistic UI phase.
}

func (m *App) applyRecoveryCancelResult(result recoveryCancelResultMsg) {
	if result.generation != m.workspaces.switchGen.Load() || m.ws.AgentMgr() == nil || result.err == nil {
		return
	}
	node := m.ws.AgentMgr().Node(result.agentID)
	if node == nil || node.State == nil || node.State.RecoveryStatus().ID != result.incidentID {
		return
	}
	m.ws.RejectAgentRecoveryCancellation(result.agentID, result.incidentID)
	if m.Feedback != nil {
		m.Feedback.NotifyInfo(usertext.Failure("Crude did not stop the run", result.err))
	}
}

func (m *App) openNetworkSettings() {
	m.openSettingsPage(setting.ScopeApplication, settingsui.PageConnection, "")
}
