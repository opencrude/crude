package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"maps"
	"slices"
	"sort"

	"crude/core/coreprotocol"
	"crude/core/internal/rpccall"
	captypes "crude/types/capability"
	"crude/types/control"
)

// Capability self control lets an agent manage MCP connections, their secrets
// and per-tool switches for the user through the same owner Settings uses.
// Effects follow the session's Manual/Auto Review/YOLO policy; secret values
// are write-only and never appear in results.

type controlConnectionInput struct {
	ID             string             `json:"id"`
	Name           *string            `json:"name"`
	Transport      *string            `json:"transport"`
	URL            *string            `json:"url"`
	Command        *string            `json:"command"`
	Args           *[]string          `json:"args"`
	Directory      *string            `json:"directory"`
	Environment    *map[string]string `json:"environment"`
	Headers        *map[string]string `json:"headers"`
	SecretRefs     *map[string]string `json:"secret_refs"`
	Auth           *string            `json:"auth"`
	OAuthClientID  *string            `json:"oauth_client_id"`
	OAuthIssuer    *string            `json:"oauth_issuer"`
	OAuthScopes    *[]string          `json:"oauth_scopes"`
	ClientSecret   *string            `json:"client_secret"`
	IdentityToken  *string            `json:"identity_token"`
	IdentityIssuer *string            `json:"identity_issuer"`
	IdentityClient *string            `json:"identity_client_id"`
	IdentitySecret *string            `json:"identity_secret"`
	TimeoutSeconds *int               `json:"timeout_seconds"`
	LaunchApproved *bool              `json:"launch_approved"`
	Enabled        *bool              `json:"enabled"`
}

type controlCapabilityInput struct {
	ID         string                  `json:"id"`
	Name       string                  `json:"name"`
	Secret     string                  `json:"secret"`
	Tool       string                  `json:"tool"`
	Enabled    *bool                   `json:"enabled"`
	Connection *controlConnectionInput `json:"connection"`
	Account    *string                 `json:"account"`
	Model      *string                 `json:"model"`
}

// CapabilitySearchMethodView is one account search method and its last
// observed result.
type CapabilitySearchMethodView struct {
	ID         string `json:"id"`
	Account    string `json:"account"`
	Model      string `json:"model,omitempty"`
	Enabled    bool   `json:"enabled"`
	LastResult string `json:"last_result"`
}

// CapabilityConnectionView is the agent-visible summary of one connection.
type CapabilityConnectionView struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Transport    string   `json:"transport"`
	State        string   `json:"state"`
	Builtin      bool     `json:"builtin,omitempty"`
	Disabled     bool     `json:"disabled,omitempty"`
	Tools        []string `json:"tools,omitempty"`
	ToolsOff     []string `json:"tools_off,omitempty"`
	ToolsChanged []string `json:"tools_changed,omitempty"`
	// Rules are the user's saved classifications, included for an exact inspection.
	Rules   map[string]captypes.ToolGrant `json:"tool_rules,omitempty"`
	Cached  bool                          `json:"cached_catalog,omitempty"`
	Secrets []string                      `json:"secrets,omitempty"`
}

type CapabilityControlView struct {
	Revision      string                     `json:"revision"`
	Connections   []CapabilityConnectionView `json:"connections"`
	Skills        []string                   `json:"skills,omitempty"`
	StoredSecrets []string                   `json:"stored_secrets,omitempty"`
	// SearchMethods are the built-in web_search's account methods.
	SearchMethods []CapabilitySearchMethodView `json:"search_methods,omitempty"`
	// TestResult is the outcome of capabilities.test_search_method.
	TestResult string `json:"test_result,omitempty"`
}

func newControlSearchMethodID() string {
	var raw [8]byte
	_, _ = rand.Read(raw[:])
	return "r" + hex.EncodeToString(raw[:])
}

func (a *actor) prepareControlCapabilities(in control.Request, owner coreprotocol.Owner) (func(context.Context) control.Result, func(control.Result) control.Result, bool) {
	var input controlCapabilityInput
	if err := controlDecode(in.Input, &input); err != nil {
		return controlFailure(in, control.Invalid, err.Error())
	}
	current := a.ws.LoadAppSettings().Capabilities
	action := captypes.Action{Kind: captypes.KindMCP, ID: input.ID, Scope: captypes.ScopeApplication}
	var secrets *coreprotocol.ConnectionSecretUpdates
	switch in.CommandID {
	case "capabilities.inspect":
		action.Operation = "snapshot"
	case "capabilities.set_secret", "capabilities.remove_secret":
		if input.Name == "" {
			return controlFailure(in, control.Invalid, "name is required (for example EXA_API_KEY)")
		}
		value := input.Secret
		if in.CommandID == "capabilities.remove_secret" {
			value = ""
		} else if value == "" {
			return controlFailure(in, control.Invalid, "secret is required; use capabilities.remove_secret to delete one")
		}
		action.Operation, action.Arguments = "set-secrets", map[string]string{input.Name: value}
	case "capabilities.set_enabled":
		existing, exists := current.Connections[input.ID]
		if !exists || input.Enabled == nil {
			return controlFailure(in, control.Invalid, "an installed connection id and enabled are required")
		}
		action.Operation = "disable"
		if *input.Enabled {
			action.Operation = "enable"
		}
		action.Scope = scopeOf(existing)
	case "capabilities.set_tool_enabled":
		existing, exists := current.Connections[input.ID]
		if !exists || input.Tool == "" || input.Enabled == nil {
			return controlFailure(in, control.Invalid, "an installed connection id, tool and enabled are required")
		}
		if builtin, ok := captypes.Builtin(existing.Command); existing.IsBuiltin() && ok && !slices.Contains(builtin.Tools, input.Tool) {
			return controlFailure(in, control.Invalid, "This built-in connection does not offer that tool. Check its current tools.")
		}
		grant := existing.Grants[input.Tool]
		grant.Disabled = !*input.Enabled
		existing.Grants = cloneGrants(existing.Grants)
		if grant == (captypes.ToolGrant{}) {
			delete(existing.Grants, input.Tool)
		} else {
			existing.Grants[input.Tool] = grant
		}
		action.Operation, action.Connection, action.Scope = "save-connection", &existing, scopeOf(existing)
		secrets = keepConnectionSecrets()
	case "capabilities.save_connection", "capabilities.test_connection":
		if input.Connection == nil || input.Connection.ID == "" {
			return controlFailure(in, control.Invalid, "connection.id is required")
		}
		action.ID = input.Connection.ID
		existing, exists := current.Connections[action.ID]
		if !exists {
			existing = captypes.ConnectionConfig{ID: action.ID, Name: action.ID, Transport: "http", Scope: captypes.ScopeApplication}
		}
		merged, updates := mergeControlConnection(existing, *input.Connection)
		action.Operation, action.Connection, action.Scope, secrets = "save-connection", &merged, scopeOf(existing), &updates
		if in.CommandID == "capabilities.test_connection" {
			action.Operation = "test"
		}
	case "capabilities.save_search_method", "capabilities.test_search_method":
		route := captypes.WebSearchRoute{ID: input.ID}
		saved := slices.IndexFunc(current.WebSearchRoutes, func(existing captypes.WebSearchRoute) bool { return existing.ID == input.ID })
		if input.ID != "" && saved < 0 {
			return controlFailure(in, control.Invalid, "no search method has this id; omit id to add one")
		}
		if saved >= 0 {
			route = current.WebSearchRoutes[saved]
		}
		if route.ID == "" && in.CommandID == "capabilities.save_search_method" {
			route.ID = newControlSearchMethodID()
		}
		if input.Account != nil {
			route.Account = *input.Account
		}
		if input.Model != nil {
			route.Model = *input.Model
		}
		if input.Enabled != nil {
			route.Disabled = !*input.Enabled
		}
		if route.Account == "" {
			return controlFailure(in, control.Invalid, "account is required; give an account ID or the id of a saved method")
		}
		action.ID, action.WebSearchRoute = captypes.WebConnectionID, &route
		action.Operation = captypes.SaveWebSearchRoute
		if in.CommandID == "capabilities.test_search_method" {
			action.Operation = captypes.TestWebSearchRoute
		}
	case "capabilities.remove_search_method":
		if !slices.ContainsFunc(current.WebSearchRoutes, func(existing captypes.WebSearchRoute) bool { return existing.ID == input.ID }) {
			return controlFailure(in, control.Invalid, "no search method has this id")
		}
		action.ID, action.Operation, action.WebSearchRoute = captypes.WebConnectionID, captypes.RemoveWebSearchRoute, &captypes.WebSearchRoute{ID: input.ID}
	case "capabilities.remove_connection":
		existing, exists := current.Connections[input.ID]
		if !exists {
			return controlFailure(in, control.Invalid, "connection is not installed")
		}
		action.Operation, action.Scope = "remove", scopeOf(existing)
	default:
		return nil, nil, false
	}
	request := coreprotocol.CapabilityActionRequest{Action: action}
	method := coreprotocol.CapabilityAction
	if action.Operation == "snapshot" {
		method = coreprotocol.CapabilitySnapshot
	}
	if secrets != nil {
		request.ConnectionSecrets = *secrets
		connection := *action.Connection
		connection.Args, connection.Environment, connection.Headers, connection.SecretRefs, connection.CredentialRef, connection.URL = nil, nil, nil, nil, "", ""
		request.Action.Connection = &connection
	}
	payload, _ := coreprotocol.Marshal(&request)
	rpc := coreprotocol.Request{ID: in.ID, Owner: owner, WorkspaceID: in.Target.WorkspaceID, Method: method, Payload: payload}
	run, apply, handled := a.prepareApplicationSettings(rpc)
	if !handled {
		return controlFailure(in, control.Unavailable, "capability settings owner is unavailable")
	}
	summarized := func(ctx context.Context) coreprotocol.Response {
		response := run(ctx)
		if response.Error != nil {
			return response
		}
		result, ok := resultValue[coreprotocol.CapabilityResult](response)
		if !ok {
			return rpccall.Fault(rpc, "operation_failed", "capability result is unreadable")
		}
		view := capabilityControlView(result, input.ID)
		if action.Operation == captypes.TestWebSearchRoute || action.Operation == "test" {
			view.TestResult = result.Content
		}
		response.Value = view
		return response
	}
	var publish func(coreprotocol.Response) error
	if apply != nil {
		publish = func(result coreprotocol.Response) error { apply(result); return nil }
	}
	return wrapControlOperation(in, summarized, publish)
}

func scopeOf(config captypes.ConnectionConfig) captypes.Scope {
	if config.Scope == captypes.ScopeWorkspace {
		return captypes.ScopeWorkspace
	}
	return captypes.ScopeApplication
}

func cloneGrants(grants map[string]captypes.ToolGrant) map[string]captypes.ToolGrant {
	out := make(map[string]captypes.ToolGrant, len(grants)+1)
	maps.Copy(out, grants)
	return out
}

func keepConnectionSecrets() *coreprotocol.ConnectionSecretUpdates {
	keep := coreprotocol.ConnectionSecretUpdates{}
	keep.Endpoint.Keep, keep.Args.Keep, keep.Environment.Keep = true, true, true
	keep.Headers.Keep, keep.SecretRefs.Keep, keep.CredentialRef.Keep = true, true, true
	return &keep
}

// mergeControlConnection applies only the fields the agent supplied; every
// omitted field keeps its stored value, including write-only ones.
func mergeControlConnection(existing captypes.ConnectionConfig, input controlConnectionInput) (captypes.ConnectionConfig, coreprotocol.ConnectionSecretUpdates) {
	merged := existing
	updates := *keepConnectionSecrets()
	set := func(target *string, value *string) {
		if value != nil {
			*target = *value
		}
	}
	set(&merged.Name, input.Name)
	set(&merged.Transport, input.Transport)
	set(&merged.Command, input.Command)
	set(&merged.Directory, input.Directory)
	set(&merged.Auth, input.Auth)
	set(&merged.OAuthClientID, input.OAuthClientID)
	set(&merged.OAuthIssuer, input.OAuthIssuer)
	set(&merged.IdentityToken, input.IdentityToken)
	set(&merged.IdentityIssuer, input.IdentityIssuer)
	set(&merged.IdentityClientID, input.IdentityClient)
	set(&merged.IdentitySecret, input.IdentitySecret)
	if input.OAuthScopes != nil {
		merged.OAuthScopes = *input.OAuthScopes
	}
	if input.ClientSecret != nil {
		updates.CredentialRef = coreprotocol.SecretString{Value: input.ClientSecret}
	}
	if input.TimeoutSeconds != nil {
		merged.TimeoutSeconds = *input.TimeoutSeconds
	}
	if input.LaunchApproved != nil {
		merged.LaunchApproved = *input.LaunchApproved
	}
	if input.Enabled != nil {
		merged.Disabled = !*input.Enabled
	}
	if input.URL != nil {
		updates.Endpoint = coreprotocol.SecretString{Value: input.URL}
	}
	if input.Args != nil {
		updates.Args = coreprotocol.SecretStrings{Value: *input.Args}
	}
	if input.Environment != nil {
		updates.Environment = coreprotocol.SecretMap{Value: *input.Environment}
	}
	if input.Headers != nil {
		updates.Headers = coreprotocol.SecretMap{Value: *input.Headers}
	}
	if input.SecretRefs != nil {
		updates.SecretRefs = coreprotocol.SecretMap{Value: *input.SecretRefs}
	}
	return merged, updates
}

func capabilityControlView(result coreprotocol.CapabilityResult, idFilter string) CapabilityControlView {
	snapshot := result.Snapshot
	view := CapabilityControlView{Revision: result.Revision, StoredSecrets: slices.Clone(snapshot.StoredSecrets)}
	states := make(map[string]captypes.ConnectionState)
	for _, state := range snapshot.Connections {
		states[state.ID] = state
	}
	for id, config := range snapshot.Settings.Connections {
		if idFilter != "" && id != idFilter {
			continue
		}
		state := states[id]
		entry := CapabilityConnectionView{ID: id, Name: config.Name, Transport: config.Transport, State: state.State, Builtin: config.IsBuiltin(), Disabled: config.Disabled}
		if entry.State == "" {
			entry.State = "not started"
		}
		entry.Cached = state.Cached
		builtin, hasDescriptor := captypes.Builtin(config.Command)
		knownBuiltin := config.IsBuiltin() && hasDescriptor
		grants := config.Grants
		if knownBuiltin {
			// Saved rules for retired tools are not part of the current catalog.
			grants = maps.Clone(grants)
			maps.DeleteFunc(grants, func(name string, _ captypes.ToolGrant) bool {
				return !slices.Contains(builtin.Tools, name)
			})
		}
		if idFilter != "" {
			entry.Rules = grants
		}
		seen := map[string]bool{}
		for _, tool := range state.Tools {
			if knownBuiltin && !slices.Contains(builtin.Tools, tool.OriginalName) {
				continue
			}
			seen[tool.OriginalName] = true
			switch {
			case tool.Selected:
				entry.Tools = append(entry.Tools, tool.OriginalName)
			case grants[tool.OriginalName].Disabled:
				entry.ToolsOff = append(entry.ToolsOff, tool.OriginalName)
			default:
				entry.ToolsChanged = append(entry.ToolsChanged, tool.OriginalName)
			}
		}
		for name, rule := range grants {
			if rule.Disabled && !seen[name] {
				entry.ToolsOff = append(entry.ToolsOff, name)
			}
		}
		sort.Strings(entry.ToolsOff)
		if knownBuiltin {
			for _, secret := range builtin.Secrets {
				status := "unset"
				if slices.Contains(snapshot.StoredSecrets, secret.Name) {
					status = "stored"
				}
				entry.Secrets = append(entry.Secrets, fmt.Sprintf("%s (%s): %s", secret.Name, secret.Label, status))
			}
		}
		view.Connections = append(view.Connections, entry)
	}
	sort.Slice(view.Connections, func(i, j int) bool { return view.Connections[i].ID < view.Connections[j].ID })
	for id := range snapshot.Settings.Skills {
		view.Skills = append(view.Skills, id)
	}
	sort.Strings(view.Skills)
	for _, route := range snapshot.Settings.WebSearchRoutes {
		method := CapabilitySearchMethodView{ID: route.ID, Account: route.Account, Model: route.Model, Enabled: !route.Disabled, LastResult: "not checked yet"}
		if observation, ok := snapshot.WebSearch[route.ID]; ok && observation.Working {
			method.LastResult = fmt.Sprintf("working: %d sources in %d ms", observation.Results, observation.LatencyMS)
		} else if ok {
			method.LastResult = "failed: " + observation.Detail
		}
		view.SearchMethods = append(view.SearchMethods, method)
	}
	return view
}
