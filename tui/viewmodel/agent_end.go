package viewmodel

import (
	tea "charm.land/bubbletea/v2"

	"crude/tui/ui"
	"crude/workspace"
)

// agentRunItems stop, continue and end one agent. The menu of its tab and the
// menu of its row have the same ones. Errand is permanent: it cannot end.
func (m *App) agentRunItems(id string) []ui.ContextMenuItem {
	var items []ui.ContextMenuItem
	if m.canCancelAgent(id) {
		items = append(items, ui.ContextMenuItem{Label: "Stop agent", Mark: m.menuMark(ui.StopIcon), Action: func() { m.requestStopAgent(id) }})
	}
	if m.canRetryAgentRecovery(id) {
		items = append(items, ui.ContextMenuItem{Label: "Continue run", Mark: m.menuMark(ui.RunIcon), Action: func() { m.runDetachedAsyncCmd(m.retryAgentRecovery(id)) }})
	}
	if m.canEndAgent(id) {
		items = append(items, ui.ContextMenuItem{Label: "End agent", Mark: m.menuMark(ui.PowerIcon), Action: func() { m.runDetachedAsyncCmd(m.endAgents(id)) }})
	}
	return items
}

func (m *App) canEndAgent(id string) bool {
	return m.ws.AgentMgr().Node(id) != nil && !workspace.SessionIsErrand(m.ws.SessionsByAgent()[id])
}

// stopAgents stops the current work of several agents after one question.
func (m *App) stopAgents(ids ...string) tea.Cmd {
	if len(ids) == 1 {
		m.requestStopAgent(ids[0])
		return nil
	}
	var targets []stopTarget
	for _, id := range ids {
		if target := m.currentStopTarget(id); target.agent != "" {
			targets = append(targets, target)
		}
	}
	stop := func(targets []stopTarget) tea.Cmd {
		for _, target := range targets {
			m.stopAgentRun(target)
		}
		return nil
	}
	if m.ws.AppDefaults().UI.SkipAgentStopConfirmation {
		return stop(targets)
	}
	reviewBatch(m, "stop-selected-agents", "Stop", "agent", "This ends their current work. You can still read the conversations and send new messages.",
		targets, func(target stopTarget) string { return m.promptOwnerLabel(target.agent) }, stop)
	return nil
}

// endAgents ends agents and closes their tabs. It asks once when that stops
// work or deletes an incognito conversation. An idle agent only moves to
// Previous agents.
func (m *App) endAgents(ids ...string) tea.Cmd {
	working, private := 0, 0
	for _, id := range ids {
		if m.canCancelAgent(id) {
			working++
		}
		if session := m.ws.SessionsByAgent()[id]; session != nil && session.Incognito {
			private++
		}
	}
	end := func(ids []string) tea.Cmd {
		for _, id := range ids {
			m.terminateAgent(id)
		}
		return nil
	}
	if private == 0 && (working == 0 || m.ws.AppDefaults().UI.SkipAgentStopConfirmation) {
		return end(ids)
	}
	detail := "Crude stops the current work and keeps the conversation."
	switch {
	case private == len(ids):
		detail = "Crude deletes an incognito conversation when its agent ends."
	case private > 0:
		detail += " It deletes incognito conversations."
	}
	reviewBatch(m, "end-agents", "End", "agent", detail, ids, m.promptOwnerLabel, end)
	return nil
}
