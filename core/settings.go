package core

import (
	"context"
	"crude/types/usertext"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strings"

	"crude/internal/network"
	"crude/workspace/terminalruntime"

	"crude/agent/hostshell"
	"crude/agent/provider"
	"crude/agent/session"
	"crude/agent/sessionimport"
	"crude/core/coreprotocol"
	"crude/core/internal/rpccall"
	captypes "crude/types/capability"
	"crude/types/setting"
)

// A keyed entity digest is opaque even for low-entropy credentials. Revisions
// are process-local observation identities, not portable credential hashes.
var settingsRevisionKey = func() []byte {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		panic(err)
	}
	return key
}()

func entityRevision(value any) string {
	raw, err := json.Marshal(value)
	if err != nil {
		return ""
	}
	hash := hmac.New(sha256.New, settingsRevisionKey)
	_, _ = hash.Write(raw)
	return hex.EncodeToString(hash.Sum(nil))
}

func publicURL(raw string) string {
	// An MCP client account's address holds only where Crude's MCP server
	// listens; its access key is the account's API key.
	if provider.IsDrivenAddress(raw) {
		if _, err := provider.ParseDrivenAddress(raw); err == nil {
			return raw
		}
	}
	if provider.IsAgentAddress(raw) {
		return publicAgentAddress(raw)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	u.User = nil
	// URLs may carry query/fragment tokens; they are not a public projection.
	u.RawQuery, u.Fragment = "", ""
	return u.String()
}

// publicAgentAddress returns an agent address for a shell. Its env values can
// be credentials, so a marker stands for each of them.
func publicAgentAddress(raw string) string {
	address, err := provider.ParseAgentAddress(raw)
	if err != nil {
		return ""
	}
	if len(address.Env) == 0 {
		return raw
	}
	for name := range address.Env {
		address.Env[name] = setting.StoredSecret
	}
	return address.String()
}

// storedAgentAddress puts the stored env values back in an address that a
// shell edited.
func storedAgentAddress(edited, before string) string {
	address, err := provider.ParseAgentAddress(edited)
	if err != nil {
		return edited
	}
	stored, err := provider.ParseAgentAddress(before)
	if err != nil {
		return edited
	}
	for name, value := range address.Env {
		if kept, ok := stored.Env[name]; ok && value == setting.StoredSecret {
			address.Env[name] = kept
		}
	}
	return address.String()
}

func publicCapabilities(value captypes.Settings, presence map[string]coreprotocol.ConnectionSecretPresence) captypes.Settings {
	value = captypes.Clone(value)
	for id, conn := range value.Connections {
		if presence != nil {
			fields := coreprotocol.ConnectionSecretPresence{
				Args: len(conn.Args) != 0, EnvironmentNames: coreprotocol.SecretNames(conn.Environment), HeaderNames: coreprotocol.SecretNames(conn.Headers),
				SecretRefNames: coreprotocol.SecretNames(conn.SecretRefs), CredentialRef: conn.CredentialRef != "",
			}
			if fields.Stored() {
				presence[id] = fields
			}
		}
		conn.Environment, conn.Headers, conn.SecretRefs = nil, nil, nil
		conn.CredentialRef = ""
		conn.URL = publicURL(conn.URL)
		conn.RepositoryURL = publicURL(conn.RepositoryURL)
		conn.WebsiteURL = publicURL(conn.WebsiteURL)
		// Launch arguments can embed credentials, too.
		conn.Args = nil
		value.Connections[id] = conn
	}
	for id, source := range value.Sources {
		source.Location = publicURL(source.Location)
		value.Sources[id] = source
	}
	return value
}

// publicWorkspaceOverrides detaches the public connection/source projection.
// The sparse layer must not round-trip through resolved settings: required
// fields and zero-valued Acquisition would invent overrides.
func publicWorkspaceOverrides(value setting.WorkspaceOverrides) setting.WorkspaceOverrides {
	if len(value.Capabilities) != 0 {
		value.Capabilities = publicCapabilityOverrides(value.Capabilities)
	}
	if stored := setting.StoredWorkspaceProxy(value); stored != (network.Proxy{}) {
		stored.URL = setting.PublicProxyURL(stored.URL)
		value.Network, _ = json.Marshal(stored)
	} else {
		value.Network = nil
	}
	return value
}

func publicCapabilityOverrides(raw json.RawMessage) json.RawMessage {
	var groups map[string]json.RawMessage
	if json.Unmarshal(raw, &groups) != nil {
		return nil
	}
	for group, raw := range groups {
		if group == "acquisition" {
			var fields map[string]json.RawMessage
			if json.Unmarshal(raw, &fields) != nil {
				delete(groups, group)
				continue
			}
			publicCapabilityFields([]string{group}, fields)
			groups[group], _ = json.Marshal(fields)
			continue
		}
		if group != "connections" && group != "skills" && group != "sources" {
			delete(groups, group)
			continue
		}
		var entries map[string]json.RawMessage
		if json.Unmarshal(raw, &entries) != nil {
			delete(groups, group)
			continue
		}
		for id, entry := range entries {
			if string(entry) == "null" {
				continue // retain explicit entity deletions
			}
			var fields map[string]json.RawMessage
			if json.Unmarshal(entry, &fields) != nil {
				delete(entries, id)
				continue
			}
			publicCapabilityFields([]string{group, id}, fields)
			entries[id], _ = json.Marshal(fields)
		}
		groups[group], _ = json.Marshal(entries)
	}
	redacted, _ := json.Marshal(groups)
	return redacted
}

func publicCapabilityFields(path []string, fields map[string]json.RawMessage) {
	for key, value := range fields {
		switch key {
		case "args", "environment", "headers", "secret_refs", "credential_ref":
			delete(fields, key)
			continue
		}
		if setting.ValidateEdits(captypes.Settings{}, []setting.Edit{{Path: append(slices.Clone(path), key), After: value}}) != nil {
			delete(fields, key)
			continue
		}
		switch key {
		case "url", "repository_url", "website_url", "location":
			var url string
			_ = json.Unmarshal(value, &url)
			fields[key], _ = json.Marshal(publicURL(url))
		}
	}
}

func publicApp(value setting.App) setting.App {
	return publicAppWithPresence(value, nil)
}

func publicAppWithPresence(value setting.App, presence map[string]coreprotocol.ConnectionSecretPresence) setting.App {
	// Detach nested maps before any projection transformation.
	raw, _ := json.Marshal(value)
	var out setting.App
	_ = json.Unmarshal(raw, &out)
	out.Accounts = nil
	out.Network.ProxyURL = setting.PublicProxyURL(out.Network.ProxyURL)
	out.Capabilities = publicCapabilities(out.Capabilities, presence)
	return out
}

func publicSession(value setting.Settings) coreprotocol.SessionSettingsDTO {
	main, overrides, multi := value.SessionMainAgent, value.SessionOverrides, value.SessionMultiAgent
	raw, _ := json.Marshal(value)
	var out setting.Settings
	_ = json.Unmarshal(raw, &out)
	out.APIKey, out.ProviderAPIKey = "", ""
	out.ProviderURL = publicURL(out.ProviderURL)
	out.Capabilities = publicCapabilities(out.Capabilities, nil)
	// Category keys are excluded from JSON by the domain contract.
	raw, _ = json.Marshal(overrides)
	var detachedOverrides map[string]setting.Category
	_ = json.Unmarshal(raw, &detachedOverrides)
	if multi != nil {
		copy := *multi
		multi = &copy
	}
	code := value.SessionCodeIntelligence
	if code != nil {
		copy := *code
		code = &copy
	}
	var maxAgents *int
	if value.SessionMaxSubAgents != nil {
		copy := *value.SessionMaxSubAgents
		maxAgents = &copy
	}
	return coreprotocol.SessionSettingsDTO{Value: out, MainAgent: main, Overrides: detachedOverrides, MultiAgent: multi, CodeIntelligence: code, MemoryEnabled: value.SessionMemoryEnabled, MaxSubAgents: maxAgents, TurnLogs: value.SessionTurnLogs, DisabledCapabilities: slices.Clone(value.SessionDisabledCapabilities)}
}

func publicSessionSet(value session.SettingsSnapshotSet) coreprotocol.SessionSettingsResult {
	return coreprotocol.SessionSettingsResult{Revision: value.Revision, Effective: publicSession(value.Effective), Base: publicSession(value.Base), Overrides: publicSession(setting.Settings{SessionOverrides: value.Overrides}).Overrides}
}

func publicAccount(value provider.Account) coreprotocol.AccountView {
	connection := provider.CloneTemplate(value.Connection)
	connection.Headers, connection.ExtraBody = nil, nil
	connection.ProviderURL = publicURL(connection.ProviderURL)
	return coreprotocol.AccountView{ModelTiers: provider.CachedTierRoster(value), ID: value.ID, ProviderID: value.ProviderID, Label: value.Label, Revision: entityRevision(value), Connection: connection, APIKeyPresent: value.APIKey != "", OAuthPresent: value.OAuth != nil, HeaderNames: coreprotocol.SecretNames(value.Connection.Headers), ExtraBodyPresent: len(value.Connection.ExtraBody) != 0}
}

func resolveSecret[T any](update interface{ Update() (bool, *T) }, before T) (T, error) {
	var zero T
	keep, value := update.Update()
	if keep {
		if value != nil {
			return zero, errors.New("keep and replacement are mutually exclusive")
		}
		return before, nil
	}
	if value != nil {
		return *value, nil
	}
	return zero, nil
}

func resolveAccount(draft coreprotocol.AccountDraft, before provider.Account) (provider.Account, error) {
	out := provider.Account{ID: draft.ID, ProviderID: draft.ProviderID, Label: draft.Label, Connection: provider.CloneTemplate(draft.Connection)}
	if len(out.Connection.Headers) != 0 || len(out.Connection.ExtraBody) != 0 {
		return out, errors.New("use write-only header and extra-body updates")
	}
	var err error
	if out.Connection.ProviderURL, err = resolveSecret(draft.Endpoint, before.Connection.ProviderURL); err != nil {
		return out, err
	}
	if provider.IsAgentAddress(out.Connection.ProviderURL) {
		out.Connection.ProviderURL = storedAgentAddress(out.Connection.ProviderURL, before.Connection.ProviderURL)
	}
	if out.APIKey, err = resolveSecret(draft.APIKey, before.APIKey); err != nil {
		return out, err
	}
	var oldOAuth provider.OAuthCredentials
	if before.OAuth != nil {
		oldOAuth = *before.OAuth
	}
	if draft.OAuth.Keep {
		if draft.OAuth.Value != nil {
			return out, errors.New("keep and replacement are mutually exclusive")
		}
		if before.OAuth != nil {
			out.OAuth = &oldOAuth
		}
	} else {
		out.OAuth = draft.OAuth.Value
	}
	if out.Connection.Headers, err = draft.Headers.Resolve(before.Connection.Headers); err != nil {
		return out, err
	}
	if out.Connection.ExtraBody, err = resolveSecret(draft.ExtraBody, before.Connection.ExtraBody); err != nil {
		return out, err
	}
	return provider.CloneAccount(out), nil
}

// captureSettings captures a detached public settings projection on the actor.
// It performs no storage, shell discovery or other host I/O. Workers add
// shell observations for both bootstrap reads and the settings topic.
func (a *actor) captureSettings() (coreprotocol.SettingsFetchResult, setting.Agents) {
	app := a.ws.AppDefaults()
	overrides := a.ws.LoadWorkspaceOverrides()
	// The workspace has already qualified trust and prediction consent against
	// its native-root observation and live policy. Re-merging stored choices
	// here would reauthorize a replaced folder in every shell projection.
	effective := a.ws.LoadAppSettings()
	out := coreprotocol.SettingsFetchResult{
		ErrandPolicy:        a.ws.ErrandPolicy(),
		Entry:               effective.Entry,
		ApplicationRevision: entityRevision(app), WorkspaceRevision: entityRevision(overrides), CapabilitiesRevision: entityRevision(effective.Capabilities),
		Overrides: publicWorkspaceOverrides(overrides), Accounts: make(map[string]coreprotocol.AccountView), ConnectionSecretsPresent: make(map[string]bool),
		ApplicationConnectionSecretFields: make(map[string]coreprotocol.ConnectionSecretPresence), ConnectionSecretFields: make(map[string]coreprotocol.ConnectionSecretPresence),
	}
	out.Application = publicAppWithPresence(app, out.ApplicationConnectionSecretFields)
	out.Effective = publicAppWithPresence(effective, out.ConnectionSecretFields)
	if u, err := url.Parse(app.Network.ProxyURL); err == nil {
		out.ProxyCredentialsPresent = u.User != nil || u.RawQuery != ""
	}
	out.CompactionChecks = provider.CompactionObservations(app.Accounts)
	for id, account := range app.Accounts {
		out.Accounts[id] = publicAccount(account)
	}
	for id, p := range out.ConnectionSecretFields {
		out.ConnectionSecretsPresent[id] = len(p.EnvironmentNames)+len(p.HeaderNames)+len(p.SecretRefNames) != 0 || p.CredentialRef
	}
	defaults := setting.CloneApp(setting.App{Agents: a.ws.WorkspaceAgentDefaults()}).Agents
	return out, defaults
}

func observeSettingsShells(out *coreprotocol.SettingsFetchResult, manager *terminalruntime.Manager) {
	out.TerminalShells = manager.DetectShells()
	out.AgentShells = hostshell.Detect()
}

// prepareSettings captures values/backend identity on the actor. Mutation paths
// lacking an atomic owner API fail explicitly rather than execute unsafe worker
// callbacks. The parent owns startJob/journal integration.
func (a *actor) prepareSettings(request coreprotocol.Request) (func(context.Context) coreprotocol.Response, func(coreprotocol.Response), bool) {
	result := func(value coreprotocol.Value) (func(context.Context) coreprotocol.Response, func(coreprotocol.Response), bool) {
		return func(context.Context) coreprotocol.Response { return rpccall.RespondValue(request, value) }, nil, true
	}
	bad := func(code string, err error) (func(context.Context) coreprotocol.Response, func(coreprotocol.Response), bool) {
		return func(context.Context) coreprotocol.Response { return rpccall.FaultOf(request, code, err) }, nil, true
	}
	switch request.Method {
	case coreprotocol.SettingsFetch:
		if err := rpccall.DecodeRequest(request, &coreprotocol.Empty{}); err != nil {
			return bad("invalid_request", err)
		}
		out, _ := a.captureSettings()
		manager := a.ws.TermMgr
		return func(ctx context.Context) coreprotocol.Response {
			if ctx.Err() != nil {
				return rpccall.Fault(request, "cancelled", "settings observation cancelled")
			}
			observed := out
			observeSettingsShells(&observed, manager)
			return rpccall.Respond(request, observed)
		}, nil, true
	case coreprotocol.SessionSettingsRead:
		var in coreprotocol.SessionSettingsRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad("invalid_request", err)
		}
		backend := a.ws.BackendSession(in.SessionID)
		if backend == nil {
			return bad("session_missing", errors.New("exact session is not open"))
		}
		return result(wire(publicSessionSet(backend.SettingsSnapshots())))
	case coreprotocol.AccountModels:
		var in coreprotocol.AccountModelsRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad("invalid_request", err)
		}
		before, exists := a.ws.AllAccounts()[in.AccountID]
		account := before
		if in.Draft == nil {
			if !exists {
				return bad("account_missing", errors.New("selected account is unavailable"))
			}
		} else {
			if in.Draft.ID != in.AccountID {
				return bad("invalid_request", errors.New("draft account identity differs from query owner"))
			}
			draft, err := resolveAccount(*in.Draft, before)
			if err != nil {
				return bad("invalid_request", err)
			}
			account = draft
		}
		if in.OpenRouterModel != nil {
			if !account.SupportsOpenRouter() {
				return bad("invalid_request", usertext.InputError("Select an OpenRouter account."))
			}
			fetch := a.ws.PrepareOpenRouterDirectory(account, *in.OpenRouterModel)
			return func(ctx context.Context) coreprotocol.Response {
				directory, err := fetch(ctx)
				if err != nil {
					return rpccall.FaultOf(request, "directory_failed", usertext.InputError("Could not list providers. Check the account connection."))
				}
				return rpccall.Respond(request, coreprotocol.AccountModelsResult{Directory: &directory})
			}, nil, true
		}
		var operation func(context.Context) ([]setting.ModelEntry, error)
		if in.Draft == nil {
			operation = a.ws.PrepareAccountModels("", in.AccountID, "", "")
		} else {
			operation = a.ws.PrepareDraftAccountModels(account, "", "")
		}
		return func(ctx context.Context) coreprotocol.Response {
			if ctx.Err() != nil {
				return rpccall.Fault(request, "cancelled", "model query cancelled")
			}
			models, err := operation(ctx)
			if err != nil {
				if provider.IsAgentAddress(account.Connection.ProviderURL) {
					// The agent program says what it needs, such as a sign-in.
					return rpccall.FaultOf(request, "models_failed", err)
				}
				return rpccall.FaultOf(request, "models_failed", usertext.InputError("Cannot fetch models. Check the account connection."))
			}
			return rpccall.Respond(request, coreprotocol.AccountModelsResult{Models: models})
		}, nil, true
	case coreprotocol.AccountAgentSessions:
		var in coreprotocol.AccountAgentSessionsRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad("invalid_request", err)
		}
		if _, exists := a.ws.AllAccounts()[in.AccountID]; !exists {
			return bad("account_missing", errors.New("selected account is unavailable"))
		}
		operation := a.ws.PrepareAgentSessions(in.AccountID)
		return func(ctx context.Context) coreprotocol.Response {
			if ctx.Err() != nil {
				return rpccall.Fault(request, "cancelled", "agent session list cancelled")
			}
			sessions, err := operation(ctx)
			if err != nil {
				return rpccall.FaultOf(request, "agent_sessions_failed", err)
			}
			out := coreprotocol.AccountAgentSessionsResult{Sessions: make([]coreprotocol.AgentSessionView, 0, len(sessions))}
			for _, item := range sessions {
				view := coreprotocol.AgentSessionView{ID: item.ID, Title: item.Title, CrudeSession: item.CrudeSession}
				if !item.UpdatedAt.IsZero() {
					view.UpdatedAt = item.UpdatedAt.UnixMilli()
				}
				out.Sessions = append(out.Sessions, view)
			}
			return rpccall.Respond(request, out)
		}, nil, true
	case coreprotocol.HistoryBrowse:
		var in coreprotocol.HistoryPageRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad("invalid_request", err)
		}
		operation := a.ws.HistoryDiscovery().Browse
		return func(ctx context.Context) coreprotocol.Response {
			out, err := operation(ctx, in.Query)
			if err != nil {
				return rpccall.FaultOf(request, "history_browse_failed", err)
			}
			return rpccall.Respond(request, coreprotocol.HistoryBrowseResult{Result: out})
		}, nil, true
	case coreprotocol.HistoryFolders:
		var in coreprotocol.HistoryPageRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad("invalid_request", err)
		}
		operation := a.ws.HistoryDiscovery().Folders
		return func(ctx context.Context) coreprotocol.Response {
			out, err := operation(ctx, in.Query)
			if err != nil {
				return rpccall.FaultOf(request, "history_folders_failed", err)
			}
			return rpccall.Respond(request, coreprotocol.HistoryFoldersResult{Result: out})
		}, nil, true
	case coreprotocol.HistoryRefresh:
		var in coreprotocol.Empty
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad("invalid_request", err)
		}
		operation := a.ws.HistoryDiscovery().Refresh
		return func(ctx context.Context) coreprotocol.Response {
			out, err := operation(ctx)
			if err != nil {
				return rpccall.FaultOf(request, "history_refresh_failed", err)
			}
			return rpccall.Respond(request, coreprotocol.HistoryRefreshResult{Result: out})
		}, nil, true
	case coreprotocol.HistoryLatest:
		var in coreprotocol.HistoryReadRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad("invalid_request", err)
		}
		operation := a.ws.PrepareHistoryLatest(in.Entry)
		return func(ctx context.Context) coreprotocol.Response {
			out, err := operation(ctx)
			if err != nil {
				return historyFault(request, err)
			}
			return rpccall.Respond(request, coreprotocol.HistoryLatestResult{Opening: out})
		}, nil, true
	case coreprotocol.HistorySave:
		var in coreprotocol.HistorySaveRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad("invalid_request", err)
		}
		operation, err := a.ws.PrepareHistorySave(in.Selection)
		if err != nil {
			return bad("history_save_failed", err)
		}
		return func(ctx context.Context) coreprotocol.Response {
			out, err := operation(ctx)
			if err != nil {
				return historyFault(request, err)
			}
			return rpccall.Respond(request, coreprotocol.HistorySaveResult{Saved: out})
		}, nil, true
	case coreprotocol.HistoryPage:
		var in coreprotocol.HistoryPageRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad("invalid_request", err)
		}
		discovery := a.ws.HistoryDiscovery()
		return func(ctx context.Context) coreprotocol.Response {
			page, err := discovery.Page(ctx, in.Query)
			if err != nil {
				return rpccall.FaultOf(request, "history_page_failed", err)
			}
			return rpccall.Respond(request, coreprotocol.HistoryPageResult{Page: page})
		}, nil, true
	case coreprotocol.HistoryRead:
		var in coreprotocol.HistoryReadRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad("invalid_request", err)
		}
		discovery := a.ws.HistoryDiscovery()
		return func(ctx context.Context) coreprotocol.Response {
			preview, err := discovery.Read(ctx, in.Entry)
			if err != nil {
				return rpccall.FaultOf(request, "history_read_failed", err)
			}
			return rpccall.Respond(request, coreprotocol.HistoryReadResult{Preview: preview})
		}, nil, true
	case coreprotocol.AccountRedeemSignIn:
		var in coreprotocol.AccountSignInRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad("invalid_request", err)
		}
		return func(ctx context.Context) coreprotocol.Response {
			creds, err := provider.RedeemChatGPTCode(ctx, provider.ChatGPTCode{Code: in.Code, RedirectURI: in.RedirectURI, Verifier: in.Verifier})
			if err != nil {
				return rpccall.FaultOf(request, coreprotocol.FaultSignIn, err)
			}
			return rpccall.Respond(request, coreprotocol.AccountSignInResult{OAuth: *creds})
		}, nil, true
	case coreprotocol.ProxyCheck:
		var in coreprotocol.ProxyCheckRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad("invalid_request", err)
		}
		stored := a.ws.AppDefaults().Network.ProxyURL
		if in.Scope == setting.ScopeWorkspace {
			stored = setting.StoredWorkspaceProxy(a.ws.LoadWorkspaceOverrides()).URL
		}
		if in.Proxy != nil {
			restored, err := setting.RestoreProxyPassword(in.Proxy.URL, stored)
			if err != nil {
				return bad(coreprotocol.FaultProxyCheck, err)
			}
			in.Proxy.URL = restored
		}
		check := a.ws.PrepareProxyCheck(in.Proxy)
		return func(ctx context.Context) coreprotocol.Response {
			result, err := check(ctx)
			if err != nil {
				return rpccall.FaultOf(request, coreprotocol.FaultProxyCheck, err)
			}
			return rpccall.Respond(request, coreprotocol.ProxyCheckResult{Host: result.Host, Proxy: result.Proxy, Milliseconds: result.Took.Milliseconds()})
		}, nil, true
	case coreprotocol.AccountPlanUsage:
		var in coreprotocol.AccountPlanUsageRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad("invalid_request", err)
		}
		if _, exists := a.ws.AllAccounts()[in.AccountID]; !exists {
			return bad("account_missing", errors.New("selected account is unavailable"))
		}
		operation := a.ws.PreparePlanUsage(in.AccountID, in.Read)
		return func(ctx context.Context) coreprotocol.Response {
			if ctx.Err() != nil {
				return rpccall.Fault(request, "cancelled", "plan usage read cancelled")
			}
			usage, err := operation(ctx)
			if err != nil {
				return rpccall.FaultOf(request, "plan_usage_failed", usertext.InputError(planProblem(err, "Cannot read plan usage. Check the account connection.")))
			}
			return rpccall.Respond(request, coreprotocol.AccountPlanUsageResult{Usage: usage})
		}, nil, true
	case coreprotocol.AccountPlanReset:
		var in coreprotocol.AccountPlanResetRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad("invalid_request", err)
		}
		if _, exists := a.ws.AllAccounts()[in.AccountID]; !exists {
			return bad("account_missing", errors.New("selected account is unavailable"))
		}
		if strings.TrimSpace(in.RequestID) == "" {
			return bad("invalid_request", errors.New("a usage reset needs a request ID"))
		}
		operation := a.ws.PreparePlanReset(in.AccountID, in.RequestID, in.OfferID)
		return func(ctx context.Context) coreprotocol.Response {
			if ctx.Err() != nil {
				return rpccall.Fault(request, "cancelled", "usage reset cancelled before it was sent")
			}
			result, err := operation(ctx)
			if err != nil {
				return rpccall.FaultOf(request, "plan_reset_failed", usertext.InputError(planProblem(err, "Cannot use the usage reset. Check plan usage before you try again.")))
			}
			return rpccall.Respond(request, coreprotocol.AccountPlanResetResult{Result: result})
		}, nil, true
	case coreprotocol.CapabilityRuntime:
		var in coreprotocol.CapabilityRuntimeRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad("invalid_request", err)
		}
		service := a.ws.Capabilities
		return func(ctx context.Context) coreprotocol.Response {
			if ctx.Err() != nil {
				return rpccall.Fault(request, "cancelled", "capability observation cancelled")
			}
			var snapshot captypes.Snapshot
			if service != nil {
				snapshot = service.Snapshot()
			}
			result := publicCapabilityResult(snapshot, nil, "")
			result.Digest = entityRevision(result)
			if in.Known == result.Digest {
				result = coreprotocol.CapabilityResult{Digest: result.Digest, Unchanged: true}
			}
			return rpccall.Respond(request, result)
		}, nil, true
	case coreprotocol.HistoryContinuation, coreprotocol.SessionSettingsSave, coreprotocol.SessionSettingsReset, coreprotocol.SessionMultiAgentToggle, coreprotocol.SessionCapabilityToggle:
		return a.prepareSessionSettings(request)
	case coreprotocol.AccountChange, coreprotocol.ApplicationPreferencesSave, coreprotocol.CapabilitySnapshot, coreprotocol.CapabilityAction, coreprotocol.CapabilityAcquisitionPreview, coreprotocol.SkillInput:
		return a.prepareApplicationSettings(request)
	}
	return nil, nil, false
}

func settingsMutation(method string) bool {
	switch method {
	case coreprotocol.HistoryContinuation, coreprotocol.HistorySave, coreprotocol.SessionSettingsSave, coreprotocol.SessionSettingsReset, coreprotocol.SessionMultiAgentToggle, coreprotocol.SessionCapabilityToggle, coreprotocol.AccountChange, coreprotocol.CapabilityAction, coreprotocol.SkillInput, coreprotocol.ApplicationPreferencesSave:
		return true
	}
	return false
}

// Passive capability observations alone bypass the settings lane. Editable
// settings reads still capture after prior writers publish their committed
// preimages. OAuth/connect may last minutes; a home-state read cannot wait there.
// A model list captures its account on the actor and then waits on the
// provider's network. Holding the lane for that wait blocked every settings
// save behind an endpoint that does not answer.
func serializedSettings(method string) bool {
	switch method {
	case coreprotocol.CapabilityRuntime, coreprotocol.CapabilitySnapshot, coreprotocol.AccountModels, coreprotocol.AccountAgentSessions, coreprotocol.HistoryLatest, coreprotocol.HistoryPage, coreprotocol.HistoryRead, coreprotocol.HistoryBrowse, coreprotocol.HistoryFolders, coreprotocol.HistoryRefresh, coreprotocol.AccountPlanUsage, coreprotocol.AccountPlanReset, coreprotocol.ProxyCheck, coreprotocol.AccountRedeemSignIn:
		return false
	}
	return strings.HasPrefix(method, "settings.") || method == coreprotocol.WorkspaceOverridesSet
}

// planProblem passes a provider's complete user sentence through; any other
// failure keeps its diagnostic in the log and shows the fallback.
func planProblem(err error, fallback string) string {
	if problem, ok := errors.AsType[provider.PlanUsageError](err); ok {
		return problem.Error()
	}
	return fallback
}

func historyFault(req coreprotocol.Request, err error) coreprotocol.Response {
	code := "history_read_failed"
	if req.Method == coreprotocol.HistorySave {
		code = "history_save_failed"
	}
	if errors.Is(err, sessionimport.ErrSourceChanged) {
		code = "history_source_changed"
	} else if held, ok := errors.AsType[*session.HistoryImported](err); ok && held.Changed {
		code = "history_import_changed"
	}
	return rpccall.FaultOf(req, code, err)
}
