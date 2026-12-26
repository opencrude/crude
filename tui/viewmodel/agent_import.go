package viewmodel

import (
	"cmp"
	"context"
	"slices"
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

// agentAccounts returns the accounts that run an agent program over ACP, in
// name order.
func agentAccounts(all map[string]provider.Account) []provider.Account {
	var accounts []provider.Account
	for _, account := range all {
		if _, room := provider.CleanRoomOf(account.Connection); room {
			// Crude in a clean room keeps no sessions to import.
			continue
		}
		if strings.EqualFold(account.Connection.APIStandard, provider.AgentProtocolID) {
			accounts = append(accounts, account)
		}
	}
	slices.SortFunc(accounts, func(a, b provider.Account) int {
		return cmp.Or(cmp.Compare(strings.ToLower(agentAccountName(a)), strings.ToLower(agentAccountName(b))), cmp.Compare(a.ID, b.ID))
	})
	return accounts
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

// importAgentSessionCommand asks an agent program for its sessions: choose
// the program, then one of the sessions that it keeps for this folder. The
// program replays the chosen session, which it can record in its own files,
// so this is for continuing a session in that program. The session opens in
// Crude with all that the program replayed, and the next message continues
// it there. /import reads sessions from the agents' files without starting
// them; this is its "Ask an agent program" choice.
func (m *App) importAgentSessionCommand() tea.Cmd {
	accounts := agentAccounts(m.ws.AllAccounts())
	switch len(accounts) {
	case 0:
		m.Feedback.NotifyInfo("To import a session, add an account for an agent program, such as Claude Code or Codex, in Settings > Accounts.")
		return nil
	case 1:
		return m.listAgentSessions(accounts[0])
	}
	model := newCommandPaletteModel(m.Theme, func(id string) tea.Cmd {
		m.overlayHost.Close(ui.OverlayCommandPalette)
		for _, account := range agentAccounts(m.ws.AllAccounts()) {
			if account.ID == id {
				return m.listAgentSessions(account)
			}
		}
		m.Feedback.NotifyError("The account is not available. Select another agent program.")
		return nil
	}, m.actionRegistry)
	model.items = nil
	model.searchPlaceholder = "search agent programs"
	for _, account := range accounts {
		model.items = append(model.items, cmdEntry{ID: account.ID, Label: agentAccountName(account)})
	}
	model.applyFilter()
	_, cmd := m.openCommandPicker(model, "Continue a session of")
	return cmd
}

// listAgentSessions reads the agent program's sessions off the UI thread.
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
