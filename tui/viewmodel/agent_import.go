package viewmodel

import (
	"context"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/agent/provider"
	"crude/agent/session"
	"crude/core/shellport"
	"crude/tui/ui"
)

// agentSessionListTimeout limits the wait for an agent program to start and
// list its sessions.
const agentSessionListTimeout = 90 * time.Second

// agentSessionsMsg carries the sessions that an agent program keeps for the
// workspace folder.
type agentSessionsMsg struct {
	owner    shellport.Workspace
	account  provider.Account
	sessions []session.AgentSession
	err      error
}

func agentAccountName(account provider.Account) string {
	if name := strings.TrimSpace(account.Label); name != "" {
		return name
	}
	if name := strings.TrimSpace(account.Connection.Name); name != "" {
		return name
	}
	return account.ID
}

// listAgentSessions asks an agent program for the sessions that it keeps for
// this folder. The program starts for it, off the UI thread. It replays the
// session that a person picks, and the next message goes on in the program.
// Sessions that Crude can read from files stand among the earlier agents.
func (m *App) listAgentSessions(account provider.Account) tea.Cmd {
	owner := m.ws
	read := owner.PrepareAgentSessions(account.ID)
	m.Feedback.NotifyInfo("Reading the sessions of " + agentAccountName(account) + "…")
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), agentSessionListTimeout)
		defer cancel()
		sessions, err := read(ctx)
		return agentSessionsMsg{owner: owner, account: account, sessions: sessions, err: err}
	}
}

// applyAgentSessions shows the agent program's sessions to choose from.
func (m *App) applyAgentSessions(msg agentSessionsMsg) tea.Cmd {
	if msg.owner != m.ws {
		return nil
	}
	name := agentAccountName(msg.account)
	if msg.err != nil {
		m.Feedback.NotifyErrorDetail("Could not read the sessions of "+name, msg.err.Error())
		return nil
	}
	if len(msg.sessions) == 0 {
		m.Feedback.NotifyInfo(name + " has no sessions for this folder.")
		return nil
	}
	now := time.Now()
	held := make(map[string]string)
	for _, item := range msg.sessions {
		if item.CrudeSession != "" {
			held[item.ID] = item.CrudeSession
		}
	}
	model := newCommandPaletteModel(m.Theme, func(id string) tea.Cmd {
		m.overlayHost.Close(ui.OverlayCommandPalette)
		if crudeSession, ok := held[id]; ok {
			// One agent session is imported one time. Open the Crude
			// session that holds it.
			m.Feedback.NotifyInfo("This session is already in Crude. Crude opened it.")
			return m.remoteSessionCommand(crudeSession)
		}
		return m.importAgentSession(msg.account, id)
	}, m.actionRegistry)
	model.items = nil
	model.searchPlaceholder = "search sessions"
	for _, item := range msg.sessions {
		label := strings.Join(strings.Fields(item.Title), " ")
		if label == "" {
			label = "Session without a title"
		}
		if item.CrudeSession != "" {
			label += " (in Crude)"
		}
		model.items = append(model.items, cmdEntry{ID: item.ID, Label: label, Shortcut: ui.RelativeAge(item.UpdatedAt, now)})
	}
	model.applyFilter()
	_, cmd := m.openCommandPicker(model, "Continue a session of "+name)
	return cmd
}

// importAgentSession makes and opens a Crude session from the agent session,
// in its own tab, like a fork.
func (m *App) importAgentSession(account provider.Account, agentSession string) tea.Cmd {
	if busy, kept := m.sessionLifecycleBusy(func() tea.Cmd { return m.importAgentSession(account, agentSession) }); busy {
		if !kept {
			m.Feedback.NotifyInfo("Wait for the session to open, then import the session again.")
		}
		return nil
	}
	m.sessions.noteSessionRequested()
	m.sessions.lifecycleSequence++
	sequence, owner := m.sessions.lifecycleSequence, m.ws
	m.sessions.lifecyclePending = true
	return func() tea.Msg {
		result := owner.ImportAgentSession(account.ID, "", agentSession)
		return remoteSessionReadyMsg{owner: owner, sequence: sequence, result: result, imported: agentAccountName(account)}
	}
}

// sessionRunsAgentProgram reports whether the main agent of the active session
// runs in an agent program through ACP.
func (m *App) sessionRunsAgentProgram() bool { return m.sessionAgentProgram() != "" }

// sessionAgentProgram names the agent program that runs the main agent of the
// active session through ACP. It is empty when a model runs the agent.
func (m *App) sessionAgentProgram() string {
	owner := m.ActiveSession
	if owner == nil || owner.Settings == nil || m.ws == nil {
		return ""
	}
	account, ok := m.ws.AllAccounts()[owner.Settings.Effective.AccountID]
	if !ok || !strings.EqualFold(account.Connection.APIStandard, provider.AgentProtocolID) {
		return ""
	}
	return agentAccountName(account)
}
