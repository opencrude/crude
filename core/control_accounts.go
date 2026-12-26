package core

import (
	"context"
	"maps"
	"slices"

	"crude/agent/provider"
	"crude/core/coreprotocol"
	"crude/types/control"
	"crude/types/setting"
)

type controlAccount struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	Connection      string   `json:"connection"`
	APIStandard     string   `json:"api_standard,omitempty"`
	SignIn          string   `json:"sign_in,omitempty"`
	HasCredentials  bool     `json:"has_credentials"`
	RemovingChanges []string `json:"removing_changes,omitempty"`
}

type controlConnectionType struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type controlAccountList struct {
	Accounts    []controlAccount        `json:"accounts"`
	Connections []controlConnectionType `json:"connections"`
}

// prepareControlAccounts lists accounts without credentials, headers or
// server addresses. Changes go through settings.account, where the user
// enters keys and confirms.
func (a *actor) prepareControlAccounts(in control.Request) (func(context.Context) control.Result, func(control.Result) control.Result, bool) {
	var input struct{}
	if err := controlDecode(in.Input, &input); err != nil {
		return controlFailure(in, control.Invalid, err.Error())
	}
	app := a.ws.AppDefaults()
	out := controlAccountList{Accounts: []controlAccount{}}
	for _, id := range slices.Sorted(maps.Keys(app.Accounts)) {
		account := app.Accounts[id]
		name := account.Connection.Name
		if name == "" {
			name = account.ProviderID
		}
		out.Accounts = append(out.Accounts, controlAccount{
			ID: id, Name: setting.AccountName(app.Accounts, id), Connection: name,
			APIStandard: account.Connection.APIStandard, SignIn: account.Connection.AuthType,
			HasCredentials:  account.APIKey != "" || account.OAuth != nil,
			RemovingChanges: setting.AccountUses(app, id),
		})
	}
	templates := provider.DefaultTemplates()
	for _, id := range slices.Sorted(maps.Keys(templates)) {
		out.Connections = append(out.Connections, controlConnectionType{ID: id, Name: templates[id].Name})
	}
	return wrapControlOperation(in, func(context.Context) coreprotocol.Response {
		return coreprotocol.Response{ID: in.ID, Value: out}
	}, nil)
}
