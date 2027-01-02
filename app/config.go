package app

import (
	"bytes"
	"crude/workspace/fileio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"

	"crude/app/internal/configfile"

	"crude/agent/provider"
	"crude/agent/session"
	"crude/internal/buildinfo"
	"crude/internal/network"
	captypes "crude/types/capability"
	"crude/types/setting"
)

type FileConfig struct {
	raw             json.RawMessage
	Onboarding      *setting.Onboarding         `json:"onboarding,omitempty"`
	Accounts        map[string]provider.Account `json:"accounts,omitempty"`
	TurnLogsEnabled *bool                       `json:"turn_logs_enabled,omitempty"`
	Agents          *session.AgentsConfig       `json:"agents,omitempty"`
	Theme           *setting.Theme              `json:"theme,omitempty"`
	Editor          *setting.Editor             `json:"editor,omitempty"`
	LSP             *setting.LSP                `json:"lsp,omitempty"`
	UI              *setting.UI                 `json:"ui,omitempty"`
	Memory          *setting.Memory             `json:"memory,omitempty"`
	Safety          *setting.Safety             `json:"safety,omitempty"`
	History         setting.History             `json:"history,omitzero"`
	LocalHistory    *setting.LocalHistory       `json:"local_history,omitempty"`
	Git             *setting.Git                `json:"git,omitempty"`
	Terminal        *setting.Terminal           `json:"terminal,omitempty"`
	Capabilities    *captypes.Settings          `json:"capabilities,omitempty"`
	Network         *network.Settings           `json:"network,omitempty"`
	Updates         *setting.Updates            `json:"updates,omitempty"`
	Voice           *setting.Voice              `json:"voice,omitempty"`
}

// IsTurnLogsEnabled reports whether full request/response dumps are written
// under the session's turns/ directory. They are a debugging aid: each dump
// holds the whole prompt, so they stay off unless explicitly enabled.
func (c *FileConfig) IsTurnLogsEnabled() bool {
	if c.TurnLogsEnabled == nil {
		return false
	}
	return *c.TurnLogsEnabled
}

func DefaultFileConfig() FileConfig {
	return FileConfig{}
}

func ConfigPath() string {
	home, err := buildinfo.Home()
	if err != nil {
		return "crude_config.json"
	}
	return configPathIn(home)
}

// configPathIn is the application config file of the profile at home.
func configPathIn(home string) string { return filepath.Join(DataDir(home), "config.json") }

func loadFileConfigFrom(path string) (FileConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return FileConfig{}, err
	}
	return decodeFileConfig(data)
}

func decodeFileConfig(data []byte) (FileConfig, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(data, &object); err != nil || object == nil {
		return FileConfig{}, fmt.Errorf("configuration must contain one JSON object")
	}
	cfg := DefaultFileConfig()
	if err := setting.DecodeStored(data, &cfg); err != nil {
		return FileConfig{}, err
	}
	// Transport and credentials are atomic security groups: tolerant ordinary
	// preferences must never convert a malformed proxy/account to direct access.
	if raw := object["network"]; len(raw) != 0 && string(raw) != "null" {
		var policy network.Settings
		if err := json.Unmarshal(raw, &policy); err != nil {
			policy.ProxyMode = "invalid"
		}
		cfg.Network = &policy
	}
	if raw := object["accounts"]; len(raw) != 0 {
		cfg.Accounts = nil
		if err := json.Unmarshal(raw, &cfg.Accounts); err != nil {
			return FileConfig{}, fmt.Errorf("accounts need repair: %w", err)
		}
	}
	cfg.raw = append(json.RawMessage(nil), data...)
	return cfg, nil
}

func LoadFileConfig() FileConfig {
	cfg, err := loadFileConfigFrom(ConfigPath())
	if err != nil {
		return DefaultFileConfig()
	}
	return cfg
}

// updateFileConfig serializes read/modify/write with other app processes and
// writes through a same-directory temporary file. The lock file is permanent:
// locking config.json itself would cease to protect writes after rename.
func updateFileConfig(update func(*FileConfig) error) (FileConfig, error) {
	return updateFileConfigWithFallback(update, false)
}

// publishConfig replaces config.json with a staged file. On Windows a plain
// rename fails while another process or goroutine reads the config (a
// reader's handle does not share delete); the workspace's checked
// replacement replaces through the reader's sharing or waits it out. The
// sidecar lock already serializes writers, so the check has nothing to add.
func publishConfig(stage, path string) error {
	return fileio.CommitAtomicFileChecked(stage, path, func() error { return nil })
}

func updateFileConfigWithFallback(update func(*FileConfig) error, overwriteInvalid bool) (FileConfig, error) {
	path := ConfigPath()
	var updated FileConfig
	err := configfile.Rewrite(path, publishConfig, func(before []byte, err error) ([]byte, error) {
		cfg := FileConfig{}
		if err == nil {
			cfg, err = decodeFileConfig(before)
		}
		if os.IsNotExist(err) || (overwriteInvalid && err != nil) {
			cfg = DefaultFileConfig()
		} else if err != nil {
			return nil, err
		}
		decision := func(c FileConfig) json.RawMessage {
			if c.Capabilities == nil {
				return nil
			}
			return c.Capabilities.ProjectToolDecisions
		}
		oldDecision := append(json.RawMessage(nil), decision(cfg)...)
		beforeData, _ := json.Marshal(cfg)
		var preimage FileConfig
		_ = json.Unmarshal(beforeData, &preimage)
		originalRaw := append(json.RawMessage(nil), cfg.raw...)
		if err := update(&cfg); err != nil {
			return nil, err
		}
		decodeDecision := func(raw json.RawMessage) (any, error) {
			if len(raw) == 0 {
				return nil, nil
			}
			var value any
			decoder := json.NewDecoder(bytes.NewReader(raw))
			decoder.UseNumber()
			err := decoder.Decode(&value)
			return value, err
		}
		oldValue, oldErr := decodeDecision(oldDecision)
		newValue, newErr := decodeDecision(decision(cfg))
		if oldErr != nil || newErr != nil || (len(oldDecision) == 0) != (len(decision(cfg)) == 0) || !reflect.DeepEqual(oldValue, newValue) {
			return nil, fmt.Errorf("project tool decisions belong to Workspace setup")
		}
		data, err := json.MarshalIndent(cfg, "", "  ")
		if err != nil {
			return nil, err
		}
		if len(cfg.raw) != 0 && string(cfg.raw) != string(originalRaw) {
			// Preference commits already addressed exact stored leaves. Do not
			// re-encode their sparse groups through zero-valued Go structs.
			data = cfg.raw
		} else if len(originalRaw) != 0 {
			data, err = setting.PatchStored(originalRaw, setting.Edits(preimage, cfg))
			if err != nil {
				return nil, err
			}
		}
		cfg.raw = append(json.RawMessage(nil), data...)
		updated = cfg
		return data, nil
	})
	if err != nil {
		return FileConfig{}, err
	}
	return updated, nil
}

func SaveFileConfig(cfg FileConfig) error {
	cfg.raw = nil // an explicit full-file save, not an addressed preference patch
	_, err := updateFileConfigWithFallback(func(current *FileConfig) error {
		if current.Capabilities != nil && len(current.Capabilities.ProjectToolDecisions) != 0 &&
			(cfg.Capabilities == nil || len(cfg.Capabilities.ProjectToolDecisions) == 0) {
			if cfg.Capabilities == nil {
				cfg.Capabilities = &captypes.Settings{}
			}
			cfg.Capabilities.ProjectToolDecisions = append(json.RawMessage(nil), current.Capabilities.ProjectToolDecisions...)
		}
		*current = cfg
		return nil
	}, true)
	return err
}

// persistRotatedAccount writes only a refreshed credential, never a stale
// full-config snapshot. A removed or reconnected account cannot be revived.
func persistRotatedAccount(account provider.Account, expected provider.Account) error {
	_, err := updateFileConfig(func(cfg *FileConfig) error {
		current, ok := cfg.Accounts[account.ID]
		if !ok || !sameAccountCredentials(current, expected) || current.ProviderID != account.ProviderID {
			return fmt.Errorf("account %q was removed or reconnected", account.ID)
		}
		account.Label = current.Label
		account.Connection = provider.CloneTemplate(current.Connection)
		cfg.Accounts[account.ID] = cloneAccount(account)
		return nil
	})
	return err
}

func sameAccountCredentials(a, b provider.Account) bool {
	if a.ProviderID != b.ProviderID || a.APIKey != b.APIKey || (a.OAuth == nil) != (b.OAuth == nil) || a.Connection.ProviderURL != b.Connection.ProviderURL || a.Connection.AuthType != b.Connection.AuthType || a.Connection.AuthHeader != b.Connection.AuthHeader || a.Connection.APIStandard != b.Connection.APIStandard {
		return false
	}
	return a.OAuth == nil || *a.OAuth == *b.OAuth
}

func cloneAccount(a provider.Account) provider.Account {
	return provider.CloneAccount(a)
}

func cloneAccounts(accounts map[string]provider.Account) map[string]provider.Account {
	return provider.CloneAccounts(accounts)
}

// FileConfigToAppSettings converts the file config into app settings with defaults filled in.
func FileConfigToAppSettings(fc FileConfig) setting.App {
	s := setting.App{
		History:  fc.History.Clone(),
		Accounts: cloneAccounts(fc.Accounts),
	}
	if fc.Onboarding != nil {
		s.Onboarding = *fc.Onboarding
	}
	if fc.Theme != nil {
		s.Theme = *fc.Theme
	}
	s.Editor = setting.DefaultEditor()
	if fc.Editor != nil {
		s.Editor = *fc.Editor
		if len(fc.raw) != 0 {
			var groups map[string]json.RawMessage
			_ = json.Unmarshal(fc.raw, &groups)
			s.Editor = setting.DefaultEditor()
			_ = setting.DecodeStored(groups["editor"], &s.Editor)
		}
	}
	if fc.LSP != nil {
		s.LSP = *fc.LSP
		if len(fc.raw) != 0 {
			var groups map[string]json.RawMessage
			_ = json.Unmarshal(fc.raw, &groups)
			s.LSP = setting.DefaultLSP()
			_ = setting.DecodeStored(groups["lsp"], &s.LSP)
		}
	}
	if fc.UI != nil {
		s.UI = *fc.UI
	}
	if fc.Agents != nil {
		s.Agents = session.AgentDefaultsSettings(*fc.Agents)
	} else {
		s.Agents = session.AgentDefaultsSettings(session.DefaultAgentsConfig())
	}
	if fc.Memory != nil {
		s.Memory = *fc.Memory
	}
	if fc.Network != nil {
		s.Network = *fc.Network
	}
	if fc.Capabilities != nil {
		s.Capabilities = captypes.Clone(*fc.Capabilities)
		// Application data can never provide project authority, even to a
		// caller holding an application-only settings snapshot.
		s.Capabilities.ProjectToolDecisions = nil
	}
	if fc.Safety != nil {
		s.Safety = *fc.Safety
		s.Safety.CommandRules = append([]setting.CommandSeverityRule(nil), fc.Safety.CommandRules...)
	}
	if fc.LocalHistory != nil {
		s.LocalHistory = *fc.LocalHistory
		s.LocalHistory.ExtraIgnorePatterns = append([]string(nil), fc.LocalHistory.ExtraIgnorePatterns...)
	}
	if fc.Git != nil {
		s.Git = *fc.Git
		s.Git.Excluded = nil // only a workspace leaves repositories out
	}
	if fc.Terminal != nil {
		s.Terminal = setting.CloneTerminal(*fc.Terminal)
	}
	if fc.Updates != nil {
		s.Updates = *fc.Updates
	}
	if fc.Voice != nil {
		s.Voice = setting.CloneVoice(*fc.Voice)
	}
	setting.ApplyAppDefaults(&s)
	return setting.CloneApp(s)
}

// ApplyAppSettingsToFileConfig writes app settings back into the file config for saving.
func ApplyAppSettingsToFileConfig(fc *FileConfig, s setting.App) {
	if fc == nil {
		return
	}
	onboarding := s.Onboarding
	fc.Onboarding = &onboarding
	theme, editor, lsp, ui, memorySettings, safetySettings, historySettings := s.Theme, s.Editor, s.LSP, s.UI, s.Memory, s.Safety, s.LocalHistory
	safetySettings.CommandRules = append([]setting.CommandSeverityRule(nil), s.Safety.CommandRules...)
	fc.Theme = &theme
	fc.Editor = &editor
	fc.LSP = &lsp
	fc.UI = &ui
	fc.Memory = &memorySettings
	fc.Safety = &safetySettings
	fc.History = s.History.Clone()
	fc.LocalHistory = &historySettings
	gitSettings := s.Git
	gitSettings.Excluded = nil
	if !reflect.ValueOf(gitSettings).IsZero() || fc.Git != nil {
		fc.Git = &gitSettings
	}
	terminalSettings := setting.CloneTerminal(s.Terminal)
	fc.Terminal = &terminalSettings
	networkSettings := network.Normalize(s.Network)
	fc.Network = &networkSettings
	capabilities := captypes.Clone(s.Capabilities)
	fc.Capabilities = &capabilities
	if s.Updates != (setting.Updates{}) || fc.Updates != nil {
		updates := s.Updates
		fc.Updates = &updates
	}
	if s.Voice != (setting.Voice{}) || fc.Voice != nil {
		voice := setting.CloneVoice(s.Voice)
		fc.Voice = &voice
	}
	if s.Accounts != nil {
		fc.Accounts = cloneAccounts(s.Accounts)
	}
	if len(s.Agents.Categories) > 0 || s.Agents.ActiveProfile != "" ||
		s.Agents.MaxConcurrent > 0 || s.Agents.Shell != "" || s.Agents.MaxWaitMinutes > 0 || s.Agents.WorkMessages != "" ||
		s.Agents.ErrandQuiet != nil || s.Agents.ErrandProjectOffers != nil || s.Agents.Suggestions != (setting.Suggestion{}) || s.Agents.Compaction != (setting.Compaction{}) ||
		fc.Agents != nil && (fc.Agents.ErrandQuiet != nil || fc.Agents.ErrandProjectOffers != nil || fc.Agents.Shell != "" || fc.Agents.MaxWaitMinutes > 0 || fc.Agents.WorkMessages != "" || fc.Agents.Suggestions != (setting.Suggestion{}) || fc.Agents.Compaction != (setting.Compaction{})) {
		agents := session.DefaultAgentsConfig()
		if fc.Agents != nil {
			agents = session.CloneAgentsConfig(*fc.Agents)
		}
		if s.Agents.ActiveProfile == "" {
			s.Agents.ActiveProfile = agents.ActiveProfile
		}
		agentCfg := &session.Config{Agents: agents}
		session.ApplyWorkspaceAgentDefaults(agentCfg, s.Agents)
		fc.Agents = &agentCfg.Agents
	}
}

func FileConfigToSession(fc FileConfig) *session.Config {
	cfg := &session.Config{
		Accounts:        cloneAccounts(fc.Accounts),
		TurnLogsEnabled: fc.IsTurnLogsEnabled(),
	}
	if fc.Agents != nil {
		cfg.Agents = session.CloneAgentsConfig(*fc.Agents)
		session.EnsureAgentsDefaults(&cfg.Agents)
	} else {
		cfg.Agents = session.DefaultAgentsConfig()
	}
	if fc.Memory != nil {
		cfg.Memory = *fc.Memory
	}
	if fc.Capabilities != nil {
		cfg.Capabilities = captypes.Clone(*fc.Capabilities)
	}
	cfg.Capabilities = captypes.WithDefaults(cfg.Capabilities)
	if fc.Safety != nil {
		cfg.Safety = *fc.Safety
		cfg.Safety.CommandRules = append([]setting.CommandSeverityRule(nil), fc.Safety.CommandRules...)
	}
	return cfg
}

func SessionToFileConfig(sc *session.Config) FileConfig {
	// Start from existing file config so visual prefs are preserved.
	fc := LoadFileConfig()
	tl := sc.TurnLogsEnabled
	fc.Accounts = cloneAccounts(sc.Accounts)
	fc.TurnLogsEnabled = &tl
	fc.Agents = &sc.Agents
	safety := sc.Safety
	safety.CommandRules = append([]setting.CommandSeverityRule(nil), sc.Safety.CommandRules...)
	fc.Safety = &safety
	return fc
}
