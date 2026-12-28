package core

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"crude/agent/provider"
	"crude/core/coreprotocol"
	"crude/core/internal/rpccall"
	"crude/types/control"
	"crude/types/usertext"
)

type openRouterInspectRequest struct {
	ID        string          `json:"id,omitempty"`
	Model     openRouterModel `json:"model,omitempty"`
	Providers bool            `json:"providers,omitempty"`
}

type openRouterSaveRuleRequest struct {
	ID               string                   `json:"id"`
	Model            openRouterModel          `json:"model,omitempty"`
	ExpectedRevision string                   `json:"expected_revision"`
	Rule             *provider.OpenRouterRule `json:"rule"`
}

type openRouterRemoveRuleRequest struct {
	ID               string          `json:"id"`
	Model            openRouterModel `json:"model,omitempty"`
	ExpectedRevision string          `json:"expected_revision"`
}

type openRouterModel string

// UnmarshalJSON rejects empty or null model IDs. Only omission selects the
// default, so a failed model lookup cannot turn into a default rule edit.
func (m *openRouterModel) UnmarshalJSON(data []byte) error {
	var modelID string
	if err := json.Unmarshal(data, &modelID); err != nil || modelID == "" || strings.TrimSpace(modelID) != modelID {
		return usertext.InputError("Specify an exact model ID or omit model.")
	}
	*m = openRouterModel(modelID)
	return nil
}

type openRouterAccount struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Revision string `json:"revision"`
}

type openRouterAccountList struct {
	Accounts []openRouterAccount `json:"accounts"`
	openRouterSuggestions
}

type openRouterSuggestions struct {
	provider.OpenRouterDirectory
	DirectoryError string `json:"directory_error,omitempty"`
}

func (s *openRouterSuggestions) load(ctx context.Context, fetch func(context.Context) (provider.OpenRouterDirectory, error)) {
	if fetch == nil {
		return
	}
	directory, err := fetch(ctx)
	if err != nil {
		s.DirectoryError = "Could not list providers. Check the connection or enter an exact provider ID."
		return
	}
	s.OpenRouterDirectory = directory
}

type openRouterAccountRules struct {
	openRouterAccount
	openRouterSuggestions
	Model          string                             `json:"model,omitempty"`
	Default        *provider.OpenRouterRule           `json:"default,omitempty"`
	Models         map[string]provider.OpenRouterRule `json:"models,omitempty"`
	Effective      *provider.OpenRouterRule           `json:"effective,omitempty"`
	EffectiveError string                             `json:"effective_error,omitempty"`
}

func (a *actor) prepareControlOpenRouter(in control.Request, owner coreprotocol.Owner) (func(context.Context) control.Result, func(control.Result) control.Result, bool) {
	var id, revision string
	var model openRouterModel
	var rule *provider.OpenRouterRule
	var providers bool
	inspect := in.CommandID == "openrouter.inspect"
	switch in.CommandID {
	case "openrouter.inspect":
		var input openRouterInspectRequest
		if err := controlDecode(in.Input, &input); err != nil {
			return controlFailure(in, control.Invalid, err.Error())
		}
		id, model = input.ID, input.Model
		providers = input.Providers
	case "openrouter.save_rule":
		var input openRouterSaveRuleRequest
		if err := controlDecode(in.Input, &input); err != nil {
			return controlFailure(in, control.Invalid, err.Error())
		}
		if input.Rule == nil || input.Rule.Empty() {
			return controlFailure(in, control.Invalid, "Supply a rule with at least one setting. Use openrouter.remove_rule to clear a rule.")
		}
		id, model, revision, rule = input.ID, input.Model, input.ExpectedRevision, input.Rule
	case "openrouter.remove_rule":
		var input openRouterRemoveRuleRequest
		if err := controlDecode(in.Input, &input); err != nil {
			return controlFailure(in, control.Invalid, err.Error())
		}
		id, model, revision = input.ID, input.Model, input.ExpectedRevision
	default:
		return nil, nil, false
	}
	if in.Target.ResourceID != "" && in.Target.ResourceID != id {
		return controlFailure(in, control.Invalid, "Use the same account ID in the target and arguments.")
	}
	if in.Preconditions.Revision != nil || in.Preconditions.OpenEpoch != nil {
		return controlFailure(in, control.Invalid, "Use expected_revision in the arguments to save or remove a rule.")
	}
	if id == "" && (!inspect || model != "") {
		return controlFailure(in, control.Invalid, "Specify an account ID from openrouter.inspect.")
	}
	modelID := string(model)
	accounts := a.ws.AllAccounts()
	var fetch func(context.Context) (provider.OpenRouterDirectory, error)
	if id == "" {
		view := openRouterAccountList{Accounts: []openRouterAccount{}}
		for _, id := range slices.Sorted(maps.Keys(accounts)) {
			account := accounts[id]
			if account.SupportsOpenRouter() {
				view.Accounts = append(view.Accounts, openRouterAccountIdentity(account))
			}
		}
		if providers {
			fetch = a.ws.PublicOpenRouterDirectory
		}
		return wrapControlOperation(in, func(ctx context.Context) coreprotocol.Response {
			view.load(ctx, fetch)
			return coreprotocol.Response{ID: in.ID, Value: view}
		}, nil)
	}
	account, ok := accounts[id]
	if !ok || !account.SupportsOpenRouter() {
		return controlFailure(in, control.Unavailable, "This account does not support OpenRouter routing. Check the accounts in openrouter.inspect.")
	}
	identity := openRouterAccountIdentity(account)
	routing := account.Connection.OpenRouter
	if inspect {
		view := projectOpenRouterRules(identity, routing, modelID, true)
		if providers {
			fetch = a.ws.PrepareOpenRouterDirectory(account, modelID)
		}
		return wrapControlOperation(in, func(ctx context.Context) coreprotocol.Response {
			view.load(ctx, fetch)
			return coreprotocol.Response{ID: in.ID, Value: view}
		}, nil)
	}
	if revision == "" {
		return controlFailure(in, control.Invalid, "Copy the account's revision from openrouter.inspect into expected_revision.")
	}
	if revision != identity.Revision {
		return controlFailure(in, control.Stale, "The account changed. Inspect it again before you change a rule.")
	}
	// AllAccounts returns a detached snapshot. Only the exact rule in this
	// connection changes. Credentials remain write-only in the AccountChange RPC.
	if rule == nil {
		if routing == nil || modelID == "" && routing.Default.Empty() || modelID != "" && routing.Models[modelID].Empty() {
			return controlFailure(in, control.Unavailable, "This account has no matching rule to remove.")
		}
		rule = &provider.OpenRouterRule{}
	}
	routing = routing.SetRule(modelID, *rule)
	if err := routing.Validate(); err != nil {
		return controlFailure(in, control.Invalid, err.Error())
	}
	draft := coreprotocol.AccountDraft{
		ID: account.ID, ProviderID: account.ProviderID, Label: account.Label, Connection: account.Connection,
		Endpoint: coreprotocol.SecretString{Keep: true}, APIKey: coreprotocol.SecretString{Keep: true},
		OAuth: coreprotocol.SecretOAuth{Keep: true}, Headers: coreprotocol.SecretMap{Keep: true}, ExtraBody: coreprotocol.SecretObject{Keep: true},
	}
	draft.Connection.OpenRouter = routing
	draft.Connection.ProviderURL, draft.Connection.Headers, draft.Connection.ExtraBody = "", nil, nil
	payload, err := json.Marshal(coreprotocol.AccountChangeRequest{ID: id, After: &draft, BeforeRevision: revision})
	if err != nil {
		return controlFailure(in, control.Invalid, "Crude could not read this rule. Check the rule and try again.")
	}
	rpc := coreprotocol.Request{ID: in.ID, Owner: owner, WorkspaceID: in.Target.WorkspaceID, Method: coreprotocol.AccountChange, JSON: true, Payload: payload}
	run, apply, handled := a.prepareApplicationSettings(rpc)
	if !handled {
		return controlFailure(in, control.Unavailable, "Account settings are not available.")
	}
	summarized := func(ctx context.Context) coreprotocol.Response {
		response := run(ctx)
		if response.Error != nil {
			// A connection error can contain private account material. Do not
			// forward diagnostics or raw settings payloads to the agent.
			message := "Crude could not save the rule. Check the account in Application Settings."
			if response.Error.Code == "stale_revision" {
				message = "The account changed. Inspect it again before you change a rule."
			}
			return rpccall.FaultOf(rpc, response.Error.Code, usertext.InputError(message))
		}
		view, ok := resultValue[coreprotocol.AccountView](response)
		if !ok {
			return rpccall.FaultOf(rpc, "operation_failed", usertext.InputError("Crude could not read the saved rule. Inspect the account before you change it."))
		}
		identity := openRouterAccount{ID: view.ID, Label: view.Label, Revision: view.Revision}
		response.Value = projectOpenRouterRules(identity, view.Connection.OpenRouter, modelID, false)
		return response
	}
	var publish func(coreprotocol.Response) error
	if apply != nil {
		publish = func(response coreprotocol.Response) error { apply(response); return nil }
	}
	return wrapControlOperation(in, summarized, publish)
}

func openRouterAccountIdentity(account provider.Account) openRouterAccount {
	return openRouterAccount{ID: account.ID, Label: account.Label, Revision: entityRevision(account)}
}

func projectOpenRouterRules(identity openRouterAccount, routing *provider.OpenRouterRouting, model string, inspect bool) openRouterAccountRules {
	out := openRouterAccountRules{openRouterAccount: identity, Model: model}
	if routing == nil {
		routing = &provider.OpenRouterRouting{}
	}
	if !routing.Default.Empty() {
		out.Default = &routing.Default
	}
	if model == "" {
		if inspect {
			out.Models = routing.Models
		}
	} else {
		if rule, ok := routing.Models[model]; ok {
			out.Models = map[string]provider.OpenRouterRule{model: rule}
		}
		effective, err := routing.Effective(model)
		if err == nil {
			out.Effective = &effective
		} else {
			out.EffectiveError = err.Error()
		}
	}
	return out
}
