package viewmodel

import (
	"encoding/json"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	settingsui "crude/tui/screens/settingspages"
	"crude/types/control"
)

// controlAccountRequest opens the account editor or removal question that an
// agent asks for. The user decides; the command only reports that it waits.
func (m *App) controlAccountRequest(msg shellport.ControlRequestMsg) tea.Cmd {
	var in struct {
		Action      string `json:"action"`
		ID          string `json:"id"`
		Connection  string `json:"connection"`
		Name        string `json:"name"`
		URL         string `json:"url"`
		APIStandard string `json:"api_standard"`
	}
	if err := decodeShellInput(msg.Envelope.Request.Input, &in); err != nil {
		return m.failShellControl(msg, control.Invalid, err.Error())
	}
	body, _ := m.openSettingsPage(settingsui.PageAccounts, "")
	if body == nil {
		return m.failShellControl(msg, control.Unavailable, "Accounts could not open in this window.")
	}
	result, err := body.OpenAccountRequest(settingsui.AccountRequest{Action: in.Action, ID: in.ID, Connection: in.Connection, Name: in.Name, URL: in.URL, APIStandard: in.APIStandard})
	m.markSettingsChanged(body)
	if err != nil {
		return tea.Batch(result.Cmd, m.failShellControl(msg, control.Invalid, err.Error()))
	}
	waiting := "The account editor is open. The user enters any key or signs in, then saves. Check accounts.list later."
	if in.Action == "remove" {
		waiting = "The removal question is open. Nothing changes unless the user confirms. Check accounts.list later."
	}
	output, _ := json.Marshal(map[string]string{"status": "waiting_for_user", "message": waiting})
	return tea.Batch(result.Cmd, m.replyShellControl(msg, control.Result{State: control.Applied, Output: output}))
}
