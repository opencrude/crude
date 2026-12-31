package remote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"crude/agent/provider"
	"crude/agent/session"
	"crude/core/coreclient"
	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/internal/network"
	"crude/types/accounting"
	"crude/types/setting"
	"crude/workspace"

	"golang.org/x/sync/errgroup"
)

// StoredSecret is the shared stored-secret marker; see setting.StoredSecret.
const StoredSecret = setting.StoredSecret

// storedKey marks the write-only extra request body the core retains. The
// body is one JSON object, so it is kept or replaced as a whole.
const storedKey = setting.StoredSecret

// settingsSnapshot is the replicated, redacted settings state.
type settingsSnapshot struct {
	fetch    coreprotocol.SettingsFetchResult
	defaults setting.Agents
}

type settingsReplica struct {
	w       *Workspace
	current settingsSnapshot
	ready   bool
}

func (s *settingsReplica) load(ctx context.Context) (settingsSnapshot, error) {
	var out settingsSnapshot
	var overrides coreprotocol.OverridesResult
	// Independent reads: one round trip, not two.
	reads, readCtx := errgroup.WithContext(ctx)
	reads.Go(func() error {
		return s.w.call(readCtx, coreprotocol.SettingsFetch, &coreprotocol.Empty{}, &out.fetch)
	})
	reads.Go(func() error {
		return s.w.call(readCtx, coreprotocol.WorkspaceOverrides, &coreprotocol.Empty{}, &overrides)
	})
	if err := reads.Wait(); err != nil {
		return out, err
	}
	out.defaults = overrides.AgentDefaults
	return out, nil
}

func (s *settingsReplica) install(snapshot settingsSnapshot) bool {
	s.w.settingsMu.Lock()
	defer s.w.settingsMu.Unlock()
	changed := !s.ready || !reflect.DeepEqual(s.current, snapshot)
	s.current, s.ready = snapshot, true
	return changed
}

// accounts restores replica accounts with stored-secret markers.
func (s *settingsReplica) accounts() map[string]provider.Account {
	out := make(map[string]provider.Account, len(s.current.fetch.Accounts))
	for id, view := range s.current.fetch.Accounts {
		account := provider.Account{ModelTiers: view.ModelTiers.Clone(), ID: view.ID, ProviderID: view.ProviderID, Label: view.Label, Connection: provider.CloneTemplate(view.Connection)}
		if view.APIKeyPresent {
			account.APIKey = StoredSecret
		}
		if view.OAuthPresent {
			account.OAuth = &provider.OAuthCredentials{AccessToken: StoredSecret, RefreshToken: StoredSecret}
		}
		// Header names are public; each stored value stays in the core.
		account.Connection.Headers = setting.StoredEntries(view.HeaderNames)
		if view.ExtraBodyPresent {
			account.Connection.ExtraBody = map[string]any{storedKey: StoredSecret}
		}
		out[id] = account
	}
	return out
}

func (w *Workspace) AllAccounts() map[string]provider.Account {
	w.settingsMu.RLock()
	defer w.settingsMu.RUnlock()
	return w.settings.accounts()
}

// AccountName reads one label from the replica; it copies no account.
func (w *Workspace) AccountName(accountID string) string {
	if accountID == "" {
		return ""
	}
	w.settingsMu.RLock()
	defer w.settingsMu.RUnlock()
	view, ok := w.settings.current.fetch.Accounts[accountID]
	return setting.SavedAccountName(view.Label, ok)
}

// AccountProtocol reads one account's wire protocol from the replica.
func (w *Workspace) AccountProtocol(accountID string) string {
	if accountID == "" {
		return ""
	}
	w.settingsMu.RLock()
	defer w.settingsMu.RUnlock()
	return w.settings.current.fetch.Accounts[accountID].Connection.APIStandard
}

// AppDefaults returns the application settings without the workspace layer.
func (w *Workspace) AppDefaults() setting.App {
	w.settingsMu.RLock()
	defer w.settingsMu.RUnlock()
	value := setting.MergeAppWorkspace(w.settings.current.fetch.Application, setting.WorkspaceOverrides{})
	value.Accounts = w.settings.accounts()
	markStoredConnections(value.Capabilities, w.settings.current.fetch.ApplicationConnectionSecretFields)
	value.CompactionChecks = slices.Clone(w.settings.current.fetch.CompactionChecks)
	value.TerminalShells = setting.CloneTerminalShells(w.settings.current.fetch.TerminalShells)
	value.AgentShells = setting.CloneTerminalShells(w.settings.current.fetch.AgentShells)
	return value
}

// AnalysisSettings returns the effective workspace analysis settings, normalized.
func (w *Workspace) AnalysisSettings() setting.WorkspaceAnalysis {
	w.settingsMu.RLock()
	defer w.settingsMu.RUnlock()
	return setting.NormalizeWorkspaceAnalysis(w.settings.current.fetch.Effective.Analysis)
}

func (w *Workspace) DesktopPresencePreferences() (int, bool) {
	w.settingsMu.RLock()
	defer w.settingsMu.RUnlock()
	s := w.settings.current.fetch.Effective.UI.DesktopNotifications
	return s.AwayMinutesOrDefault(), s.Active()
}

// LoadAppSettings returns the effective application settings with defaults applied.
func (w *Workspace) LoadAppSettings() setting.App {
	w.settingsMu.RLock()
	defer w.settingsMu.RUnlock()
	// This is already resolved by the core's workspace settings owner. Resolving
	// it again as an application layer would erase workspace-only choices.
	value := setting.CloneApp(w.settings.current.fetch.Effective)
	value.Entry = w.settings.current.fetch.Entry
	// Entry describes this shell. The effective settings still belong to the
	// workspace: another shell may already use its language servers.
	value.Entry.FileOnly = w.FileOnly()
	setting.ApplyAppDefaults(&value)
	value.Accounts = w.settings.accounts()
	markStoredConnections(value.Capabilities, w.settings.current.fetch.ConnectionSecretFields)
	value.CompactionChecks = slices.Clone(w.settings.current.fetch.CompactionChecks)
	value.TerminalShells = setting.CloneTerminalShells(w.settings.current.fetch.TerminalShells)
	value.AgentShells = setting.CloneTerminalShells(w.settings.current.fetch.AgentShells)
	return value
}

// LoadWorkspaceOverrides returns the saved workspace overrides.
func (w *Workspace) LoadWorkspaceOverrides() setting.WorkspaceOverrides {
	w.settingsMu.RLock()
	defer w.settingsMu.RUnlock()
	return w.settings.current.fetch.Overrides
}

// WorkspaceAgentDefaults returns the agent defaults that the workspace uses.
func (w *Workspace) WorkspaceAgentDefaults() setting.Agents {
	w.settingsMu.RLock()
	defer w.settingsMu.RUnlock()
	return setting.MergeAppWorkspace(setting.App{Agents: w.settings.current.defaults}, setting.WorkspaceOverrides{}).Agents
}

func (w *Workspace) settingsBase() coreprotocol.SettingsFetchResult {
	w.settingsMu.RLock()
	defer w.settingsMu.RUnlock()
	return w.settings.current.fetch
}

func (w *Workspace) refreshSettings() { w.resetTopic(coreprotocol.TopicSettings) }

// RequestSettingsShellDiscovery asks the existing settings subscription for a
// fresh observation. This only signals the owned subscription; it performs no
// RPC on the caller and introduces no second replica writer.
func (w *Workspace) RequestSettingsShellDiscovery() { w.refreshSettings() }

// draft converts an edited account into a write-only draft. Unchanged stored
// markers keep the core's credentials; anything else replaces or clears them.
func draft(after provider.Account, before coreprotocol.AccountView, exists bool) coreprotocol.AccountDraft {
	connection := provider.CloneTemplate(after.Connection)
	headers, extra := connection.Headers, connection.ExtraBody
	connection.Headers, connection.ExtraBody = nil, nil
	out := coreprotocol.AccountDraft{ID: after.ID, ProviderID: after.ProviderID, Label: after.Label, Connection: connection}
	if exists && after.Connection.ProviderURL == before.Connection.ProviderURL {
		out.Endpoint.Keep = true
	} else {
		url := after.Connection.ProviderURL
		out.Endpoint.Value = &url
	}
	if exists && after.APIKey == StoredSecret {
		out.APIKey.Keep = true
	} else if after.APIKey != "" {
		key := after.APIKey
		out.APIKey.Value = &key
	}
	switch {
	case after.OAuth == nil:
	case exists && after.OAuth.AccessToken == StoredSecret:
		out.OAuth.Keep = true
	default:
		oauth := *after.OAuth
		out.OAuth.Value = &oauth
	}
	out.Headers = mapUpdate(headers)
	switch {
	case exists && len(extra) == 1 && extra[storedKey] == StoredSecret:
		out.ExtraBody.Keep = true
	case len(extra) != 0:
		copy := maps.Clone(extra)
		out.ExtraBody.Value = &copy
	}
	return out
}

// SaveAccountChange saves an account change and refreshes the settings.
func (w *Workspace) SaveAccountChange(change setting.AccountChange) error {
	before, exists := w.settingsBase().Accounts[change.ID]
	request := coreprotocol.AccountChangeRequest{ID: change.ID, RemovalPreview: change.RemovalPreview, ForgetCompaction: change.ForgetCompaction}
	if change.Before != nil && (!exists || !reflect.DeepEqual(change.Before.Connection.OpenRouter, before.Connection.OpenRouter)) {
		return setting.ErrAccountChanged
	}
	if exists && (change.After == nil || change.ForgetCompaction || change.DisconnectsChatGPT() ||
		!reflect.DeepEqual(change.After.Connection.OpenRouter, before.Connection.OpenRouter)) {
		request.BeforeRevision = before.Revision
	}
	if change.After != nil {
		value := draft(*change.After, before, exists)
		request.After = &value
	}
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	if _, err := w.rpc().ChangeAccount(ctx, request); err != nil {
		return err
	}
	w.refreshSettings()
	return nil
}

// PreparePreferencesSave returns a function that saves preference edits at the given scope.
func (w *Workspace) PreparePreferencesSave(scope setting.Scope, edits []setting.Edit, saveID ...uint64) func() workspace.PreferencesSaveResult {
	base := w.settingsBase()
	application := base.Application
	var identity uint64
	if len(saveID) > 0 {
		identity = saveID[0]
	}
	return func() workspace.PreferencesSaveResult {
		ctx, cancel := context.WithTimeout(w.ctx, callTimeout)
		defer cancel()
		result := workspace.PreferencesSaveResult{Scope: scope, AppSettings: application, Overrides: base.Overrides}
		// A save that waits behind another settings operation says so, and
		// one that never starts is withdrawn with a definite answer.
		var waitingMu sync.Mutex
		waiting := ""
		progress := func(text string) {
			waitingMu.Lock()
			waiting = text
			waitingMu.Unlock()
			w.send(shellport.PreferencesSaveProgressMsg{Owner: w, SaveID: identity, Text: text})
		}
		save := func(method string, in coreprotocol.Value, out coreprotocol.Target) error {
			client, id := w.conn()
			if client == nil {
				return errDisconnected
			}
			err := client.CallMutationWithProgress(ctx, id, method, in, out, progress)
			waitingMu.Lock()
			defer waitingMu.Unlock()
			return preferencesSaveError(err, waiting)
		}
		if scope == setting.ScopeWorkspace {
			var out coreprotocol.WorkspacePreferencesResult
			if err := save(coreprotocol.WorkspaceOverridesSet, &coreprotocol.WorkspacePreferencesRequest{Edits: edits}, &out); err != nil {
				result.Err = err
				return result
			}
			result.Effective = out.Effective
			result.Overrides = out.Overrides
			result.RefreshErr = w.refreshTopicApplied(ctx, coreprotocol.TopicSettings)
			return result
		}
		var out coreprotocol.ApplicationPreferencesResult
		proxy := coreprotocol.SecretString{Keep: true}
		for _, edit := range edits {
			if slices.Equal(edit.Path, []string{"network", "proxy_url"}) {
				var url string
				if json.Unmarshal(edit.After, &url) == nil {
					proxy = coreprotocol.SecretString{Value: &url}
				}
			}
		}
		err := save(coreprotocol.ApplicationPreferencesSave, &coreprotocol.ApplicationPreferencesRequest{Edits: edits, ProxyURL: proxy}, &out)
		if err != nil {
			result.Err = err
			return result
		}
		result.AppSettings = out.Value
		result.Effective = setting.MergeAppWorkspace(out.Value, base.Overrides)
		result.RefreshErr = w.refreshTopicApplied(ctx, coreprotocol.TopicSettings)
		return result
	}
}

// preferencesSaveError preserves a known final result. Failure to join an
// admitted save is not evidence that it did not write; its identity stays in
// the detailed error and the core's settings topic remains authoritative.
func preferencesSaveError(err error, waiting string) error {
	var uncertain *coreclient.UncertainError
	if err == nil || !errors.Is(err, context.DeadlineExceeded) && !errors.As(err, &uncertain) {
		return err
	}
	reason := "The core did not answer in " + callTimeout.String()
	if waiting != "" {
		reason = strings.TrimSuffix(waiting, ".")
	}
	return fmt.Errorf("%s. The save can still complete. Your changes are kept. Check the saved values before you retry: %w", reason, err)
}

// ApplyPreferencesSave does not install an unsequenced command result over a
// newer pushed settings value. The authoritative topic announces the save.
func (w *Workspace) ApplyPreferencesSave(workspace.PreferencesSaveResult) {}

func (w *Workspace) models(request coreprotocol.AccountModelsRequest) func(context.Context) ([]setting.ModelEntry, error) {
	rpc := w.rpc()
	return func(ctx context.Context) ([]setting.ModelEntry, error) {
		ctx, cancel := context.WithTimeout(ctx, 2*callTimeout)
		defer cancel()
		result, err := rpc.QueryAccountModels(ctx, request)
		return result.Models, err
	}
}

// PrepareAccountModels returns a function that fetches the models of a saved account.
func (w *Workspace) PrepareAccountModels(templateID string, accountID, baseURL, standardID string) func(context.Context) ([]setting.ModelEntry, error) {
	before, exists := w.settingsBase().Accounts[accountID]
	if !exists {
		return func(context.Context) ([]setting.ModelEntry, error) {
			return nil, errors.New("account is not configured")
		}
	}
	if templateID != "" && templateID != before.ProviderID {
		return func(context.Context) ([]setting.ModelEntry, error) {
			return nil, errors.New("account does not belong to the selected connection")
		}
	}
	request := coreprotocol.AccountModelsRequest{AccountID: accountID}
	if baseURL != "" || standardID != "" {
		account := w.AllAccounts()[accountID]
		if baseURL != "" {
			account.Connection.ProviderURL = baseURL
		}
		if standardID != "" {
			account.Connection.APIStandard = standardID
		}
		value := draft(account, before, true)
		request.Draft = &value
	}
	return w.models(request)
}

// PrepareDraftAccountModels returns a function that fetches models for an account draft.
func (w *Workspace) PrepareDraftAccountModels(account provider.Account, baseURL, standardID string) func(context.Context) ([]setting.ModelEntry, error) {
	if account.ID == "" || account.ProviderID == "" {
		return func(context.Context) ([]setting.ModelEntry, error) {
			return nil, errors.New("select an account before fetching models")
		}
	}
	before, exists := w.settingsBase().Accounts[account.ID]
	if baseURL != "" {
		account.Connection.ProviderURL = baseURL
	}
	if standardID != "" {
		account.Connection.APIStandard = standardID
	}
	value := draft(account, before, exists)
	request := coreprotocol.AccountModelsRequest{AccountID: account.ID, Draft: &value}
	return w.models(request)
}

// PrepareOpenRouterDirectory uses the model query's account and secret handling.
func (w *Workspace) PrepareOpenRouterDirectory(account provider.Account, model string) func(context.Context) (provider.OpenRouterDirectory, error) {
	before, exists := w.settingsBase().Accounts[account.ID]
	value := draft(account, before, exists)
	request := coreprotocol.AccountModelsRequest{AccountID: account.ID, Draft: &value, OpenRouterModel: &model}
	rpc := w.rpc()
	return func(ctx context.Context) (provider.OpenRouterDirectory, error) {
		ctx, cancel := context.WithTimeout(ctx, 2*callTimeout)
		defer cancel()
		result, err := rpc.QueryAccountModels(ctx, request)
		if err != nil {
			return provider.OpenRouterDirectory{}, err
		}
		if result.Directory == nil {
			return provider.OpenRouterDirectory{}, errors.New("missing provider directory")
		}
		return *result.Directory, nil
	}
}

// RedeemChatGPTCode finishes a browser sign-in in the core.
func (w *Workspace) RedeemChatGPTCode(ctx context.Context, code provider.ChatGPTCode) (*provider.OAuthCredentials, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*callTimeout)
	defer cancel()
	creds, err := w.rpc().RedeemChatGPTCode(ctx, code)
	if fault, ok := errors.AsType[*coreprotocol.Fault](err); ok && fault.Code == coreprotocol.FaultSignIn {
		return nil, &provider.ChatGPTSignInError{Msg: fault.Message}
	}
	return creds, err
}

// PrepareProxyCheck returns a function that tries a proxy choice in the core,
// where the workspace's connections start.
func (w *Workspace) PrepareProxyCheck(scope setting.Scope, proxy *network.Proxy) func(context.Context) (network.CheckResult, error) {
	rpc := w.rpc()
	return func(ctx context.Context) (network.CheckResult, error) {
		ctx, cancel := context.WithTimeout(ctx, 2*callTimeout)
		defer cancel()
		result, err := rpc.QueryProxyCheck(ctx, coreprotocol.ProxyCheckRequest{Scope: scope, Proxy: proxy})
		return network.CheckResult{Host: result.Host, Proxy: result.Proxy, Took: time.Duration(result.Milliseconds) * time.Millisecond}, err
	}
}

// PreparePlanUsage returns a function that reads a saved account's plan usage
// in the core, which holds the account's sign-in.
func (w *Workspace) PreparePlanUsage(accountID string, read accounting.PlanRead) func(context.Context) (accounting.PlanUsage, error) {
	rpc := w.rpc()
	return func(ctx context.Context) (accounting.PlanUsage, error) {
		ctx, cancel := context.WithTimeout(ctx, 2*callTimeout)
		defer cancel()
		result, err := rpc.QueryAccountPlanUsage(ctx, coreprotocol.AccountPlanUsageRequest{AccountID: accountID, Read: read})
		return result.Usage, err
	}
}

// PrepareAgentSessions returns a function that lists, in the core, the
// sessions that an agent program account keeps for this workspace.
func (w *Workspace) PrepareAgentSessions(accountID string) func(context.Context) ([]session.AgentSession, error) {
	rpc := w.rpc()
	return func(ctx context.Context) ([]session.AgentSession, error) {
		ctx, cancel := context.WithTimeout(ctx, 2*callTimeout)
		defer cancel()
		result, err := rpc.QueryAgentSessions(ctx, coreprotocol.AccountAgentSessionsRequest{AccountID: accountID})
		if err != nil {
			return nil, err
		}
		sessions := make([]session.AgentSession, 0, len(result.Sessions))
		for _, item := range result.Sessions {
			entry := session.AgentSession{ID: item.ID, Title: item.Title, CrudeSession: item.CrudeSession}
			if item.UpdatedAt > 0 {
				entry.UpdatedAt = time.UnixMilli(item.UpdatedAt)
			}
			sessions = append(sessions, entry)
		}
		return sessions, nil
	}
}

// PreparePlanReset returns a function that redeems one usage reset in the core.
func (w *Workspace) PreparePlanReset(accountID, requestID, offerID string) func(context.Context) (accounting.PlanResetResult, error) {
	rpc := w.rpc()
	return func(ctx context.Context) (accounting.PlanResetResult, error) {
		ctx, cancel := context.WithTimeout(ctx, 2*callTimeout)
		defer cancel()
		result, err := rpc.RedeemAccountPlanReset(ctx, coreprotocol.AccountPlanResetRequest{AccountID: accountID, RequestID: requestID, OfferID: offerID})
		return result.Result, err
	}
}

// ErrandPolicy is the attached core's resolved generation, not a local merge.
func (w *Workspace) ErrandPolicy() setting.ErrandPolicy {
	w.settingsMu.RLock()
	defer w.settingsMu.RUnlock()
	return w.settings.current.fetch.ErrandPolicy
}
