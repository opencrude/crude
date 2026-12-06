package viewmodel

import (
	tea "charm.land/bubbletea/v2"
	"crude/types/statuscenter"
)

// showAccountRecovery offers repair for the affected session, never for a
// different session that happens to be selected when a resume fails.
func (m *App) showAccountRecovery(sessionID, detail string) {
	active := m.ActiveSession
	prompt := operationIssuePrompt{OperationIssue: statuscenter.OperationIssue{
		Title:    "Could not open the session",
		Summary:  "Crude could not use the session's account.",
		Target:   statuscenter.RepairAccounts,
		Guidance: "Check the account in Accounts, then open the session again.",
		Detail:   detail,
	}}
	if active != nil && active.SessionID == sessionID && m.ws.SessionsByID()[sessionID] == active {
		prompt.Title, prompt.Summary = "This session needs an account", ""
		if len(m.ws.AllAccounts()) == 0 {
			prompt.Guidance = "Add an account, then select it in Session Settings."
		} else {
			prompt.Target = ""
			prompt.Guidance = "Choose an account in Session Settings, then select Save."
			prompt.action = operationIssueAction{label: "Choose account", run: func() tea.Cmd {
				if m.ActiveSession != active || m.ws.SessionsByID()[sessionID] != active || m.activeSessionDeck() == nil {
					m.Feedback.NotifyInfo("Open the session before you change its account.")
					return nil
				}
				return m.openSessionAccountPicker()
			}}
		}
	}
	m.presentOperationIssuePrompt(prompt, "")
}
