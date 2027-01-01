package session

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"crude/agent/provider"
	"crude/agent/sessiondb"
	"crude/types/conversation"
	"crude/types/setting"
)

func (s *Session) AppendWorkspaceHistoryEvent(content, display string) error {
	eventID := fmt.Sprintf("history-%d", time.Now().UnixNano())
	return s.AppendWorkspaceHistoryEventWithID(eventID, content, conversation.Message{InternalID: eventID + "-status", Role: "status", Content: display})
}

// AppendWorkspaceHistoryEventWithID records a workspace restore as a runtime context message.
func (s *Session) AppendWorkspaceHistoryEventWithID(eventID, content string, status conversation.Message) error {
	if !s.turnGate.TryLock() {
		return errors.New("stop the active turn before recording workspace restore")
	}
	defer s.turnGate.Unlock()
	message := provider.NewTextMessage("user", content)
	createdAt := time.Now()
	message.InternalID = eventID
	message.Origin = provider.OriginRuntimeContext
	message.Visibility = provider.VisibilityContextOnly
	status.Role = "status"
	if status.InternalID == "" {
		status.InternalID = eventID + "-status"
	}
	if status.Time.IsZero() {
		status.Time = createdAt
	}
	meta := sessiondb.DisplayMeta{SnapshotVersion: sessiondb.ConversationSnapshotVersion, DisplayRole: "hidden_wire_context",
		Snapshots: []conversation.Message{status}}
	s.msgsMu.Lock()
	defer s.msgsMu.Unlock()
	for _, existing := range s.msgs {
		if existing.InternalID == eventID || (existing.EffectiveOrigin() == provider.OriginRuntimeContext && existing.Content.String() == content) {
			for _, active := range s.activeContext {
				if active.Content.String() == content {
					return nil
				}
			}
			active := append(append([]provider.ChatMessage(nil), s.activeContext...), existing)
			// This is an append of an already recorded notice. Do not start a
			// new epoch or rewrite the prefix of this context.
			reason := s.contextReason
			if reason == "" {
				reason = "workspace_restore"
			}
			_, err := s.publishRootContext(sessiondb.ContextPublication{Mutation: sessiondb.ContextMutation{
				Replace: &sessiondb.ContextReplacement{Generation: max(1, s.contextGeneration), Reason: reason, Messages: canonicalContextMessages(active)},
			}})
			return err
		}
	}
	msgs := append(append([]provider.ChatMessage(nil), s.msgs...), message)
	turns := append(append([]int(nil), s.msgTurns...), s.turnNumber)
	metas := append(append([]sessiondb.DisplayMeta(nil), s.displayMetas...), meta)
	createdAts := append(append([]int64(nil), s.createdAts...), createdAt.UnixNano())
	if _, err := s.publishRootContext(sessiondb.ContextPublication{Mutation: sessiondb.ContextMutation{Append: []sessiondb.ContextMessageDelta{contextDelta(message, meta, s.turnNumber, createdAt, s.sessionID)}}}); err != nil {
		return err
	}
	s.msgs = msgs
	s.msgTurns = turns
	s.displayMetas = metas
	s.createdAts = createdAts
	return nil
}

// AppendSubAgentHistoryStatus durably adds restore status to a completed
// child's own transcript. The root context event remains separate because it
// informs future root requests about the changed workspace.
func (s *Session) AppendSubAgentHistoryStatus(agentID, eventID string, status conversation.Message) (bool, error) {
	if s == nil || s.db == nil || agentID == "" {
		return false, nil
	}
	results, err := sessiondb.ListSubAgentResults(s.db, s.sessionID)
	if err != nil {
		return false, err
	}
	childSessionID := ""
	for _, result := range results {
		if result.AgentID == agentID {
			childSessionID = result.ChildSessionID
			break
		}
	}
	if childSessionID == "" {
		return false, nil
	}
	dbPath := filepath.Join(s.logger.SessionDir(), "subagents", filepath.Base(childSessionID)+".db")
	childDB, err := sessiondb.Open(dbPath)
	if err != nil {
		return true, err
	}
	defer sessiondb.Close(childDB)
	rows, err := sessiondb.LoadMessagesWithMeta(childDB)
	if err != nil {
		return true, err
	}
	for _, row := range rows {
		for _, snapshot := range row.Meta.Snapshots {
			if snapshot.InternalID == eventID {
				return true, nil
			}
		}
	}
	message := provider.NewTextMessage("user", "<workspace_history_event>"+status.Content+"</workspace_history_event>")
	message.InternalID = eventID + "-wire"
	message.Origin = provider.OriginRuntimeContext
	message.Visibility = provider.VisibilityContextOnly
	status.InternalID = eventID
	status.Role = "status"
	if status.Time.IsZero() {
		status.Time = time.Now()
	}
	meta := sessiondb.DisplayMeta{SnapshotVersion: sessiondb.ConversationSnapshotVersion, DisplayRole: "hidden_wire_context",
		Snapshots: []conversation.Message{status}}
	turn := 1
	if len(rows) > 0 && rows[len(rows)-1].Turn > turn {
		turn = rows[len(rows)-1].Turn
	}
	current, _, err := sessiondb.LoadContextState(childDB, childSessionID, agentID)
	if err != nil {
		return true, err
	}
	_, err = sessiondb.PublishContext(childDB, sessiondb.ContextPublication{
		SessionID: childSessionID, AgentID: agentID, ExpectedRevision: current.Revision,
		Mutation: sessiondb.ContextMutation{Append: []sessiondb.ContextMessageDelta{contextDelta(message, meta, turn, status.Time, agentID)}},
	})
	return true, err
}

func (s *Session) SetYolo(enabled bool) {
	if s.YoloEnabled() == enabled {
		return
	}
	if err := s.beginSettingsOperation(); err != nil {
		if s.logger != nil {
			s.logger.Warn("SAFETY", "yolo_change_refused", "error", err.Error())
		}
		return
	}
	defer s.endSettingsOperation()
	s.changeYolo(enabled)
}

// changeYolo needs a settings operation.
func (s *Session) changeYolo(enabled bool) {
	if s.yolo.Swap(enabled) == enabled {
		return
	}
	s.permissionReviewRevision.Add(1)
	s.wakePermissionWaiters()
	if s.logger != nil {
		s.logger.Info("SAFETY", "yolo", "enabled", enabled)
	}
	s.publishAccess()
}

// YoloEnabled reports the live session policy. Active turns consult this
// value at each permission boundary, so /yolo takes effect without waiting
// for the next turn to construct a new Agent.
func (s *Session) YoloEnabled() bool {
	return s != nil && s.yolo.Load()
}

// HandleSettingsSave saves settings from the shell and reports a failure to the caller.
func (s *Session) HandleSettingsSave(tuiSettings setting.Settings) error {
	_, err := s.SaveSettingsSnapshot(tuiSettings)
	return err
}

// saveSettingsLocked requires settingsOperationMu, delegationMu and mu.
func (s *Session) saveSettingsLocked(tuiSettings setting.Settings) error {
	if s.incognito {
		tuiSettings.SessionMemoryEnabled = s.memoryOverride
		tuiSettings.SessionTurnLogs = s.turnLogsOverride
	}
	l := s.logger

	oldDelegation := s.cfg.IsMultiAgentEnabled()
	defer func() { s.recordDelegationChange(oldDelegation, s.cfg.IsMultiAgentEnabled()) }()
	oldMain := s.cfg.ActiveDefaultCategory()
	oldTemplate := s.cfg.providerIDForAccount(oldMain.AccountID)
	oldModel := oldMain.Model
	l.Info("CONFIG", "save_begin", "old_template", oldTemplate, "old_account", oldMain.AccountID, "old_model", oldModel, "turn_logs", tuiSettings.TurnLogsEnabled)

	overrides := settingsToSessionOverrides(tuiSettings)
	newCfg := configWithSessionOverrides(s.workspaceCfg, overrides)
	newCfg.SelectedAgent = tuiSettings.SessionMainAgent
	if tuiSettings.SessionMainAgent != "" {
		pin := overrides["root/"+tuiSettings.SessionMainAgent]
		newCfg.selectedMainOverride = &pin
	}
	if err := newCfg.ValidateSelectedAgent(); err != nil && tuiSettings.SessionMainAgent != s.selectedMainAgent {
		return fmt.Errorf("select a usable root agent: %w", err)
	}
	mainCat := newCfg.ActiveDefaultCategory()
	for key, override := range overrides {
		if override.PersistentFor == "" || override.PersistentFor == s.sessionOverrides[key].PersistentFor {
			continue
		}
		root := CategoryDefault
		if newCfg.SelectedAgent != "" {
			root = "root/" + newCfg.SelectedAgent
		}
		a, err := newCfg.resolveAccount(mainCat.AccountID)
		if key != root || err != nil || !a.HasModelAPI() || override.PersistentFor != provider.PersistentRoute(mainCat.AccountID, mainCat.Model) {
			return errors.New("choose a model account before you turn on Persistent mode")
		}
		if provider.IsCodexAccount(a) && !provider.CachedTierRoster(a)[mainCat.Model].Persistent {
			return errors.New("refresh the model list and select a model that supports Persistent mode")
		}
	}
	configuredProvider, err := newCfg.providerForCategory(mainCat)
	if err != nil && (oldMain.AccountID != mainCat.AccountID || oldMain.Model != mainCat.Model) {
		return fmt.Errorf("invalid provider connection: %w", err)
	}
	// Every explicit role override is validated before any DB write or runtime
	// update; a mismatched account cannot be saved to fail only on launch.
	for role, changed := range overrides {
		if strings.HasPrefix(role, "root/") {
			continue
		}
		if changed.AccountID == "" && changed.Model == "" {
			continue
		}
		old := s.sessionOverrides[role]
		if old.AccountID == changed.AccountID && old.Model == changed.Model {
			continue
		}
		category := newCfg.CategoryConfig(role)
		if name, isProfile := strings.CutPrefix(role, "profile/"); isProfile {
			named, exists := newCfg.Agents.AgentProfiles[name]
			if !exists {
				return fmt.Errorf("agent profile %q is unavailable", name)
			}
			category = newCfg.CategoryConfig(named.Category)
			if named.AccountID != "" {
				category.AccountID = named.AccountID
			}
			if named.Model != "" {
				category.Model = named.Model
			}
		}
		if _, err := newCfg.providerForCategory(category); err != nil {
			return fmt.Errorf("%s connection: %w", role, err)
		}
	}

	newTemplate := newCfg.providerIDForAccount(mainCat.AccountID)
	connectionChanged := oldMain.AccountID != mainCat.AccountID
	modelChanged := mainCat.Model != oldModel
	if s.db != nil {
		if err := sessiondb.SaveSessionSettings(s.db, s.sessionID, newTemplate, mainCat.AccountID, overrides, sessiondb.SessionFlags{MultiAgent: tuiSettings.SessionMultiAgent, MainAgent: tuiSettings.SessionMainAgent, CodeIntelligence: tuiSettings.SessionCodeIntelligence, MemoryEnabled: tuiSettings.SessionMemoryEnabled, MaxSubAgents: tuiSettings.SessionMaxSubAgents, TurnLogs: tuiSettings.SessionTurnLogs}); err != nil {
			return fmt.Errorf("save session settings: %w", err)
		}
	}
	s.permissionReviewRevision.Add(1)
	s.cfg = newCfg
	s.selectedMainAgent = tuiSettings.SessionMainAgent
	s.sessionOverrides = overrides
	if tuiSettings.SessionMultiAgent != nil {
		applySessionMultiAgent(s.cfg, *tuiSettings.SessionMultiAgent)
	}
	s.multiAgentOverride = cloneBoolPtr(tuiSettings.SessionMultiAgent)
	s.codeIntelOverride = cloneBoolPtr(tuiSettings.SessionCodeIntelligence)
	s.memoryOverride = cloneBoolPtr(tuiSettings.SessionMemoryEnabled)
	s.maxSubAgentsOverride = cloneIntPtr(tuiSettings.SessionMaxSubAgents)
	s.turnLogsOverride = cloneBoolPtr(tuiSettings.SessionTurnLogs)
	s.applySubAgentLimitLocked()
	s.provider = configuredProvider
	provider.MergeModelCap(mainCat.Model, slices.Contains(mainCat.ModelModalities, provider.ModalityImage), mainCat.ModelSupportsTools)
	provider.MergeModelModalities(mainCat.Model, mainCat.ModelModalities)
	s.applyTurnLogsLocked()
	// Publish the saved config after setting all of its fields. A route change
	// can wake a live retry as soon as the runtime profile sees it.
	if s.runtimeProfile != nil {
		s.runtimeProfile.UpdateBase(s.cfg)
	}

	if connectionChanged {
		l.Info("CONFIG", "account_switch", "from", oldMain.AccountID, "to", mainCat.AccountID,
			"from_template", oldTemplate, "to_template", newTemplate)
	}
	if modelChanged {
		l.Info("CONFIG", "model_change", "from", oldModel, "to", mainCat.Model)
	}
	s.settingsRevision++
	l.Info("CONFIG", "save_complete", "template", newTemplate, "account", mainCat.AccountID, "model", mainCat.Model, "turn_logs", s.cfg.TurnLogsEnabled)
	s.wakeAllRecoveries()
	return nil
}

func settingsToSessionOverrides(settings setting.Settings) map[string]sessiondb.AgentSettingOverride {
	overrides := make(map[string]sessiondb.AgentSettingOverride)
	for category, cfg := range settings.SessionOverrides {
		overrides[category] = sessiondb.AgentSettingOverride{
			AccountID: cfg.AccountID, Model: cfg.Model, ThinkingEffort: cfg.ThinkingEffort, PersistentFor: cfg.PersistentFor,
			ContextCompactionPercent: cloneIntPtr(cfg.ContextCompactionPercent), Inherit: cfg.Inherit,
			ContextRetentionTokens: cloneIntPtr(cfg.ContextRetentionTokens), ServiceTier: cfg.ServiceTier,
			AllowedTools: slices.Clone(cfg.AllowedTools), DeniedTools: slices.Clone(cfg.DeniedTools), SkillModes: maps.Clone(cfg.SkillModes),
		}
	}
	return overrides
}

// WithRootConnection resolves the initial connection just like a session
// settings edit, without modifying a role, named profile or workspace default.
func (c *Config) WithRootConnection(pin setting.Category) *Config {
	return c.withRootOverrides(rootConnectionOverrides(c.SelectedAgent, pin))
}

func (c *Config) withRootOverrides(overrides map[string]sessiondb.AgentSettingOverride) *Config {
	if len(overrides) == 0 {
		return copyConfig(c)
	}
	cfg := configWithSessionOverrides(c, overrides)
	if c.SelectedAgent != "" {
		over := overrides["root/"+c.SelectedAgent]
		cfg.selectedMainOverride = &over
	}
	return cfg
}

func rootConnectionOverrides(agent string, pin setting.Category) map[string]sessiondb.AgentSettingOverride {
	overrides := make(map[string]sessiondb.AgentSettingOverride)
	if pin.AccountID != "" || pin.Model != "" {
		key := CategoryDefault
		if agent != "" {
			key = "root/" + agent
		}
		overrides[key] = sessiondb.AgentSettingOverride{AccountID: pin.AccountID, Model: pin.Model}
	}
	return overrides
}

func configWithSessionOverrides(base *Config, overrides map[string]sessiondb.AgentSettingOverride) *Config {
	if base == nil {
		base = &Config{}
	}
	cfg := copyConfig(base)
	cfg.persistentFor = overrides[CategoryDefault].PersistentFor
	// Capture the live workspace main-agent category so categories marked
	// Inherit="workspace" can resolve through it at read time.
	cfg.workspaceMain = workspaceMainCategory(base)
	if cfg.Agents.Profiles == nil {
		cfg.Agents.Profiles = make(map[string]ProfileConfig)
	}
	profileName := cfg.Agents.ActiveProfile
	if profileName == "" {
		profileName = "default"
		cfg.Agents.ActiveProfile = profileName
	}
	profile := cfg.Agents.Profiles[profileName]
	if profile.Categories == nil {
		profile.Categories = make(map[string]CategoryConfig)
	}
	for category, override := range overrides {
		if strings.HasPrefix(category, "root/") {
			continue
		}
		if name, isProfile := strings.CutPrefix(category, "profile/"); isProfile {
			named, exists := cfg.Agents.AgentProfiles[name]
			if !exists {
				continue // Preserve the session pin if its workspace profile is unavailable.
			}
			if override.AccountID != "" {
				named.AccountID = override.AccountID
			}
			if override.Model != "" {
				named.Model = override.Model
			}
			if override.ThinkingEffort != "" {
				named.ThinkingEffort = override.ThinkingEffort
			}
			if override.ServiceTier != "" {
				named.ServiceTier = override.ServiceTier
			}
			if override.ContextCompactionPercent != nil {
				named.ContextCompactionPercent = cloneIntPtr(override.ContextCompactionPercent)
			}
			if override.ContextRetentionTokens != nil {
				named.ContextRetentionTokens = cloneIntPtr(override.ContextRetentionTokens)
			}
			if override.AllowedTools != nil {
				named.AllowedTools = slices.Clone(override.AllowedTools)
			}
			if override.DeniedTools != nil {
				named.DeniedTools = slices.Clone(override.DeniedTools)
			}
			if override.SkillModes != nil {
				named.SkillModes = maps.Clone(override.SkillModes)
			}
			cfg.Agents.AgentProfiles[name] = named
			continue
		}
		current := profile.Categories[category]
		if category == CategoryMemory {
			current = catSettingsToConfig(base.Memory.MemoryCategory)
		}
		if override.Inherit != "" {
			// Inheritance controls model/policy, while a previously pinned
			// connection remains stable until the user explicitly changes it.
			pin := current.AccountID
			if override.AccountID != "" {
				pin = override.AccountID
			}
			profile.Categories[category] = CategoryConfig{Inherit: override.Inherit, ContextCompactionPercent: cloneIntPtr(override.ContextCompactionPercent), ContextRetentionTokens: cloneIntPtr(override.ContextRetentionTokens), AccountID: pin, ServiceTier: override.ServiceTier, AllowedTools: slices.Clone(override.AllowedTools), DeniedTools: slices.Clone(override.DeniedTools), SkillModes: maps.Clone(override.SkillModes)}
			continue
		}
		selectionChanged := override.AccountID != "" && override.AccountID != current.AccountID || override.Model != "" && override.Model != current.Model
		if selectionChanged {
			current.ModelContextWindow, current.ModelMaxOutput = 0, 0
			current.ModelInputPrice, current.ModelOutputPrice, current.ModelCachePrice = 0, 0, 0
			current.ModelModalities, current.ModelTemperature, current.ModelTopP = nil, nil, nil
		}
		if override.AccountID != "" {
			current.AccountID = override.AccountID
		}
		if override.Model != "" {
			current.Model = override.Model
		}
		if override.ThinkingEffort != "" {
			current.ThinkingEffort = override.ThinkingEffort
		}
		if override.ContextCompactionPercent != nil {
			current.ContextCompactionPercent = cloneIntPtr(override.ContextCompactionPercent)
		}
		if override.ContextRetentionTokens != nil {
			current.ContextRetentionTokens = cloneIntPtr(override.ContextRetentionTokens)
		}
		if override.ServiceTier != "" {
			current.ServiceTier = override.ServiceTier
		}
		current.Inherit = ""
		if override.AllowedTools != nil {
			current.AllowedTools = slices.Clone(override.AllowedTools)
		}
		if override.DeniedTools != nil {
			current.DeniedTools = slices.Clone(override.DeniedTools)
		}
		if override.SkillModes != nil {
			current.SkillModes = maps.Clone(override.SkillModes)
		}
		profile.Categories[category] = current
	}
	cfg.Agents.Profiles[profileName] = profile
	return cfg
}

// workspaceMainCategory extracts the workspace baseline's main-agent category.
// This is what a session's Inherit="workspace" markers resolve through, so
// they follow the live workspace main agent rather than a snapshot copy.
func workspaceMainCategory(base *Config) *CategoryConfig {
	if base == nil {
		return nil
	}
	prof, _ := activeProfileCfg(base)
	for _, key := range []string{CategoryDefault, "main"} {
		if cat, ok := prof.Categories[key]; ok {
			dup := cat
			return &dup
		}
	}
	cat := CategoryConfig{}
	base.resolveCategoryDefaults(&cat)
	return &cat
}

// SettingsSnapshot returns the current effective session settings.
func (s *Session) SettingsSnapshot() setting.Settings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.settingsSnapshotLocked()
}

func (s *Session) settingsSnapshotLocked() setting.Settings {
	settings := detachedSettingsSnapshot(s.cfg)
	settings.SessionMainAgent = s.selectedMainAgent
	settings.SessionOverrides = s.sessionOverridesSnapshotLocked()
	settings.SessionMultiAgent = cloneBoolPtr(s.multiAgentOverride)
	settings.SessionCodeIntelligence = cloneBoolPtr(s.codeIntelOverride)
	settings.SessionMemoryEnabled = cloneBoolPtr(s.memoryOverride)
	settings.SessionMaxSubAgents = cloneIntPtr(s.maxSubAgentsOverride)
	settings.SessionTurnLogs = cloneBoolPtr(s.turnLogsOverride)
	if s.turnLogsOverride != nil {
		settings.TurnLogsEnabled = "off"
		if *s.turnLogsOverride {
			settings.TurnLogsEnabled = "on"
		}
	}
	if s.incognito {
		settings.SessionMemoryEnabled, settings.SessionTurnLogs = new(false), new(false)
		settings.TurnLogsEnabled = "off"
	}
	settings.SessionDisabledCapabilities = s.DisabledCapabilities()
	if s.multiAgentOverride != nil {
		settings.Agents.Enabled = *s.multiAgentOverride
	}
	return settings
}

// ConnectionIssue reports a missing pinned connection without replacing it
// with the workspace default. History remains available for inspection.
func (s *Session) ConnectionIssue() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.cfg.ValidateSelectedAgent(); err != nil {
		return err
	}
	main := s.cfg.ActiveDefaultCategory()
	_, err := s.cfg.resolveAccount(main.AccountID)
	return err
}

// WorkspaceSettingsSnapshot returns the inherited workspace baseline without
// this session's persisted overrides.
func (s *Session) WorkspaceSettingsSnapshot() setting.Settings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return detachedSettingsSnapshot(s.workspaceCfg)
}

// SessionOverridesSnapshot returns only explicit DB-backed overrides.
func (s *Session) SessionOverridesSnapshot() map[string]setting.Category {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessionOverridesSnapshotLocked()
}

func (s *Session) sessionOverridesSnapshotLocked() map[string]setting.Category {
	out := make(map[string]setting.Category, len(s.sessionOverrides))
	for category, override := range s.sessionOverrides {
		out[category] = setting.Category{
			AccountID: override.AccountID, Model: override.Model,
			ThinkingEffort: override.ThinkingEffort, PersistentFor: override.PersistentFor,
			Inherit:                  override.Inherit,
			ContextCompactionPercent: cloneIntPtr(override.ContextCompactionPercent),
			ContextRetentionTokens:   cloneIntPtr(override.ContextRetentionTokens),
			ServiceTier:              override.ServiceTier,
			AllowedTools:             slices.Clone(override.AllowedTools), DeniedTools: slices.Clone(override.DeniedTools), SkillModes: maps.Clone(override.SkillModes),
		}
	}
	return out
}

// ResetSessionSettings removes persisted overrides and immediately restores
// the workspace defaults for this session.
func (s *Session) ResetSessionSettings() error {
	_, err := s.ResetSettingsSnapshot()
	return err
}

// UpdateWorkspaceDefaults refreshes the inherited workspace baseline: provider
// endpoints, wire standards, credentials, AND agent role defaults.
//
// With live inheritance, an Inherit="workspace" marker must resolve against the
// current workspace main agent, and a role that inherits the session main
// follows today's main. So a workspace edit propagates to live sessions without
// copying values. Manual session overrides are preserved by
// rebuildEffectiveConfigLocked, which re-applies them on top of the refreshed
// baseline.
func (s *Session) UpdateWorkspaceDefaults(settings setting.App) {
	if err := s.beginSettingsOperation(); err != nil {
		return
	}
	defer s.endSettingsOperation()
	// A choice for all chats reaches this one when it changes, so a chat that a
	// client switched on its own keeps its access.
	if before, after := s.applyWorkspaceDefaults(settings); before != after {
		s.changeYolo(after)
	}
}

// applyWorkspaceDefaults reports Full Access for all chats before and after. It
// needs a settings operation.
func (s *Session) applyWorkspaceDefaults(settings setting.App) (before, after bool) {
	s.delegationMu.Lock()
	defer s.delegationMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	reviewBefore := s.permissionReviewSettingsLocked()
	defer s.publishPermissionPolicyLocked(reviewBefore)
	s.refreshProviderCredentialsLocked(settings)
	ApplyWorkspaceAgentDefaults(s.workspaceCfg, settings.Agents)
	s.workspaceCfg.Memory = settings.Memory
	s.workspaceCfg.Capabilities = settings.Capabilities
	before = s.workspaceCfg.Safety.FullAccessEverywhere()
	s.workspaceCfg.Safety = settings.Safety
	s.workspaceCfg.Voice = setting.CloneVoice(settings.Voice)
	s.rebuildEffectiveConfigLocked()
	s.wakeAllRecoveries()
	return before, settings.Safety.FullAccessEverywhere()
}

// refreshProviderCredentialsLocked updates how the session reaches a
// provider without touching which model a role picks. Each account carries
// its complete authoritative connection configuration.
func (s *Session) refreshProviderCredentialsLocked(settings setting.App) {
	if s.workspaceCfg == nil {
		s.workspaceCfg = &Config{}
	}
	s.workspaceCfg.Accounts = provider.CloneAccounts(settings.Accounts)
}

func (s *Session) rebuildEffectiveConfigLocked() {
	s.settingsRevision++ // observation generation; field edits do not CAS against it
	s.permissionReviewRevision.Add(1)
	oldDelegation := s.cfg.IsMultiAgentEnabled()
	defer func() { s.recordDelegationChange(oldDelegation, s.cfg.IsMultiAgentEnabled()) }()
	s.cfg = configWithSessionOverrides(s.workspaceCfg, s.sessionOverrides)
	s.cfg.SelectedAgent = s.selectedMainAgent
	if s.selectedMainAgent != "" {
		pin := s.sessionOverrides["root/"+s.selectedMainAgent]
		s.cfg.selectedMainOverride = &pin
	}
	if s.multiAgentOverride != nil {
		applySessionMultiAgent(s.cfg, *s.multiAgentOverride)
	}
	s.applyTurnLogsLocked()
	s.applySubAgentLimitLocked()
	if s.runtimeProfile != nil {
		s.runtimeProfile.UpdateBase(s.cfg)
	}
	s.provider = nil
	main := s.cfg.ActiveDefaultCategory()
	configuredProvider, err := s.cfg.providerForCategory(main)
	if err != nil {
		s.logger.Warn("PROVIDER", "account_unavailable", "account", main.AccountID, "error", err.Error())
		return
	}
	s.provider = configuredProvider
}

// HandleFetchModelsForAccount lists models using the exact selected connection.
// The caller must correlate asynchronous results to ProviderID and AccountID.
func (s *Session) HandleFetchModelsForAccount(providerID, accountID, baseURL, standardID string) ([]setting.ModelEntry, error) {
	s.mu.Lock()
	cfg := copyConfig(s.cfg)
	s.mu.Unlock()
	_ = providerID // The selected account, not the UI's provider label, owns routing.
	p, err := cfg.ConnectionProvider(accountID)
	if err != nil {
		return nil, err
	}
	if baseURL != "" {
		p.BaseURL = baseURL
	}
	if standardID != "" {
		if err := p.SetProtocolID(standardID); err != nil {
			return nil, err
		}
	}
	models, err := listBoundProviderModels(p)
	if err != nil {
		return nil, err
	}
	return setting.ModelEntriesFromInfos(models), nil
}

func listBoundProviderModels(p *provider.Provider) ([]provider.ModelInfo, error) {
	models, err := p.ListModels(context.Background())
	if err != nil {
		switch {
		case errors.Is(err, provider.ErrUnauthorized):
			return nil, fmt.Errorf("%s account %q authentication failed — reconnect it in Settings → Accounts", p.Name, p.AccountID)
		case errors.Is(err, provider.ErrModelsUnsupported):
			return nil, fmt.Errorf("models endpoint not supported by %s", p.Name)
		}
		return nil, err
	}
	return models, nil
}
