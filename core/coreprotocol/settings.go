package coreprotocol

import (
	"errors"
	"fmt"
	"maps"
	"slices"

	"crude/agent/provider"
	"crude/internal/network"
	"crude/types/accounting"
	captypes "crude/types/capability"
	"crude/types/jsondoc"
	"crude/types/setting"
)

const (
	SettingsFetch                = "settings.fetch"
	SessionSettingsRead          = "settings.session.read"
	SessionSettingsSave          = "settings.session.save"
	SessionSettingsReset         = "settings.session.reset"
	SessionMultiAgentToggle      = "settings.session.toggle_multi_agent"
	SessionCapabilityToggle      = "settings.session.toggle_capability"
	AccountChange                = "settings.account.change"
	AccountModels                = "settings.account.models"
	AccountPlanUsage             = "settings.account.plan_usage"
	AccountPlanReset             = "settings.account.plan_reset"
	ProxyCheck                   = "settings.network.proxy_check"
	AccountRedeemSignIn          = "settings.account.redeem_sign_in"
	AccountAgentSessions         = "settings.account.agent_sessions"
	CapabilityRuntime            = "settings.capability.runtime"
	CapabilitySnapshot           = "settings.capability.snapshot"
	CapabilityAction             = "settings.capability.action"
	CapabilityAcquisitionPreview = "settings.capability.acquisition_preview"
	SkillInput                   = "settings.capability.skill_input"
)

// SessionSettingsDTO explicitly carries the session-only fields omitted by Settings JSON.
// Value is a redacted projection, never an account credential container.
type SessionSettingsDTO struct {
	Value      setting.Settings            `json:"value"`
	MainAgent  string                      `json:"main_agent"`
	Overrides  map[string]setting.Category `json:"overrides"`
	MultiAgent *bool                       `json:"multi_agent"`
	// CodeIntelligence is the session's agent code-intelligence override;
	// null follows the workspace LSP switch.
	CodeIntelligence *bool `json:"code_intelligence"`
	// MemoryEnabled takes effect at the next session turn; null uses the default (on).
	MemoryEnabled *bool `json:"memory_enabled"`
	// MaxSubAgents caps the session's running children; null follows the
	// workspace setting.
	MaxSubAgents *int  `json:"max_sub_agents"`
	TurnLogs     *bool `json:"turn_logs"`
	// DisabledCapabilities is the session-wide skill/MCP gate.
	DisabledCapabilities []string `json:"disabled_capabilities,omitempty"`
}

type SessionSettingsResult struct {
	Revision  uint64                      `json:"revision"`
	Effective SessionSettingsDTO          `json:"effective"`
	Base      SessionSettingsDTO          `json:"base"`
	Overrides map[string]setting.Category `json:"overrides"`
}
type SessionSettingsRequest struct {
	SessionID string `json:"session_id"`
}
type SessionSettingsMutationRequest struct {
	Edits     []setting.Edit `json:"edits"`
	SessionID string         `json:"session_id"`
	// Capability turns one installed skill/MCP server on or off for the
	// session and all its agents (SessionCapabilityToggle only).
	Capability *SessionCapabilityChange `json:"capability,omitempty"`
}

type SessionCapabilityChange struct {
	ID      string `json:"id"`
	Enabled bool   `json:"enabled"`
}

// Secret updates are write-only. Keep must be explicit; an empty Value means
// clear, never an implicit instruction to restore a server credential.
type SecretString struct {
	Keep  bool    `json:"keep"`
	Value *string `json:"value,omitempty"`
}
type SecretStrings struct {
	Keep bool `json:"keep"`
	// Value replaces the list when it has entries; empty means clear.
	Value []string `json:"value,omitempty"`
}

// SecretMap updates a write-only map whose names are public and whose values
// the core never sends. Keep retains the whole stored map. Otherwise the
// result holds the stored entries named in KeepKeys plus every entry in Value,
// so a shell can keep, replace, add and remove single entries without
// receiving a stored value. An empty update clears the map.
type SecretMap struct {
	Keep     bool              `json:"keep"`
	KeepKeys []string          `json:"keep_keys,omitempty"`
	Value    map[string]string `json:"value,omitempty"`
}

// Resolve applies the update to the stored map. A kept name that is no longer
// stored fails closed: its value was never sent, so it cannot be restored.
func (u SecretMap) Resolve(stored map[string]string) (map[string]string, error) {
	if u.Keep {
		if len(u.KeepKeys) != 0 || len(u.Value) != 0 {
			return nil, errors.New("keep and replacement are mutually exclusive")
		}
		return maps.Clone(stored), nil
	}
	out := make(map[string]string, len(u.KeepKeys)+len(u.Value))
	for _, key := range u.KeepKeys {
		value, ok := stored[key]
		if !ok {
			return nil, fmt.Errorf("%s is no longer stored. Enter its value again", key)
		}
		out[key] = value
	}
	for key, value := range u.Value {
		if _, kept := out[key]; kept {
			return nil, fmt.Errorf("%s cannot be kept and replaced at once", key)
		}
		out[key] = value
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

type SecretOAuth struct {
	Keep  bool                       `json:"keep"`
	Value *provider.OAuthCredentials `json:"value,omitempty"`
}
type SecretObject struct {
	Keep  bool            `json:"keep"`
	Value *jsondoc.Object `json:"value,omitempty"`
}

// Update exposes each secret update to one generic resolution rule.
func (u SecretString) Update() (bool, *string) { return u.Keep, u.Value }
func (u SecretStrings) Update() (bool, *[]string) {
	if len(u.Value) == 0 {
		return u.Keep, nil
	}
	return u.Keep, &u.Value
}
func (u SecretOAuth) Update() (bool, *provider.OAuthCredentials) { return u.Keep, u.Value }
func (u SecretObject) Update() (bool, *jsondoc.Object)           { return u.Keep, u.Value }

type AccountView struct {
	ModelTiers    provider.TierRoster `json:"model_tiers,omitempty"`
	ID            string              `json:"id"`
	ProviderID    string              `json:"provider_id"`
	Label         string              `json:"label"`
	Revision      string              `json:"revision"`
	Connection    provider.Template   `json:"connection"`
	APIKeyPresent bool                `json:"api_key_present"`
	OAuthPresent  bool                `json:"oauth_present"`
	// HeaderNames lists the stored extra headers; their values stay in the core.
	HeaderNames      []string `json:"header_names,omitempty"`
	ExtraBodyPresent bool     `json:"extra_body_present"`
}
type AccountDraft struct {
	ID         string            `json:"id"`
	ProviderID string            `json:"provider_id"`
	Label      string            `json:"label"`
	Connection provider.Template `json:"connection"`
	Endpoint   SecretString      `json:"endpoint"`
	APIKey     SecretString      `json:"api_key"`
	OAuth      SecretOAuth       `json:"oauth"`
	Headers    SecretMap         `json:"headers"`
	ExtraBody  SecretObject      `json:"extra_body"`
}
type AccountChangeRequest struct {
	ForgetCompaction bool          `json:"forget_compaction,omitempty"`
	ID               string        `json:"id"`
	After            *AccountDraft `json:"after"`
	BeforeRevision   string        `json:"before_revision,omitempty"`
	RemovalPreview   string        `json:"removal_preview,omitempty"`
}
type AccountModelsRequest struct {
	AccountID string        `json:"account_id"`
	Draft     *AccountDraft `json:"draft,omitempty"`
	// Nil lists models. An empty string lists providers; an exact model
	// requests only that model's endpoint directory.
	OpenRouterModel *string `json:"openrouter_model,omitempty"`
}
type AccountModelsResult struct {
	Models    []setting.ModelEntry          `json:"models"`
	Directory *provider.OpenRouterDirectory `json:"directory,omitempty"`
}

// AccountAgentSessionsRequest lists the sessions that the agent program of a
// saved ACP account keeps for the workspace folder.
type AccountAgentSessionsRequest struct {
	AccountID string `json:"account_id"`
}

// AgentSessionView is one session in an agent program's own history.
type AgentSessionView struct {
	ID    string `json:"id"`
	Title string `json:"title,omitempty"`
	// UpdatedAt is the agent's last change, in Unix milliseconds; 0 when the
	// agent does not say.
	UpdatedAt int64 `json:"updated_at,omitempty"`
	// CrudeSession is the saved Crude session that already holds this
	// session; empty when none does.
	CrudeSession string `json:"crude_session,omitempty"`
}

// AccountAgentSessionsResult lists agent sessions, newest first.
type AccountAgentSessionsResult struct {
	Sessions []AgentSessionView `json:"sessions"`
}

// AccountSignInRequest finishes a browser sign-in in the core, over the
// workspace's network route. The code works once.
type AccountSignInRequest struct {
	Code        string `json:"code"`
	RedirectURI string `json:"redirect_uri"`
	Verifier    string `json:"verifier"`
}

// AccountSignInResult holds the tokens of a finished sign-in for the draft of
// the account in the shell that started it.
type AccountSignInResult struct {
	OAuth provider.OAuthCredentials `json:"oauth"`
}

// ProxyCheckRequest tries a proxy choice that need not be saved. No Proxy
// tries the application's.
type ProxyCheckRequest struct {
	Scope setting.Scope  `json:"scope"`
	Proxy *network.Proxy `json:"proxy,omitempty"`
}

// ProxyCheckResult says which server answered, and through which proxy.
type ProxyCheckResult struct {
	Host         string `json:"host"`
	Proxy        string `json:"proxy,omitempty"`
	Milliseconds int64  `json:"milliseconds"`
}

// AccountPlanUsageRequest reads a saved subscription account's plan usage.
type AccountPlanUsageRequest struct {
	AccountID string              `json:"account_id"`
	Read      accounting.PlanRead `json:"read"`
}

// AccountPlanUsageResult contains the current usage and limits of a subscription.
type AccountPlanUsageResult struct {
	Usage accounting.PlanUsage `json:"usage"`
}

// AccountPlanResetRequest redeems one usage reset. RequestID is the
// idempotency key the provider uses, so a repeated request spends nothing.
type AccountPlanResetRequest struct {
	AccountID string `json:"account_id"`
	RequestID string `json:"request_id"`
	OfferID   string `json:"offer_id,omitempty"`
}

// AccountPlanResetResult contains the provider response to a usage reset.
type AccountPlanResetResult struct {
	Result accounting.PlanResetResult `json:"result"`
}
type SettingsFetchResult struct {
	ErrandPolicy             setting.ErrandPolicy             `json:"errand_policy"`
	Entry                    setting.Entry                    `json:"entry"`
	CompactionChecks         []provider.CompactionObservation `json:"compaction_checks,omitempty"`
	ApplicationRevision      string                           `json:"application_revision"`
	WorkspaceRevision        string                           `json:"workspace_revision"`
	CapabilitiesRevision     string                           `json:"capabilities_revision"`
	Application              setting.App                      `json:"application"`
	Effective                setting.App                      `json:"effective"`
	Overrides                setting.WorkspaceOverrides       `json:"overrides"`
	Accounts                 map[string]AccountView           `json:"accounts"`
	ProxyCredentialsPresent  bool                             `json:"proxy_credentials_present"`
	ConnectionSecretsPresent map[string]bool                  `json:"connection_secrets_present"`
	// Presence belongs to the layer it describes. An override can clear or set
	// a field without changing the application registration of the same ID.
	ApplicationConnectionSecretFields map[string]ConnectionSecretPresence `json:"application_connection_secret_fields,omitempty"`
	ConnectionSecretFields            map[string]ConnectionSecretPresence `json:"connection_secret_fields,omitempty"` // effective
	// Both inventories are detected on the core host. A local attachment may
	// supply a different search environment for the new terminal's executable.
	TerminalShells []setting.TerminalShell `json:"terminal_shells,omitempty"`
	AgentShells    []setting.TerminalShell `json:"agent_shells,omitempty"`
}

// ConnectionSecretPresence describes each redacted connection field: whether
// it is stored, and for keyed maps the stored names, whose values stay in the
// core.
type ConnectionSecretPresence struct {
	Args             bool     `json:"args,omitempty"`
	EnvironmentNames []string `json:"environment_names,omitempty"`
	HeaderNames      []string `json:"header_names,omitempty"`
	SecretRefNames   []string `json:"secret_ref_names,omitempty"`
	CredentialRef    bool     `json:"credential_ref,omitempty"`
}

// Stored reports whether any field of the connection holds a stored secret.
func (p ConnectionSecretPresence) Stored() bool {
	return p.Args || p.CredentialRef || len(p.EnvironmentNames)+len(p.HeaderNames)+len(p.SecretRefNames) != 0
}

// SecretNames lists the names of a stored map in a stable order.
func SecretNames[V any](stored map[string]V) []string {
	if len(stored) == 0 {
		return nil
	}
	return slices.Sorted(maps.Keys(stored))
}

type CapabilityActionRequest struct {
	Action            captypes.Action         `json:"action"`
	ConnectionSecrets ConnectionSecretUpdates `json:"connection_secrets"`
	SourceLocation    SecretString            `json:"source_location"`
}
type ConnectionSecretUpdates struct {
	Endpoint      SecretString  `json:"endpoint"`
	Args          SecretStrings `json:"args"`
	Environment   SecretMap     `json:"environment"`
	Headers       SecretMap     `json:"headers"`
	SecretRefs    SecretMap     `json:"secret_refs"`
	CredentialRef SecretString  `json:"credential_ref"`
}

// CapabilityRuntimeRequest names the observation that the shell already has.
// A shell looks every few seconds, and on mobile data an unchanged answer must
// cost almost nothing.
type CapabilityRuntimeRequest struct {
	Known string `json:"known,omitempty"`
}

type CapabilityResult struct {
	// Digest names a runtime observation. Unchanged says that it is the known
	// one, and leaves the rest out.
	Digest    string `json:"digest,omitempty"`
	Unchanged bool   `json:"unchanged,omitempty"`

	Revision string            `json:"revision"`
	Snapshot captypes.Snapshot `json:"snapshot"`
	Entries  []captypes.Entry  `json:"entries,omitempty"`
	Content  string            `json:"content,omitempty"`
	// ConnectionSecretFields describes Snapshot.Settings, never an independent settings read.
	ConnectionSecretFields map[string]ConnectionSecretPresence `json:"connection_secret_fields,omitempty"`
}
type CapabilityPreviewResult struct {
	Preview captypes.AcquisitionPreview `json:"preview"`
}
type SkillInputRequest struct {
	AgentID   string `json:"agent_id"`
	ID        string `json:"id"`
	Arguments string `json:"arguments"`
}
type SkillInputResult struct {
	Input provider.UserInput `json:"input"`
}
