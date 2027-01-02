package session

import (
	"crude/agent/provider"
	"crude/agent/sessiondb"
	captypes "crude/types/capability"
	"crude/types/setting"
	"fmt"
	"strings"
)

const (
	CategoryDefault    = "default"
	CategoryResearcher = "researcher"
	CategoryCrafter    = "crafter"
	CategoryErrand     = setting.ErrandRoleID
	CategoryMemory     = "memory"
)

// Live-inheritance markers used on a session category to point it at a
// configuration source rather than storing a copied value.
const (
	// InheritMain follows this session's main agent live.
	InheritMain = setting.AgentInheritMain
	// InheritWorkspace follows the workspace baseline's main agent live.
	InheritWorkspace = "workspace"
)

type CategoryConfig struct {
	Enabled        *bool  `json:"enabled,omitempty"`
	AccountID      string `json:"account_id,omitempty"`
	Model          string `json:"model,omitempty"`
	ThinkingEffort string `json:"thinking_effort,omitempty"`
	// Inherit is the session-level live-inheritance marker: "main" follows
	// this session's main agent, "workspace" follows the workspace's main
	// agent. A category carrying a marker stores no provider/model values;
	// resolution follows the marker at read time. Empty means explicit.
	Inherit      string            `json:"inherit,omitempty"`
	Policy       string            `json:"policy,omitempty"`
	Description  string            `json:"description,omitempty"`
	Instructions string            `json:"instructions,omitempty"`
	AllowedTools []string          `json:"allowed_tools,omitempty"`
	DeniedTools  []string          `json:"denied_tools,omitempty"`
	SkillModes   map[string]string `json:"skill_modes,omitempty"`

	ModelContextWindow int     `json:"model_context_window,omitempty"`
	ModelInputPrice    float64 `json:"model_input_price,omitempty"`
	ModelOutputPrice   float64 `json:"model_output_price,omitempty"`
	ModelCachePrice    float64 `json:"model_cache_price,omitempty"`
	// Modalities lists accepted input types beyond text (image, pdf,
	// video, audio).
	ModelModalities    []string `json:"model_modalities"`
	ModelSupportsTools bool     `json:"model_supports_tools,omitempty"`
	ModelMaxOutput     int      `json:"model_max_output,omitempty"`
	// Sampling overrides; nil leaves the backend default in effect.
	ModelTemperature         *float64 `json:"model_temperature,omitempty"`
	ModelTopP                *float64 `json:"model_top_p,omitempty"`
	ContextCompactionPercent *int     `json:"context_compaction_percent,omitempty"`
	ContextRetentionTokens   *int     `json:"context_retention_tokens,omitempty"`
	// ServiceTier is the role's processing tier; empty uses the account's.
	ServiceTier string `json:"service_tier,omitempty"`
}

type ProfileConfig struct {
	Categories map[string]CategoryConfig `json:"categories,omitempty"`
	MultiAgent *bool                     `json:"multi_agent,omitempty"`
	TurnLogs   *bool                     `json:"turn_logs,omitempty"`
}

type AgentsConfig struct {
	Enabled       bool                            `json:"enabled,omitempty"`
	ActiveProfile string                          `json:"active_profile,omitempty"`
	MaxConcurrent int                             `json:"max_concurrent,omitempty"`
	Profiles      map[string]ProfileConfig        `json:"profiles,omitempty"`
	AgentProfiles map[string]setting.AgentProfile `json:"agent_profiles,omitempty"`
	// Shell is the agent command shell; empty is Auto.
	Shell string `json:"shell,omitempty"`
	// MaxWaitMinutes bounds one agent wait; zero is Auto.
	MaxWaitMinutes int `json:"max_wait_minutes,omitempty"`
	// WorkMessages is setting.Agents.WorkMessages; empty is Auto.
	WorkMessages        string `json:"work_messages,omitempty"`
	ErrandQuiet         *bool  `json:"errand_quiet,omitempty"`
	ErrandProjectOffers *bool  `json:"errand_project_offers,omitempty"`
	// Suggestions is the connection for Errand's editor suggestions.
	Suggestions setting.Suggestion `json:"suggestions"`
	// Compaction applies to every agent without a choice of its own.
	Compaction setting.Compaction `json:"compaction,omitzero"`
}

// DefaultAgentsConfig returns the built-in agent scaffolding. No category
// ships a model: the user configures the main agent (and any role that should
// not inherit it) explicitly. Roles without a model inherit the main agent's
// configuration at read time.
func DefaultAgentsConfig() AgentsConfig {
	t := true
	roles := setting.DefaultAgentRoleCategories()
	delete(roles, CategoryDefault)
	delete(roles, CategoryMemory)
	categories := make(map[string]CategoryConfig, len(roles))
	for name, role := range roles {
		categories[name] = catSettingsToConfig(role)
	}
	return AgentsConfig{
		Enabled:       true,
		ActiveProfile: "default",
		MaxConcurrent: 4,
		Profiles: map[string]ProfileConfig{
			"default": {
				MultiAgent: &t,
				TurnLogs:   &t,
				Categories: categories,
			},
		},
		// Named agents are user-created; none ship with a clean install.
		AgentProfiles: map[string]setting.AgentProfile{},
	}
}

type Config struct {
	SelectedAgent        string // session-only root agent choice; never a workspace default
	selectedMainOverride *sessiondb.AgentSettingOverride
	Accounts             map[string]provider.Account
	AccountManager       *provider.AccountManager
	TurnLogsEnabled      bool
	Agents               AgentsConfig
	Memory               setting.Memory
	Capabilities         captypes.Settings
	Safety               setting.Safety
	// Voice is the person's voice choices, for the voice tools.
	Voice setting.Voice

	// workspaceMain is a copy of the workspace baseline's main-agent
	// category. Categories carrying Inherit="workspace" resolve through it
	// at read time so they follow the live workspace main agent. It is
	// populated by configWithSessionOverrides and carried through copyConfig;
	// nil disables workspace-marker resolution (the marker is ignored).
	workspaceMain *CategoryConfig
	persistentFor string
}

// providerForCategory clones all transport behavior from the selected account's
// authoritative connection, then binds that exact account's credentials.
func (c *Config) providerForCategory(category CategoryConfig) (*provider.Provider, error) {
	account, err := c.resolveAccount(category.AccountID)
	if err != nil {
		return nil, err
	}
	return c.providerForAccount(account, category)
}

func (c *Config) providerForAccount(account provider.Account, category CategoryConfig) (*provider.Provider, error) {
	template := provider.CloneTemplate(account.Connection)
	p := &provider.Provider{ID: account.ProviderID, Name: template.Name}
	if err := template.Apply(p); err != nil {
		return nil, fmt.Errorf("account %q connection: %w", account.ID, err)
	}
	p.Model = category.Model
	p.SetCompactionDefault(c.Agents.Compaction.Writer)
	p.SetInputModalities(category.ModelModalities)
	p.SetContextWindow(category.ModelContextWindow)
	p.SetThinkingEffort(category.ThinkingEffort)
	p.SetSampling(category.ModelTemperature, category.ModelTopP)
	if err := c.bindAccount(p, category.AccountID); err != nil {
		return nil, err
	}
	p.SetServiceTier(category.ServiceTier)
	p.SetConfiguredPrice(provider.ModelPrice{InputPricePerToken: category.ModelInputPrice, OutputPricePerToken: category.ModelOutputPrice, InputCachedPricePerToken: category.ModelCachePrice})
	return p, nil
}

func (c *Config) IsMultiAgentEnabled() bool {
	prof, _ := activeProfileCfg(c)
	if prof.MultiAgent != nil {
		return *prof.MultiAgent
	}
	return c.Agents.Enabled
}

// EnsureAgentsDefaults restores product defaults that JSON omitempty cannot
// represent. A missing multi-agent flag is on (DefaultAgentsConfig), not the
// bool zero value that made refactored configs silently disable sub-agents.
func EnsureAgentsDefaults(a *AgentsConfig) {
	if a == nil {
		return
	}
	def := DefaultAgentsConfig()
	if a.ActiveProfile == "" {
		a.ActiveProfile = def.ActiveProfile
	}
	if a.MaxConcurrent == 0 {
		a.MaxConcurrent = def.MaxConcurrent
	}
	if a.Profiles == nil {
		a.Profiles = make(map[string]ProfileConfig)
	}
	prof := a.Profiles[a.ActiveProfile]
	if prof.MultiAgent == nil {
		enabled := true
		prof.MultiAgent = &enabled
		a.Profiles[a.ActiveProfile] = prof
	}
	if !a.Enabled {
		a.Enabled = *prof.MultiAgent
	}
}

func applySessionMultiAgent(cfg *Config, enabled bool) {
	if cfg == nil {
		return
	}
	cfg.Agents.Enabled = enabled
	prof, name := activeProfileCfg(cfg)
	if cfg.Agents.Profiles == nil {
		cfg.Agents.Profiles = make(map[string]ProfileConfig)
	}
	value := enabled
	prof.MultiAgent = &value
	cfg.Agents.Profiles[name] = prof
}

func cloneBoolPtr(src *bool) *bool {
	if src == nil {
		return nil
	}
	value := *src
	return &value
}

// rootInferenceCategory keeps Persistent out of inherited child, verifier,
// compaction and background role settings. Recheck the resolved route after
// every account/model change, including live inheritance changes.
func (c *Config) rootInferenceCategory() CategoryConfig {
	cat := c.ActiveDefaultCategory()
	if c.rootPersistent(cat) {
		// Only ChatGPT has a separate wire effort. Other model APIs keep the
		// ordinary effort and receive Crude's continuation guidance alone.
		if account, ok := c.account(cat.AccountID); ok && provider.IsCodexAccount(account) {
			cat.ThinkingEffort = provider.PersistentEffort
		}
	}
	return cat
}

// rootPersistent checks the saved choice against the resolved request route.
// A different role, account or model must never inherit this instruction.
func (c *Config) rootPersistent(cat CategoryConfig) bool {
	key := c.persistentFor
	if c.SelectedAgent != "" {
		if c.selectedMainOverride == nil {
			return false
		}
		key = c.selectedMainOverride.PersistentFor
	}
	return key != "" && key == provider.PersistentRoute(cat.AccountID, cat.Model)
}

// ActiveDefaultCategory resolves the main agent ("default") category.
// No provider or account is inferred when the category is absent.
func (c *Config) ActiveDefaultCategory() CategoryConfig {
	prof, _ := activeProfileCfg(c)
	if c.SelectedAgent != "" {
		if selected, err := c.selectedMainCategory(prof); err == nil {
			c.resolveCategoryDefaults(&selected)
			return selected
		}
	}
	cat := prof.Categories[CategoryDefault]
	if cat.Inherit == InheritWorkspace && c.workspaceMain != nil {
		resolved := *c.workspaceMain
		if cat.AccountID != "" {
			resolved.AccountID = cat.AccountID
		}
		if cat.ServiceTier != "" {
			resolved.ServiceTier = cat.ServiceTier
		}
		resolved = mergeCategoryConfig(resolved, inheritedRoleChoices(cat))
		c.resolveCategoryDefaults(&resolved)
		return resolved
	}
	c.resolveCategoryDefaults(&cat)
	return cat
}

// Connection inheritance and explicit local choices are independent. Never
// discard a user's compaction percent or retention just because a model follows its parent.
func inheritedRoleChoices(cat CategoryConfig) CategoryConfig {
	return CategoryConfig{ContextCompactionPercent: cat.ContextCompactionPercent, ContextRetentionTokens: cat.ContextRetentionTokens, AllowedTools: cat.AllowedTools, DeniedTools: cat.DeniedTools, SkillModes: cat.SkillModes}
}

// selectedMainCategory derives the selected root from its live role/profile,
// then overlays only explicit session edits. The original workspace Main Agent
// remains the inheritance source; resolving through GetCategoryConfig here
// would recurse when a role inherits the selected main.
func (c *Config) selectedMainCategory(prof ProfileConfig) (CategoryConfig, error) {
	main := prof.Categories[CategoryDefault]
	if main.Inherit == InheritWorkspace && c.workspaceMain != nil {
		override := main
		main = mergeCategoryConfig(*c.workspaceMain, inheritedRoleChoices(override))
		if override.AccountID != "" {
			main.AccountID = override.AccountID
		}
		if override.ServiceTier != "" {
			main.ServiceTier = override.ServiceTier
		}
	}
	id := c.SelectedAgent
	role := strings.TrimPrefix(id, "profile/")
	var named *setting.AgentProfile
	if role != id {
		profile, exists := c.Agents.AgentProfiles[role]
		if !exists {
			return CategoryConfig{}, fmt.Errorf("selected agent %q was removed", role)
		}
		if profile.Enabled != nil && !*profile.Enabled {
			return CategoryConfig{}, fmt.Errorf("selected agent %q is disabled", role)
		}
		named = &profile
		role = profile.Category
	}
	if role != CategoryResearcher && role != CategoryCrafter && role != CategoryErrand {
		return CategoryConfig{}, fmt.Errorf("unknown root agent role %q", role)
	}
	selected, exists := prof.Categories[role]
	if !exists {
		return CategoryConfig{}, fmt.Errorf("selected agent role %q is unavailable", role)
	}
	if selected.Enabled != nil && !*selected.Enabled {
		return CategoryConfig{}, fmt.Errorf("selected agent role %q is disabled", role)
	}
	roleConfig := selected
	if selected.Inherit == InheritMain {
		selected = main
	} else if selected.Inherit == InheritWorkspace && c.workspaceMain != nil {
		selected = *c.workspaceMain
	}
	if roleConfig.Inherit == InheritMain || (roleConfig.Inherit == InheritWorkspace && c.workspaceMain != nil) {
		selected = mergeCategoryConfig(selected, inheritedRoleChoices(roleConfig))
		if roleConfig.AccountID != "" {
			selected.AccountID = roleConfig.AccountID
		}
		if roleConfig.ServiceTier != "" {
			selected.ServiceTier = roleConfig.ServiceTier
		}
	}
	if selected.AccountID == "" {
		selected.AccountID = main.AccountID
	}
	if selected.Model == "" {
		selected.Model = main.Model
	}
	if selected.ThinkingEffort == "" {
		selected.ThinkingEffort = main.ThinkingEffort
	}
	if named != nil {
		if named.AccountID != "" {
			selected.AccountID = named.AccountID
		}
		if named.Model != "" {
			if named.Model != selected.Model {
				selected.ModelContextWindow = 0
				selected.ModelInputPrice, selected.ModelOutputPrice, selected.ModelCachePrice = 0, 0, 0
				selected.ModelModalities = nil
				selected.ModelTemperature, selected.ModelTopP = nil, nil
			}
			selected.Model = named.Model
		}
		if named.ThinkingEffort != "" {
			selected.ThinkingEffort = named.ThinkingEffort
		}
		if named.ServiceTier != "" {
			selected.ServiceTier = named.ServiceTier
		}
		if named.ModelContextWindow > 0 {
			selected.ModelContextWindow = named.ModelContextWindow
		}
		if named.ModelMaxOutput > 0 {
			selected.ModelMaxOutput = named.ModelMaxOutput
		}
		if named.ModelModalities != nil {
			selected.ModelModalities = append([]string{}, named.ModelModalities...)
		}
		if named.ModelTemperature != nil {
			selected.ModelTemperature = cloneFloatPtr(named.ModelTemperature)
		}
		if named.ModelTopP != nil {
			selected.ModelTopP = cloneFloatPtr(named.ModelTopP)
		}
		if named.ContextCompactionPercent != nil {
			selected.ContextCompactionPercent = cloneIntPtr(named.ContextCompactionPercent)
		}
		if named.ContextRetentionTokens != nil {
			selected.ContextRetentionTokens = cloneIntPtr(named.ContextRetentionTokens)
		}
		selected.Instructions = strings.TrimSpace(strings.Join([]string{selected.Instructions, named.Instructions}, "\n\n"))
		selected.DeniedTools = append(append([]string(nil), selected.DeniedTools...), named.DeniedTools...)
		selected = mergeCategoryConfig(selected, CategoryConfig{SkillModes: named.SkillModes})
		if len(named.AllowedTools) > 0 {
			selected.AllowedTools = append([]string(nil), named.AllowedTools...)
		}
	}
	if over := c.selectedMainOverride; over != nil {
		selected = mergeCategoryConfig(selected, CategoryConfig{AllowedTools: over.AllowedTools, DeniedTools: over.DeniedTools, SkillModes: over.SkillModes})
		if over.AccountID != "" && over.AccountID != selected.AccountID || over.Model != "" && over.Model != selected.Model {
			selected.ModelContextWindow, selected.ModelMaxOutput = 0, 0
			selected.ModelInputPrice, selected.ModelOutputPrice, selected.ModelCachePrice = 0, 0, 0
			selected.ModelModalities, selected.ModelTemperature, selected.ModelTopP = nil, nil, nil
		}
		if over.AccountID != "" {
			selected.AccountID = over.AccountID
		}
		if over.Model != "" {
			selected.Model = over.Model
		}
		if over.ThinkingEffort != "" {
			selected.ThinkingEffort = over.ThinkingEffort
		}
		if over.ContextCompactionPercent != nil {
			selected.ContextCompactionPercent = cloneIntPtr(over.ContextCompactionPercent)
		}
		if over.ContextRetentionTokens != nil {
			selected.ContextRetentionTokens = cloneIntPtr(over.ContextRetentionTokens)
		}
		if over.ServiceTier != "" {
			selected.ServiceTier = over.ServiceTier
		}
	}
	return selected, nil
}

func (c *Config) ValidateSelectedAgent() error {
	if c.SelectedAgent == "" {
		main := c.ActiveDefaultCategory()
		if main.Enabled != nil && !*main.Enabled {
			return fmt.Errorf("main agent is disabled")
		}
		return nil
	}
	prof, _ := activeProfileCfg(c)
	_, err := c.selectedMainCategory(prof)
	return err
}

// CategoryConfig resolves Memory Agent through MemoryCategory and ordinary
// roles through their live main-agent inheritance:
//
//	role with stored manual values    → those values
//	role marked Inherit="main"        → this session's main agent
//	role marked Inherit="workspace"   → the workspace main agent
//	role absent from the profile      → this session's main agent
//	role present but no account/model/thinking → its own values, with empty
//	  fields inherited from the main agent
//
// Editing the source therefore propagates to every role that inherits it.
func (c *Config) CategoryConfig(category string) CategoryConfig {
	if category == CategoryMemory {
		return c.MemoryCategory()
	}
	if category == "" || category == CategoryDefault {
		return c.ActiveDefaultCategory()
	}
	prof, _ := activeProfileCfg(c)
	if cat, ok := prof.Categories[category]; ok {
		switch {
		case cat.Inherit == InheritWorkspace && c.workspaceMain != nil:
			resolved := *c.workspaceMain
			resolved.AccountID, resolved.Model = setting.InheritRoleModel(cat.AccountID, "", resolved.AccountID, resolved.Model)
			if cat.ServiceTier != "" {
				resolved.ServiceTier = cat.ServiceTier
			}
			c.resolveCategoryDefaults(&resolved)
			resolved = mergeCategoryConfig(resolved, inheritedRoleChoices(cat))
			return resolved
		case cat.Inherit == InheritMain:
			main := c.ActiveDefaultCategory()
			main.AccountID, main.Model = setting.InheritRoleModel(cat.AccountID, "", main.AccountID, main.Model)
			if cat.ServiceTier != "" {
				main.ServiceTier = cat.ServiceTier
			}
			main = mergeCategoryConfig(main, inheritedRoleChoices(cat))
			return main
		}
		inheritsAccount := cat.AccountID == ""
		c.resolveCategoryDefaults(&cat)
		if cat.Model == "" {
			if account, model := c.codexRoleModel(category, cat.AccountID); model != "" {
				cat.AccountID, cat.Model = account, model
			}
		}
		// Models and thinking remain role-owned; only absent values inherit.
		if cat.Model == "" || inheritsAccount || cat.ThinkingEffort == "" {
			main := c.ActiveDefaultCategory()
			cat.AccountID, cat.Model = setting.InheritRoleModel(cat.AccountID, cat.Model, main.AccountID, main.Model)
			if cat.ThinkingEffort == "" {
				cat.ThinkingEffort = main.ThinkingEffort
			}
			c.resolveCategoryDefaults(&cat)
		}
		return cat
	}
	main := c.ActiveDefaultCategory()
	if account, model := c.codexRoleModel(category, ""); model != "" {
		main.AccountID, main.Model = account, model
	}
	return main
}

// codexRoleModel is the ChatGPT account default of a background role
// (setting.CodexRoleModel) on accountID, or on the main agent's account when
// the role has no account of its own. The model is empty otherwise.
func (c *Config) codexRoleModel(role, accountID string) (string, string) {
	switch role {
	case CategoryErrand, CategoryMemory, setting.AutoReviewRoleID:
	default:
		return "", ""
	}
	if accountID == "" {
		accountID = c.ActiveDefaultCategory().AccountID
	}
	account, ok := c.account(accountID)
	if !ok {
		return "", ""
	}
	return accountID, setting.CodexRoleModel(role, account)
}

// MemoryCategory resolves the no-tools memory job. Its own settings and
// explicit session overrides win over the effective Errand connection.
func (c *Config) MemoryCategory() CategoryConfig {
	memory := catSettingsToConfig(c.Memory.MemoryCategory)
	defaults := c.CategoryConfig(CategoryErrand)
	profile, _ := activeProfileCfg(c)
	if override, exists := profile.Categories[CategoryMemory]; exists {
		memory = mergeCategoryConfig(memory, override)
		switch {
		case override.Inherit == InheritWorkspace && c.workspaceMain != nil:
			memory.AccountID, memory.Model = setting.InheritRoleModel(override.AccountID, "", c.workspaceMain.AccountID, c.workspaceMain.Model)
		case override.Inherit == InheritMain:
			main := c.ActiveDefaultCategory()
			memory.AccountID, memory.Model = setting.InheritRoleModel(override.AccountID, "", main.AccountID, main.Model)
		}
	}
	memory.AccountID, memory.Model = setting.InheritAgentModel(memory.AccountID, memory.Model, defaults.AccountID, defaults.Model)
	if memory.Model == "" {
		_, memory.Model = c.codexRoleModel(CategoryMemory, memory.AccountID)
	}
	c.resolveCategoryDefaults(&memory)
	return memory
}

// permissionReviewSettingsLocked is a request projection, not a saved settings
// value. Only the model binding is inherited; consent and policy stay local
// to Auto Review and never flow from the Errand role.
func (s *Session) permissionReviewSettingsLocked() setting.AutoPermission {
	return s.reviewSettingsLocked(s.ReviewOverride())
}

func (s *Session) reviewSettingsLocked(override string) setting.AutoPermission {
	if s.cfg == nil {
		return setting.AutoPermission{}
	}
	settings := s.cfg.Safety.AutoPermission.Normalized()
	if override != "" {
		settings.Enabled = override
	}
	if settings.Enabled == "on" && s.workspaceCfg != nil {
		// Use the human-owned workspace binding, not a session override
		// or the Main Agent that Errand itself might use for ordinary work.
		profile, _ := activeProfileCfg(s.workspaceCfg)
		errand := profile.Categories[CategoryErrand]
		if settings.Model == "" {
			// A ChatGPT account has a model made for approval review.
			account := settings.AccountID
			if account == "" {
				account = errand.AccountID
			}
			if account, model := s.workspaceCfg.codexRoleModel(setting.AutoReviewRoleID, account); model != "" {
				settings.AccountID, settings.Model = account, model
			}
		}
		settings.AccountID, settings.Model = setting.InheritAgentModel(settings.AccountID, settings.Model, errand.AccountID, errand.Model)
	}
	return settings
}

func (c *Config) resolveCategoryDefaults(cat *CategoryConfig) {
	// Inheritance and explicit Auto are distinct until the run resolves them.
	if cat.ContextCompactionPercent != nil && *cat.ContextCompactionPercent != setting.AutomaticCompaction {
		value := min(100, max(0, *cat.ContextCompactionPercent))
		cat.ContextCompactionPercent = &value
	}
	if cat.ContextRetentionTokens != nil {
		value := min(setting.MaxContextRetentionTokens, max(setting.MinContextRetentionTokens, *cat.ContextRetentionTokens))
		cat.ContextRetentionTokens = &value
	}
}

func activeProfileCfg(cfg *Config) (ProfileConfig, string) {
	ap := cfg.Agents.ActiveProfile
	if ap == "" {
		ap = "default"
	}
	if p, ok := cfg.Agents.Profiles[ap]; ok {
		return p, ap
	}
	return ProfileConfig{}, ap
}

func catConfigToSettings(v CategoryConfig) setting.Category {
	return setting.Category{
		Enabled:      cloneBoolPtr(v.Enabled),
		Instructions: v.Instructions,
		AllowedTools: append([]string(nil), v.AllowedTools...), DeniedTools: append([]string(nil), v.DeniedTools...),
		SkillModes:               v.SkillModes,
		AccountID:                v.AccountID,
		Model:                    v.Model,
		ThinkingEffort:           v.ThinkingEffort,
		Inherit:                  v.Inherit,
		Policy:                   v.Policy,
		Description:              v.Description,
		ModelContextWindow:       v.ModelContextWindow,
		ModelInputPrice:          v.ModelInputPrice,
		ModelOutputPrice:         v.ModelOutputPrice,
		ModelCachePrice:          v.ModelCachePrice,
		ModelModalities:          v.ModelModalities,
		ModelSupportsTools:       v.ModelSupportsTools,
		ModelMaxOutput:           v.ModelMaxOutput,
		ModelTemperature:         v.ModelTemperature,
		ModelTopP:                v.ModelTopP,
		ContextCompactionPercent: cloneIntPtr(v.ContextCompactionPercent),
		ContextRetentionTokens:   cloneIntPtr(v.ContextRetentionTokens),
		ServiceTier:              v.ServiceTier,
	}
}

func catSettingsToConfig(v setting.Category) CategoryConfig {
	return CategoryConfig{
		Enabled:      cloneBoolPtr(v.Enabled),
		Instructions: v.Instructions,
		AllowedTools: append([]string(nil), v.AllowedTools...), DeniedTools: append([]string(nil), v.DeniedTools...),
		SkillModes:               v.SkillModes,
		AccountID:                v.AccountID,
		Model:                    v.Model,
		ThinkingEffort:           v.ThinkingEffort,
		Inherit:                  v.Inherit,
		Policy:                   v.Policy,
		Description:              v.Description,
		ModelContextWindow:       v.ModelContextWindow,
		ModelInputPrice:          v.ModelInputPrice,
		ModelOutputPrice:         v.ModelOutputPrice,
		ModelCachePrice:          v.ModelCachePrice,
		ModelModalities:          v.ModelModalities,
		ModelSupportsTools:       v.ModelSupportsTools,
		ModelMaxOutput:           v.ModelMaxOutput,
		ModelTemperature:         v.ModelTemperature,
		ModelTopP:                v.ModelTopP,
		ContextCompactionPercent: cloneIntPtr(v.ContextCompactionPercent),
		ContextRetentionTokens:   cloneIntPtr(v.ContextRetentionTokens),
		ServiceTier:              v.ServiceTier,
	}
}

// AgentDefaultsSettings exposes stored definitions, not resolved role selections.
// Only ConfigToSettings resolves inheritance for a running session.
func AgentDefaultsSettings(agents AgentsConfig) setting.Agents {
	cfg := copyConfig(&Config{Agents: agents})
	EnsureAgentsDefaults(&cfg.Agents)
	prof, name := activeProfileCfg(cfg)
	out := setting.Agents{
		ErrandQuiet: cfg.Agents.ErrandQuiet, ErrandProjectOffers: cfg.Agents.ErrandProjectOffers,
		ActiveProfile: name, Enabled: cfg.IsMultiAgentEnabled(), MaxConcurrent: cfg.Agents.MaxConcurrent,
		Categories: make(map[string]setting.Category), AgentProfiles: setting.CloneAgentProfiles(cfg.Agents.AgentProfiles), Shell: cfg.Agents.Shell, MaxWaitMinutes: cfg.Agents.MaxWaitMinutes, WorkMessages: cfg.Agents.WorkMessages, Suggestions: cfg.Agents.Suggestions, Compaction: cfg.Agents.Compaction.Clone()}
	for role, cat := range prof.Categories {
		out.Categories[role] = catConfigToSettings(cat)
	}
	return out
}

// CloneAgentsConfig isolates stored definitions from workspace/session mutations.
func CloneAgentsConfig(agents AgentsConfig) AgentsConfig {
	return copyConfig(&Config{Agents: agents}).Agents
}

func cloneIntPtr(src *int) *int {
	if src == nil {
		return nil
	}
	value := *src
	return &value
}

// ConfigToSettings projects the session config into the settings shape that the shell saves.
func ConfigToSettings(cfg *Config) setting.Settings {
	mainCat := cfg.ActiveDefaultCategory()
	mainProviderID := cfg.providerIDForAccount(mainCat.AccountID)
	var mainTemplate provider.Template
	resolved, connectionErr := cfg.connectionForAccountID(mainCat.AccountID)
	if connectionErr == nil {
		mainTemplate = resolved
	}

	activeProf, ap := activeProfileCfg(cfg)

	maEnabled := cfg.Agents.Enabled
	tlOn := cfg.TurnLogsEnabled
	if activeProf.MultiAgent != nil {
		maEnabled = *activeProf.MultiAgent
	}
	if activeProf.TurnLogs != nil {
		tlOn = *activeProf.TurnLogs
	}

	turnLogs := "on"
	if !tlOn {
		turnLogs = "off"
	}

	agentsSettings := setting.Agents{
		AgentProfiles: setting.CloneAgentProfiles(cfg.Agents.AgentProfiles),
		Enabled:       maEnabled,
		ActiveProfile: ap,
		MaxConcurrent: cfg.Agents.MaxConcurrent,
		Categories:    make(map[string]setting.Category),
		Shell:         cfg.Agents.Shell,
		// The wait bound is one value for every agent, like the shell.
		MaxWaitMinutes:      cfg.Agents.MaxWaitMinutes,
		WorkMessages:        cfg.Agents.WorkMessages,
		ErrandQuiet:         cloneBoolPtr(cfg.Agents.ErrandQuiet),
		ErrandProjectOffers: cloneBoolPtr(cfg.Agents.ErrandProjectOffers),
		Suggestions:         cfg.Agents.Suggestions,
		Compaction:          cfg.Agents.Compaction.Clone(),
	}
	for k := range activeProf.Categories {
		agentsSettings.Categories[k] = categoryToSettings(cfg, cfg.CategoryConfig(k))
	}

	if _, hasDefault := agentsSettings.Categories[CategoryDefault]; !hasDefault {
		agentsSettings.Categories[CategoryDefault] = categoryToSettings(cfg, mainCat)
	}

	safetySettings := cfg.Safety
	safetySettings.CommandRules = append([]setting.CommandSeverityRule(nil), cfg.Safety.CommandRules...)

	return setting.Settings{
		SessionMainAgent: cfg.SelectedAgent,
		Model:            mainCat.Model,
		ProviderID:       mainProviderID,
		AccountID:        mainCat.AccountID,
		ProviderURL:      mainTemplate.ProviderURL,
		APIStandard:      mainTemplate.APIStandard,
		ThinkingEffort:   mainCat.ThinkingEffort,
		Speed:            configuredSpeed(cfg, mainCat, mainTemplate, connectionErr),
		TurnLogsEnabled:  turnLogs,
		Agents:           agentsSettings,
		Memory:           cfg.Memory,
		Capabilities:     captypes.Clone(cfg.Capabilities),
		Safety:           safetySettings,
	}
}

// configuredSpeed reflects the next request's role/account configuration with
// the same tier mapping the request uses. It does not claim the provider
// actually served a request at that tier.
func configuredSpeed(cfg *Config, category CategoryConfig, connection provider.Template, connectionErr error) setting.Speed {
	roleTier := category.ServiceTier
	tier := roleTier
	if tier == "" && connection.Protocol != nil {
		tier = provider.RoleServiceTier(connection.Protocol.ServiceTier)
	}
	if tier == "" || tier == "standard" && connection.APIStandard != "codex" {
		return setting.Speed{}
	}
	if connectionErr != nil || connection.Validate() != nil {
		return setting.Speed{Tier: tier, State: setting.SpeedUnavailable}
	}
	account, err := cfg.resolveAccount(category.AccountID)
	if err != nil {
		return setting.Speed{Tier: tier, State: setting.SpeedUnavailable}
	}
	account.ModelTiers = provider.CachedTierRoster(account)
	native, _ := setting.ModelServiceTiers(account, nil, category.Model)
	if !provider.ServiceTierOffered(native, tier) {
		return setting.Speed{Tier: tier, State: setting.SpeedUnsupported}
	}
	return setting.Speed{Tier: provider.RoleServiceTier(provider.NativeServiceTier(native, tier))}
}

// categoryToSettings exposes provider details only as a projection of the
// explicitly selected account; they are never read back as routing authority.
func categoryToSettings(cfg *Config, category CategoryConfig) setting.Category {
	settings := catConfigToSettings(category)
	settings.Provider = cfg.providerIDForAccount(category.AccountID)
	if template, err := cfg.connectionForAccountID(category.AccountID); err == nil {
		settings.ProviderURL = template.ProviderURL
		settings.APIStandard = template.APIStandard
	}
	return settings
}

// ApplyWorkspaceAgentDefaults overlays workspace-scoped agent defaults onto
// the active profile. Provider credentials remain app-global; new sessions
// inherit these role defaults unless their own DB contains an override.
func ApplyWorkspaceAgentDefaults(cfg *Config, agents setting.Agents) {
	if cfg == nil {
		return
	}
	// The catalog is a complete workspace projection, including an empty map
	// after the last named agent is removed. Retaining the old map would make
	// already-running sessions keep showing deleted profiles.
	cfg.Agents.AgentProfiles = setting.CloneAgentProfiles(agents.AgentProfiles)
	// The shell is a complete projection too: empty restores Auto.
	cfg.Agents.Shell = agents.Shell
	// So is the wait bound: zero restores Auto.
	cfg.Agents.MaxWaitMinutes = agents.MaxWaitMinutes
	// And messages during work: empty restores Auto.
	cfg.Agents.WorkMessages = agents.WorkMessages
	cfg.Agents.ErrandQuiet = cloneBoolPtr(agents.ErrandQuiet)
	cfg.Agents.ErrandProjectOffers = cloneBoolPtr(agents.ErrandProjectOffers)
	// And the suggestion connection: empty uses Errand's account and model.
	cfg.Agents.Suggestions = agents.Suggestions
	cfg.Agents.Compaction = agents.Compaction.Clone()
	if len(agents.Categories) == 0 && agents.ActiveProfile == "" &&
		agents.MaxConcurrent == 0 {
		return
	}
	if cfg.Agents.Profiles == nil {
		cfg.Agents.Profiles = make(map[string]ProfileConfig)
	}
	profileName := agents.ActiveProfile
	if profileName == "" {
		profileName = cfg.Agents.ActiveProfile
	}
	if profileName == "" {
		profileName = "default"
	}
	cfg.Agents.ActiveProfile = profileName
	cfg.Agents.Enabled = agents.Enabled
	// Zero is Auto: clearing the field must restore the default, not keep
	// the last explicit value.
	cfg.Agents.MaxConcurrent = agents.MaxConcurrent
	if cfg.Agents.MaxConcurrent <= 0 {
		cfg.Agents.MaxConcurrent = DefaultAgentsConfig().MaxConcurrent
	}
	profile := cfg.Agents.Profiles[profileName]
	enabled := agents.Enabled
	profile.MultiAgent = &enabled
	// This is a complete layer projection, never a non-zero merge over a stale
	// profile. Missing roles and cleared values must not resurrect old settings.
	profile.Categories = make(map[string]CategoryConfig, len(agents.Categories))
	for category, value := range agents.Categories {
		profile.Categories[category] = catSettingsToConfig(value)
	}
	cfg.Agents.Profiles[profileName] = profile
}
