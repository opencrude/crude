package workspace

import (
	"context"
	"fmt"
	"path/filepath"
	"reflect"

	"crude/agent/provider"
	"crude/agent/session"
	"crude/types/accounting"
	"crude/types/setting"
)

// ModelCatalogUpdated runs off the UI thread and never creates notices or jobs.
func (w *Workspace) ModelCatalogUpdated(generation uint64) {
	if w.eventBus != nil {
		w.eventBus.Send(setting.ModelCatalogUpdatedMsg{Generation: generation})
	}
}

// AllAccounts returns independent snapshots from the live credential owner.
// Settings must read these rather than an app snapshot containing old tokens.
func (w *Workspace) AllAccounts() map[string]provider.Account {
	if w.sessionCfg != nil {
		if w.sessionCfg.AccountManager != nil {
			return w.sessionCfg.AccountManager.Snapshot()
		}
		return cloneAccounts(w.sessionCfg.Accounts)
	}
	return cloneAccounts(w.appDefaults.Accounts)
}

// AccountName is the name people see for an account; it copies no credential.
func (w *Workspace) AccountName(accountID string) string {
	if accountID == "" {
		return ""
	}
	if w.sessionCfg != nil && w.sessionCfg.AccountManager != nil {
		label, ok := w.sessionCfg.AccountManager.Label(accountID)
		return setting.SavedAccountName(label, ok)
	}
	accounts := w.appDefaults.Accounts
	if w.sessionCfg != nil {
		accounts = w.sessionCfg.Accounts
	}
	return setting.AccountName(accounts, accountID)
}

// AccountProtocol is the wire protocol of an account; it copies no
// credential that a caller could keep.
func (w *Workspace) AccountProtocol(accountID string) string {
	if accountID == "" {
		return ""
	}
	return w.AllAccounts()[accountID].Connection.APIStandard
}

// SessionConnectionIssue leaves a resumed transcript readable while the
// UI offers explicit repair of a missing or removed connection.
func (w *Workspace) SessionConnectionIssue(sessionID string) error {
	backend := w.BackendSession(sessionID)
	if backend == nil {
		return nil
	}
	return backend.ConnectionIssue()
}

func cloneAccounts(accounts map[string]provider.Account) map[string]provider.Account {
	if accounts == nil {
		return nil
	}
	out := make(map[string]provider.Account, len(accounts))
	for id, account := range accounts {
		out[id] = provider.CloneAccount(account)
	}
	return out
}

// PrepareAccountModels captures the connection on the UI owner thread; only
// the returned operation performs I/O. A settings save or tab switch cannot
// race a background read of sessionCfg's maps.
func (w *Workspace) PrepareAccountModels(templateID string, accountID, baseURL, standardID string) func(context.Context) ([]setting.ModelEntry, error) {
	cfg := w.sessionCfg
	if cfg == nil {
		return func(context.Context) ([]setting.ModelEntry, error) {
			return nil, fmt.Errorf("account configuration is unavailable")
		}
	}
	p, err := cfg.ConnectionProvider(accountID)
	if err != nil {
		return func(context.Context) ([]setting.ModelEntry, error) { return nil, err }
	}
	if templateID != "" && templateID != p.ID {
		return func(context.Context) ([]setting.ModelEntry, error) {
			return nil, fmt.Errorf("account %q does not belong to template %q", accountID, templateID)
		}
	}
	if baseURL != "" {
		p.BaseURL = baseURL
	}
	if standardID != "" {
		if err := p.SetProtocolID(standardID); err != nil {
			return func(context.Context) ([]setting.ModelEntry, error) { return nil, err }
		}
	}
	return accountModelOperation(p)
}

func accountModelOperation(p *provider.Provider) func(context.Context) ([]setting.ModelEntry, error) {
	return func(ctx context.Context) ([]setting.ModelEntry, error) {
		models, err := p.ListModels(ctx)
		if err != nil {
			return nil, err
		}
		return setting.ModelEntriesFromInfos(models), nil
	}
}

// PrepareDraftAccountModels lets a newly added/reconnected account discover
// models before Save without activating or persisting that draft. Unchanged
// saved accounts use their durable token manager, including refresh.
func (w *Workspace) PrepareDraftAccountModels(account provider.Account, baseURL, standardID string) func(context.Context) ([]setting.ModelEntry, error) {
	p, err := w.draftConnection(account)
	if err != nil {
		return func(context.Context) ([]setting.ModelEntry, error) { return nil, err }
	}
	if baseURL != "" {
		p.BaseURL = baseURL
	}
	if standardID != "" {
		if err := p.SetProtocolID(standardID); err != nil {
			return func(context.Context) ([]setting.ModelEntry, error) { return nil, err }
		}
	}
	return accountModelOperation(p)
}

func (w *Workspace) draftConnection(account provider.Account) (*provider.Provider, error) {
	if account.ID == "" || account.ProviderID == "" {
		return nil, fmt.Errorf("select an account before fetching models")
	}
	if w.sessionCfg != nil && w.sessionCfg.AccountManager != nil {
		if saved, ok := w.sessionCfg.AccountManager.Account(account.ID); ok && reflect.DeepEqual(saved, account) {
			return w.sessionCfg.ConnectionProvider(account.ID)
		}
	}
	draftCfg := &session.Config{
		Accounts: map[string]provider.Account{account.ID: provider.CloneAccount(account)},
	}
	if address, err := provider.ParseAgentAddress(account.Connection.ProviderURL); err == nil && address.Account != "" && w.sessionCfg != nil && w.sessionCfg.AccountManager != nil {
		// The draft of an agent account can use the models of a saved account.
		if source, ok := w.sessionCfg.AccountManager.Account(address.Account); ok {
			draftCfg.Accounts[source.ID] = source
		}
	}
	draftCfg.AccountManager = provider.NewAccountManager(draftCfg.Accounts, nil).Via(w.route)
	return draftCfg.ConnectionProvider(account.ID)
}

// PreparePlanUsage captures the saved account's connection on the owner
// thread; only the returned operation reads the network. It reports the
// subscription plan's usage windows, credits and redeemable usage resets.
func (w *Workspace) PreparePlanUsage(accountID string, read accounting.PlanRead) func(context.Context) (accounting.PlanUsage, error) {
	p, err := w.planConnection(accountID)
	if err != nil {
		return func(context.Context) (accounting.PlanUsage, error) { return accounting.PlanUsage{}, err }
	}
	return func(ctx context.Context) (accounting.PlanUsage, error) {
		return p.PlanUsage(ctx, read)
	}
}

// PreparePlanReset captures the saved account for one usage-reset redeem.
// requestID is the idempotency key: a repeated request spends no second reset.
func (w *Workspace) PreparePlanReset(accountID, requestID, offerID string) func(context.Context) (accounting.PlanResetResult, error) {
	p, err := w.planConnection(accountID)
	if err != nil {
		return func(context.Context) (accounting.PlanResetResult, error) { return accounting.PlanResetResult{}, err }
	}
	return func(ctx context.Context) (accounting.PlanResetResult, error) {
		return p.RedeemPlanReset(ctx, requestID, offerID)
	}
}

func (w *Workspace) planConnection(accountID string) (*provider.Provider, error) {
	cfg := w.sessionCfg
	if cfg == nil {
		return nil, provider.PlanUsageError("Account settings are not loaded. Try again.")
	}
	account, ok := cfg.Accounts[accountID]
	if cfg.AccountManager != nil {
		account, ok = cfg.AccountManager.Account(accountID)
	}
	if !ok {
		return nil, provider.PlanUsageError("Save the account before you read its plan usage.")
	}
	if !provider.PlanUsageSupported(account.Connection) {
		return nil, provider.PlanUsageError("This connection does not report usage. See the billing page of the service.")
	}
	if account.Connection.APIStandard != provider.AgentProtocolID && account.OAuth == nil && account.APIKey == "" {
		return nil, provider.PlanUsageError("Save the account credentials to read usage.")
	}
	return cfg.ConnectionProvider(accountID)
}

// PrepareAgentSessions captures an agent program account on the owner. The
// returned operation lists the sessions that the agent keeps for this
// workspace's folder; it starts the agent program, so it runs off the owner.
func (w *Workspace) PrepareAgentSessions(accountID string) func(context.Context) ([]session.AgentSession, error) {
	cfg := w.sessionCfg
	if cfg == nil {
		return func(context.Context) ([]session.AgentSession, error) {
			return nil, fmt.Errorf("account configuration is unavailable")
		}
	}
	p, err := cfg.ConnectionProvider(accountID)
	if err != nil {
		return func(context.Context) ([]session.AgentSession, error) { return nil, err }
	}
	root, dir := w.RootPath, filepath.Join(w.WorkspaceDir, "sessions")
	return func(ctx context.Context) ([]session.AgentSession, error) {
		return session.ListAgentSessions(ctx, p, root, dir)
	}
}
