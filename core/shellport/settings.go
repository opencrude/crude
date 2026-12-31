package shellport

import (
	"context"

	"crude/agent/provider"
	"crude/agent/session"
	"crude/internal/network"
	"crude/types/accounting"
	"crude/types/setting"
	"crude/workspace"
)

// Settings loads, previews and persists application and workspace settings.
type Settings interface {
	// LoadAppSettings returns the effective settings for this workspace:
	// application defaults overlaid with workspace overrides.
	LoadAppSettings() setting.App
	// These passive reads use the same effective settings owner, without
	// materializing an entire settings form on the UI clock.
	AnalysisSettings() setting.WorkspaceAnalysis
	ErrandPolicy() setting.ErrandPolicy
	DesktopPresencePreferences() (awayMinutes int, notificationsActive bool)
	// AppDefaults returns the application-layer settings (no workspace overlay).
	AppDefaults() setting.App
	// LoadWorkspaceOverrides reads the sparse workspace overlay from workspace.db.
	LoadWorkspaceOverrides() setting.WorkspaceOverrides
	// WorkspaceAgentDefaults returns the effective defaults shown by the
	// persistent settings dialog.
	WorkspaceAgentDefaults() setting.Agents
	// SaveAccountChange writes one explicit account operation through the app's
	// atomic config owner. An unwired workspace must fail, never claim success.
	SaveAccountChange(change setting.AccountChange) error
	// AllAccounts returns independent snapshots from the live credential owner.
	// Settings must read these rather than an app snapshot containing old tokens.
	AllAccounts() map[string]provider.Account
	// AccountProtocol is the wire protocol of an account, such as "mcp"
	// for an MCP client account. It copies no credential.
	AccountProtocol(accountID string) string
	// AccountName is the name people see for an account (setting.AccountName).
	// It copies no credential, so a frame can ask it.
	AccountName(accountID string) string
	// PreparePreferencesSave captures the exact persistence owners before
	// a command runs. A project switch cannot redirect a late save into its
	// replacement DB. The returned work performs no live workspace/session
	// mutation. The optional save ID binds progress to the initiating form.
	PreparePreferencesSave(scope setting.Scope, edits []setting.Edit, saveID ...uint64) func() workspace.PreferencesSaveResult
	// ApplyPreferencesSave publishes a successful command snapshot, with no file
	// or database reads. The frontend rejects stale workspace/overlay generations
	// first.
	ApplyPreferencesSave(result workspace.PreferencesSaveResult)
	// PrepareAccountModels captures the connection on the UI owner thread; only
	// the returned operation performs I/O. A settings save or tab switch cannot
	// race a background read of sessionCfg's maps.
	PrepareAccountModels(templateID string, accountID, baseURL, standardID string) func(context.Context) ([]setting.ModelEntry, error)
	// PrepareDraftAccountModels lets a newly added/reconnected account discover
	// models before Save without activating or persisting that draft. Unchanged
	// saved accounts use their durable token manager, including refresh.
	PrepareDraftAccountModels(account provider.Account, baseURL, standardID string) func(context.Context) ([]setting.ModelEntry, error)
	// PrepareOpenRouterDirectory reads providers or exact model endpoints
	// without saving or activating the draft.
	PrepareOpenRouterDirectory(account provider.Account, model string) func(context.Context) (provider.OpenRouterDirectory, error)
	// RedeemChatGPTCode finishes a browser sign-in where the workspace's
	// connections start.
	RedeemChatGPTCode(ctx context.Context, code provider.ChatGPTCode) (*provider.OAuthCredentials, error)
	// PrepareProxyCheck captures the connection of the main agent. The
	// returned operation reaches its server with a proxy choice that need not
	// be saved; nil tries the application's.
	PrepareProxyCheck(scope setting.Scope, proxy *network.Proxy) func(context.Context) (network.CheckResult, error)
	// PreparePlanUsage captures a saved subscription account; only the
	// returned operation reads its usage. Only Settings needs reset offers.
	PreparePlanUsage(accountID string, read accounting.PlanRead) func(context.Context) (accounting.PlanUsage, error)
	// PreparePlanReset captures one usage-reset redeem. requestID is the
	// provider's idempotency key: repeating it spends no second reset.
	PreparePlanReset(accountID, requestID, offerID string) func(context.Context) (accounting.PlanResetResult, error)
	// PrepareAgentSessions captures an agent program account; the returned
	// operation lists the sessions that the agent keeps for this workspace,
	// newest first. It starts the agent program, so it runs off the owner.
	PrepareAgentSessions(accountID string) func(context.Context) ([]session.AgentSession, error)
}
