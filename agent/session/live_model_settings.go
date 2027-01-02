package session

import (
	"reflect"
	"strings"

	"crude/agent/turnloop"
	"crude/types/setting"
)

// SetModelSwitchContext publishes the application preference to live runs.
func (s *Session) SetModelSwitchContext(mode setting.ModelSwitchMode) {
	mode = mode.OrDefault()
	s.modelSwitchContext.Store(&mode)
}

func (s *Session) modelSwitchMode() setting.ModelSwitchMode {
	if mode := s.modelSwitchContext.Load(); mode != nil {
		return *mode
	}
	return setting.ModelSwitchAsk
}

// bindLiveModelSettings is read by the run goroutine between requests. Never
// mutate an in-flight provider or rebuild the cached tools/system/history here.
func (s *Session) bindLiveModelSettings(a *turnloop.Agent, initial *Config, current func() (*Config, CategoryConfig)) {
	a.ModelSwitchContext = s.modelSwitchMode
	errand := initial.CategoryConfig(CategoryErrand)
	source := a.CompactionProvider
	previousAccount := initial.Accounts[errand.AccountID]
	a.LiveSettings = func() turnloop.LiveSettings {
		cfg, role := current()
		live := turnloop.LiveSettings{MaxOutputTokens: a.MaxOutputTokens, CompactionProvider: source, CompactionMaxOutput: errand.ModelMaxOutput}
		live.CompactionPercent, live.RetentionTokens = cfg.compactionChoice(role.ContextCompactionPercent, role.ContextRetentionTokens)
		policy := cfg.Agents.Compaction
		live.CompactionWriter = policy.Writer
		live.NoPreparation = policy.Prepare == setting.CompactionPartOff
		live.NoWorkRecord = policy.WorkRecord == setting.CompactionPartOff
		live.ManualFollowsWriter = policy.Manual == setting.CompactionManualAutomatic
		if role.Model == a.Model && role.AccountID == a.Provider.AccountID {
			live.MaxOutputTokens = role.ModelMaxOutput
		}
		if next := cfg.CategoryConfig(CategoryErrand); !reflect.DeepEqual(next, errand) || !reflect.DeepEqual(cfg.Accounts[next.AccountID], previousAccount) {
			p, err := cfg.providerForCategory(next)
			source, errand, previousAccount = p, next, cfg.Accounts[next.AccountID]
			a.CompactionConfigError = err
			live.CompactionProvider, live.CompactionMaxOutput = p, next.ModelMaxOutput
			if err != nil {
				s.logger.Warn("CTX", "compaction_connection_rejected", "error", err.Error())
			}
		}
		return live
	}
}

func (r *SubAgentRunner) bindChildLiveSettings(a *turnloop.Agent, initial *Config, spec turnloop.SubAgentSpec) {
	a.ModelSwitchContext = r.session.modelSwitchMode
	if spec.SettingsRole == "" || initial == nil || r.session.runtimeProfile == nil {
		return
	}
	id := r.orchestratorID
	r.session.bindLiveModelSettings(a, initial, func() (*Config, CategoryConfig) {
		cfg := r.session.runtimeProfile.EffectiveConfig(id)
		role := cfg.CategoryConfig(spec.Category)
		if name, named := strings.CutPrefix(spec.SettingsRole, "profile/"); named {
			if p, ok := cfg.Agents.AgentProfiles[name]; ok {
				role = mergeCategoryConfig(role, CategoryConfig{AccountID: p.AccountID, Model: p.Model, ModelMaxOutput: p.ModelMaxOutput, ContextCompactionPercent: p.ContextCompactionPercent, ContextRetentionTokens: p.ContextRetentionTokens})
			}
		}
		return cfg, role
	})
}
