package viewmodel

import (
	"context"
	"fmt"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/screens/confirmation"
	"crude/tui/ui"
	"crude/types/usertext"
	"crude/workspace/commandrun"
)

const terminalRightsOverlay ui.OverlayID = "terminal-rights"

type accessResultMsg struct {
	generation uint64
	action     string
	err        error
}

func shellAccessTarget(id string, v commandrun.AccessView) (string, string) {
	if id == "" || !v.Core && !v.Shell && !v.Terminals {
		return "", ""
	}
	label := "Admin"
	if !v.Windows {
		label = "Root"
	}
	if !v.Core && !v.Shell {
		label = "Access"
	}
	if v.Lost {
		label = "Access lost"
	}
	return fmt.Sprintf("%s\x00%s:%d", id, v.Owner, v.Generation), label
}

func (m *App) toggleAgentAccess(id string) tea.Cmd {
	v := m.ws.ShellRights(id)
	switch {
	case v.Core:
		m.Feedback.NotifyInfo("Crude has administrator or root rights. Stop Crude and start it as a standard user.")
	case id == "" || v.Owner == "":
		m.Feedback.NotifyError("Open a live agent to request access.")
	case v.Shell || v.Terminals:
		return m.sendAccessDecision(commandrun.AccessDecision{AgentID: id, Action: "revoke", Owner: v.Owner, Generation: v.Generation})
	case v.Pending != "":
		m.syncAccessPrompt(id)
	case m.refuseRemoteAccess(v, ""):
		return nil
	default:
		v.Purpose = "shell"
		m.offerShellAccess(id, v)
	}
	return nil
}

func (m *App) syncAccessPrompt(id string) {
	v := m.ws.ShellRights(id)
	for _, p := range m.agents.prompts {
		if d := p.request.access; d != nil && d.AgentID == id {
			if d.Owner == v.Owner && d.Generation == v.Generation && d.Pending == v.Pending {
				return
			}
			m.removeAgentPrompt(p)
			break
		}
	}
	if v.Pending != "" {
		m.offerShellAccess(id, v)
	}
}

func (m *App) offerShellAccess(id string, v commandrun.AccessView) {
	node := m.ws.AgentMgr().Node(id)
	if node == nil {
		return
	}
	name := m.agentName(node)
	role := "administrator"
	if !v.Windows {
		role = "root"
	}
	question := "Grant " + role + " rights?"
	target := name + " can run commands and use terminals as " + role + "."
	if v.Purpose != "shell" {
		if v.Account != "" {
			role = v.Account
		}
		question = "Allow terminals as " + role + "?"
		target = name + " can control terminals as " + role + "."
		if v.Purpose == "terminal" {
			target += " Crude will open a new terminal."
		} else {
			target += " The terminal is already open, so the system does not ask again."
		}
	}
	if v.Windows && v.Account == "" && v.Purpose != "use" {
		target += " Windows asks if there is no recent approval."
	}
	d := commandrun.AccessDecision{AgentID: id, Action: "grant", Pending: v.Pending, Owner: v.Owner, Generation: v.Generation}
	key := "access:" + v.Pending
	if v.Pending != "" {
		d.Action = "approve"
	}
	m.enqueueAgentConfirmation(agentPromptRequest{
		kind: agentPromptConfirmation, agentID: id, blockID: key, question: question, needsPerson: true,
		choices: []string{confirmation.ChoiceAllow, confirmation.ChoiceDeny}, target: target, risk: "destructive",
		reason: "Until revoked or the agent ends.", suggestion: "Commands can destroy data. Closing the tab keeps access. Select the warning beside the agent status to revoke access.", access: &d,
	})
}

func (m *App) sendAccessDecision(d commandrun.AccessDecision) tea.Cmd {
	w, gen := m.ws, m.workspaces.switchGen.Load()
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		_, err := w.DecideShellAccess(ctx, d)
		return accessResultMsg{gen, d.Action, err}
	})
}

func (m *App) applyAccessResult(msg accessResultMsg) {
	if msg.generation != m.workspaces.switchGen.Load() {
		return
	}
	switch {
	case msg.err != nil:
		m.Feedback.NotifyError(usertext.Failure("Could not change access.", msg.err))
	case msg.action == "grant":
		m.Feedback.NotifyInfo("The agent has administrator or root access.")
	case msg.action == "revoke":
		m.Feedback.NotifyInfo("Agent access revoked.")
	case msg.action == "approve":
		m.Feedback.NotifyInfo("Request approved. If the system asks, answer on the host computer.")
	}
}

func (m *App) chooseTerminalAccount() {
	st := m.openTextPrompt(ui.TextPromptRename, "Run as another user", "Account name only. Do not enter a password.", "", func(name string) error {
		if strings.TrimSpace(name) == "" || strings.IndexFunc(name, unicode.IsControl) >= 0 {
			return usertext.InputError("Enter an account name.")
		}
		m.confirmTerminalRights(name)
		return nil
	})
	st.HumanOnly = true
}
func (m *App) confirmTerminalRights(account string) {
	owner, gen := m.ws, m.workspaces.switchGen.Load()
	v := owner.ShellRights(m.activeAgentTabID())
	if m.refuseRemoteAccess(v, account) {
		return
	}
	question, detail := "Open an elevated terminal?", "Commands can change system files. Close the new terminal to end access."
	if account != "" {
		question = "Open a terminal as another user?"
		detail = "Account: " + account + ". Sign in on the host computer. Close the new terminal to end access."
	}
	frame := ui.BuildConfirmFrame(m.Theme, ui.ConfirmFrameSpec{Title: "Terminal access", Question: question, Detail: detail, Width: min(62, m.width-4), FocusedIndex: 1, Buttons: []ui.ConfirmButtonSpec{{Label: "Open terminal", ActionID: ui.ConfirmActionYes}, {Label: "Cancel", ActionID: ui.ConfirmActionCancel}}})
	m.openOneShotConfirm(terminalRightsOverlay, frame, func(index int) tea.Cmd {
		if index != 0 || m.ws != owner || gen != m.workspaces.switchGen.Load() {
			return nil
		}
		return m.openTerminalWithAccess(owner.RootPath(), "", nil, &commandrun.AccessDecision{Action: "terminal", Account: account})
	})
}

func (m *App) refuseRemoteAccess(v commandrun.AccessView, account string) bool {
	host, ok := m.ws.(shellport.LocalHostAuthority)
	if ok && !host.LocalHost() && v.Windows && (!v.Core || account != "") {
		m.Feedback.NotifyError(commandrun.RemoteUAC)
		return true
	}
	return false
}
