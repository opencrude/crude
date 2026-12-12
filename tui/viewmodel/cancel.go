package viewmodel

import (
	tea "charm.land/bubbletea/v2"

	"crude/tui/ui"
)

// stopAgentOverlay asks before a run stops.
const stopAgentOverlay ui.OverlayID = "stop-agent-confirm"

// stopTarget binds consent to one run, not to whatever work the agent
// happens to own when the user answers.
type stopTarget struct {
	agent, operation, incident, block string
	workspace, turn, recovery         uint64
}

func (m *App) currentStopTarget(id string) stopTarget {
	if !m.canCancelAgent(id) {
		return stopTarget{}
	}
	state := m.ws.AgentMgr().Node(id).State
	target := stopTarget{agent: id, workspace: m.workspaces.switchGen.Load(),
		turn: state.TurnIdentity.Generation, operation: state.ActiveCompaction.OperationID, block: state.PendingBlockID}
	if incident, ok := state.ActionableRecovery(); ok {
		target.incident, target.recovery = incident.ID, incident.Generation
	}
	return target
}

// handleCancel runs the composer's Esc ladder. Esc frees the text area before
// it cancels anything: an active selection is dropped first, then a visible
// command list closes, then the draft is cleared, and only then does Esc ask
// to stop the turn of the selected agent, the one whose tab or pane has focus.
// Agents in other tabs and panes keep running: each is stopped from its own
// pane or with Stop current run. Esc with nothing to stop is a no-op: it
// reports nothing and never re-enters a stopping boundary.
func (m *App) handleCancel() tea.Cmd {
	if m.composer.input.HasInputSelection() {
		m.composer.input.ClearInputSelection()
		return nil
	}
	if m.composer.input.DismissMentions() {
		if m.rootHost != nil {
			m.rootHost.MarkLayout()
		}
		return nil
	}
	if m.composer.input.DismissSlashSuggestions() {
		return nil
	}
	if m.composer.input.Value() != "" {
		m.composer.input.ClearDraft()
		return nil
	}
	if n := m.AgentView.ActiveNode(); n != nil {
		m.requestStopAgent(n.ID)
	}
	return nil
}

// requestStopAgent asks before it stops a run. Esc and every Stop current run
// item use it. Esc and the default choice both leave the work alone.
func (m *App) requestStopAgent(agentID string) {
	target := m.currentStopTarget(agentID)
	if target.agent == "" || m.overlayHost == nil || m.overlayHost.IsOpen(stopAgentOverlay) {
		return
	}
	keep := "Keep running"
	if target.incident != "" {
		keep = "Keep for retry"
	}
	frame := ui.BuildConfirmFrame(m.Theme, ui.ConfirmFrameSpec{
		Title:        "Stop agent",
		Question:     "Stop " + m.promptOwnerLabel(agentID) + "?",
		Detail:       "This ends the run. You can still read the conversation and send a new message.",
		Severity:     ui.ConfirmPromptWarning,
		Width:        min(60, max(36, m.width-4)),
		FocusedIndex: 1,
		Buttons:      []ui.ConfirmButtonSpec{{Label: "Stop", ActionID: ui.ConfirmActionYes}, {Label: keep, ActionID: ui.ConfirmActionCancel}},
	})
	m.agents.stopping = target
	m.openOneShotConfirm(stopAgentOverlay, frame, func(index int) tea.Cmd {
		m.agents.stopping = stopTarget{}
		if index == 0 && target == m.currentStopTarget(agentID) && m.cancelAgentTurn(agentID) {
			m.dismissAgentPromptFor(agentID)
		}
		return nil
	})
}

// closeFinishedStopPrompt removes the question when the run ended by itself.
func (m *App) closeFinishedStopPrompt() {
	target := m.agents.stopping
	if target.agent == "" || m.overlayHost == nil {
		return
	}
	if !m.overlayHost.IsOpen(stopAgentOverlay) {
		m.agents.stopping = stopTarget{}
		return
	}
	if target != m.currentStopTarget(target.agent) {
		m.agents.stopping = stopTarget{}
		m.overlayHost.Close(stopAgentOverlay)
	}
}

// canCancelAgent is the single cancel precondition for every entry point
// (Esc, palette, menus, prompts): live work, or a recovery parked for retry.
func (m *App) canCancelAgent(agentID string) bool {
	node := m.ws.AgentMgr().Node(agentID)
	return node != nil && node.State.CanStop()
}

// cancelAgentTurn stops agentID's current work and reports whether there was
// any. An idle, stopping or finished agent is left untouched: entering the
// stopping presentation without a run would never receive the terminal
// acknowledgement that clears it.
func (m *App) cancelAgentTurn(agentID string) bool {
	if agentID == "" || !m.canCancelAgent(agentID) {
		return false
	}
	state := m.ws.AgentMgr().Node(agentID).State
	if status, ok := state.ActionableRecovery(); ok {
		if cancel := m.ws.PrepareCancelAgentRecovery(agentID, status.ID, status.Generation); cancel != nil {
			m.ws.BeginAgentCancellation(agentID)
			m.dropThinkingPresentation(state)
			m.syncAgentMessages(agentID, true)
			generation := m.workspaces.switchGen.Load()
			m.runDetachedAsyncCmd(func() tea.Msg {
				return recoveryCancelResultMsg{agentID: agentID, incidentID: status.ID, generation: generation, err: cancel()}
			})
			return true
		}
	}
	m.ws.BeginAgentCancellation(agentID)
	m.dropThinkingPresentation(state)
	m.syncAgentMessages(agentID, true)
	m.ws.CancelAgent(agentID)
	return true
}
