package viewmodel

import (
	"context"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/agent/provider"
	"crude/internal/damagedsession"
	"crude/internal/retry"
	"crude/tui/screens/panelchrome"
	"crude/tui/ui"
	"crude/types/statuscenter"
	"crude/workspace"
	"crude/workspace/agentstate"
)

const (
	// The workspace agent is background inventory. The shell opens it after it
	// has had time to paint and only while the user is not working, so it never
	// competes with a restore, switch or first input. Work for Errand does not
	// wait for a quiet shell: it starts as soon as the lifecycle slot is free.
	errandEnsureStartupDelay = 2 * time.Second
)

// workspaceErrandAgent returns the root agent of this workspace's open Errand
// session, or "" when none is open.
func (m *App) workspaceErrandAgent() string {
	if m.ws == nil {
		return ""
	}
	for id, sess := range m.ws.SessionsByAgent() {
		if workspace.SessionIsErrand(sess) {
			return id
		}
	}
	return ""
}

func (m *App) isErrandAgent(id string) bool {
	if m.ws == nil || m.ws.AgentMgr() == nil {
		return false
	}
	root := m.ws.AgentMgr().OrchestratorFor(id)
	return root != nil && workspace.SessionIsErrand(m.ws.SessionsByAgent()[root.ID])
}

// agentLabel is the shell's one display name for an agent. The workspace's
// Errand root is always "Errand", not its generated session name, so its tab,
// header, notices, tooltip and prompts name the same agent.
func (m *App) agentLabel(node *agentstate.Node) string {
	label := m.agentName(node)
	nerd := panelchrome.NerdFont(m.Theme)
	if node != nil && m.drivenAgent(node.ID) {
		label = ui.IconText(ui.DrivenIcon.ForFont(nerd), label)
	}
	if node != nil && m.incognitoAgent(node.ID) && label != "Errand" {
		return ui.IconText(ui.IncognitoIcon.ForFont(nerd), label)
	}
	return label
}

// agentName is agentLabel without the Incognito and MCP marks, for a
// surface that shows the marks on its own, such as the phone app bar.
func (m *App) agentName(node *agentstate.Node) string {
	if node != nil && node.IsOrchestrator() && workspace.SessionIsErrand(m.ws.SessionsByAgent()[node.ID]) {
		return "Errand"
	}
	return workspace.AgentDisplayLabel(node)
}

// agentStatus is the short user text of an agent's state for tab tooltips.
func (m *App) agentStatus(id string) string {
	activity := m.ws.AgentActivity(id)
	switch activity.Status.Phase {
	case statuscenter.AgentApproval, statuscenter.AgentQuestion:
		return "needs an answer"
	case statuscenter.AgentFailed, statuscenter.AgentNeedsAttention, statuscenter.AgentInterrupted:
		return "needs attention"
	case statuscenter.AgentCancelled:
		return "stopped"
	case statuscenter.AgentBackground:
		return activity.Status.Detail
	case statuscenter.AgentCompleted:
		return "finished"
	case statuscenter.AgentCancelling:
		return "stopping"
	}
	if activity.Active {
		return "running"
	}
	return "idle"
}

// openWorkspaceErrand opens Errand like any other agent, as a tab. Before the
// core has returned it, the request waits and the tab opens when it arrives.
// A failed start opens Errand's settings, where the cause can be fixed.
func (m *App) openWorkspaceErrand() tea.Cmd {
	// This is an explicit user navigation. The panel must not retain the
	// keyboard after it opens the agent's normal composer.
	m.setFocusInput()
	if id := m.workspaceErrandAgent(); id != "" {
		m.restoreAgent(id)
		return nil
	}
	if m.errand.ensureFailed {
		if m.Feedback != nil && m.errand.ensureError != "" {
			m.Feedback.NotifyError(m.errand.ensureError)
		}
		return m.openApplicationAgent("role/errand")
	}
	m.errand.openRequested = true
	m.errand.ensureScheduled = true
	m.errand.ensureEarliest = time.Time{}
	return m.ensureWorkspaceErrand()
}

// requestWorkspaceErrandEnsure schedules the background open of Errand. The
// tick starts it after the startup delay and a quiet period without user work.
func (m *App) requestWorkspaceErrandEnsure() {
	if m.ws == nil {
		return
	}
	m.errand.ensureScheduled = true
	m.errand.ensureEarliest = time.Now().Add(errandEnsureStartupDelay)
	m.errand.ensureFailed = false
}

// workspaceErrandTick is the only automatic start point. It yields to user
// work, history restore and any lifecycle operation already in flight.
func (m *App) workspaceErrandTick(now time.Time) tea.Cmd {
	if !m.errand.ensureScheduled || m.errand.ensureInFlight || m.errand.ensureFailed {
		return nil
	}
	if id := m.workspaceErrandAgent(); id != "" {
		m.errand.ensureScheduled = false
		return m.deliverErrandOrders(id)
	}
	if now.Before(m.errand.ensureEarliest) || m.sessions.lifecyclePending || m.workspaces.attachPending ||
		m.history.operation != nil || m.history.safetyOperation != nil {
		return nil
	}
	if !m.errandAsked() && (!m.shellInputQuiet(now) || m.ws.ErrandPolicy().Quiet) {
		return nil
	}
	return m.ensureWorkspaceErrand()
}

// errandAsked reports that a person or waiting work needs Errand now.
func (m *App) errandAsked() bool { return len(m.errand.orders) > 0 || m.errand.openRequested }

// ensureWorkspaceErrand asks the core for the workspace's one Errand: it reuses,
// resumes or creates it. The agent reaches this shell as normal inventory and
// never takes the user's tab.
func (m *App) ensureWorkspaceErrand() tea.Cmd {
	if m.ws == nil || m.errand.ensureInFlight || m.workspaceErrandAgent() != "" {
		return nil
	}
	if m.sessions.lifecyclePending || m.workspaces.attachPending {
		return nil
	}
	m.errand.ensureScheduled = false
	m.errand.ensureInFlight = true
	msg := remoteSessionReadyMsg{errand: true}
	if !m.errandAsked() {
		msg.errandPolicy = m.ws.ErrandPolicy().Generation
	}
	return m.sessionCommand(msg)
}

// applyErrandEnsure settles one ensure result. Busy admission tries again later.
// Any other failure is reported only when work was waiting for Errand; an
// automatic open stays silent so a new user is not interrupted before setup.
func (m *App) applyErrandEnsure(result *workspace.NewSessionResult) tea.Cmd {
	m.errand.ensureInFlight = false
	if result != nil && result.Error == "" {
		m.errand.ensureFailed = false
		m.errand.ensureError = ""
		if m.ws.AgentMgr().Node(result.OrchID) != nil {
			m.addOrchestrator(result.OrchID, false)
		}
		return m.deliverErrandOrders(result.OrchID)
	}
	if result != nil && (result.Busy || result.Error == context.Canceled.Error()) {
		// Errand's policy changed on the way, or the slot was taken.
		m.errand.ensureScheduled = true
		m.errand.ensureEarliest = time.Now().Add(retry.Clamp(errandEnsureStartupDelay))
		return nil
	}
	m.errand.ensureFailed = true
	m.errand.ensureScheduled = false
	detail := "Errand could not start. Check the Errand model in Settings."
	switch {
	case result != nil && result.Damaged:
		detail = damagedsession.Err.UserText()
	case result != nil && result.NeedsAccount:
		detail = "Errand needs an account. Choose an account in Settings."
	case result != nil && result.NeedsModel:
		detail = "Errand needs a model. Choose a model in Settings."
	}
	m.errand.ensureError = detail
	if (len(m.errand.orders) > 0 || m.errand.openRequested) && m.Feedback != nil {
		m.Feedback.NotifyError(detail)
	}
	m.errand.openRequested = false
	return nil
}

// deliverErrandOrders uses the normal input owner, including its wait for replica
// inventory. Multiple tasks cannot overwrite each other while the agent opens.
func (m *App) deliverErrandOrders(id string) tea.Cmd {
	if len(m.errand.orders) == 0 || id == "" {
		return nil
	}
	commands := make([]tea.Cmd, 0, len(m.errand.orders))
	for _, order := range m.errand.orders {
		commands = append(commands, m.submitFirstInput(id, order))
	}
	m.errand.orders = nil
	return tea.Sequence(commands...)
}

// resetWorkspaceErrand forgets the previous attachment's Errand presentation.
// The session itself remains workspace-owned and is found again on attach.
// Work for the previous workspace's Errand is not carried to another project.
func (m *App) resetWorkspaceErrand() {
	m.errand.prepared = nil
	m.errand.ensureInFlight = false
	m.sessions.lifecycleAfterErrand = nil
	m.errand.orders = nil
	m.errand.ensureError = ""
	m.errand.openRequested = false
	m.requestWorkspaceErrandEnsure()
}

// prepareErrandAgent keeps Errand out of the way: the first time this shell sees
// it, it is minimized unless the user opened it. Approval defaults belong to
// the core session lifecycle; this presentation path does no RPC or persistence.
func (m *App) prepareErrandAgent(id string, open bool) {
	if id == "" || m.ws == nil || m.ws.AgentMgr() == nil || m.ws.AgentMgr().Node(id) == nil || m.errand.prepared[id] {
		return
	}
	if m.errand.prepared == nil {
		m.errand.prepared = map[string]bool{}
	}
	m.errand.prepared[id] = true
	if !open {
		m.minimizeAgent(id)
	}
}

// taskWorkspaceErrand sends a work order to this workspace's Errand. The chat
// shows display, not the full order. When Errand is not open yet, the order
// waits and Errand opens as soon as no other session work runs. The user keeps
// their tab: Errand asks for attention with modal prompts, and the user can
// open it from the Agents panel like any other agent.
func (m *App) taskWorkspaceErrand(text, display string) tea.Cmd {
	input := provider.UserInput{Text: text, DisplayText: display, Origin: provider.OriginHuman}
	if id := m.workspaceErrandAgent(); id != "" {
		m.prepareErrandAgent(id, false)
		return m.submitPreparedInput(id, input, 0)
	}
	m.errand.orders = append(m.errand.orders, input)
	m.errand.ensureScheduled = true
	m.errand.ensureEarliest = time.Time{}
	m.errand.ensureFailed = false
	m.errand.ensureError = ""
	// A busy slot is not an error: the tick starts Errand when it is free.
	return m.ensureWorkspaceErrand()
}
