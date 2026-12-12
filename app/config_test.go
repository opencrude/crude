package app

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"crude/agent/prompthistory"
	"crude/agent/provider"
	"crude/agent/session"
	"crude/types/setting"
)

// setTestHome redirects the home directory to a temp dir for the duration of
// a test. Sets both HOME (Unix) and USERPROFILE (Windows) because
// os.UserHomeDir() reads USERPROFILE on Windows and HOME on Unix; setting
// only HOME leaves the real user's home reachable on Windows, which breaks
// tests that assert "config should not exist yet" or "should not invent
// Theme from disk". Returns a restore function.
func setTestHome(t *testing.T, tmpDir string) func() {
	t.Helper()
	origHome := os.Getenv("HOME")
	origProfile := os.Getenv("USERPROFILE")
	_ = os.Setenv("HOME", tmpDir)
	_ = os.Setenv("USERPROFILE", tmpDir)
	return func() {
		_ = os.Setenv("HOME", origHome)
		_ = os.Setenv("USERPROFILE", origProfile)
	}
}

func TestFileConfigRoundTrip(t *testing.T) {
	// Create a temporary directory for config.
	tmpDir := t.TempDir()
	restore := setTestHome(t, tmpDir)
	defer restore()

	// Build a FileConfig with all extended settings.
	accountHeaders := map[string]string{"X-Tenant": "work"}
	accountEndpoint := "https://gateway.example/v1"
	fc := FileConfig{

		Accounts: map[string]provider.Account{
			"work": {
				ID: "work", ProviderID: "openrouter", APIKey: "sk-test",
				Connection: provider.Template{
					Name: "OpenRouter", ProviderURL: accountEndpoint, APIStandard: "openai",
					AuthType: provider.AuthProtocol, Headers: accountHeaders,
					Dialer: &provider.DialSettings{
						MaxAttempts: 3, RequestTimeoutSeconds: 600, ConnectTimeoutSeconds: 60, MaxBackoffSeconds: 60,
						ProgressStartupTimeoutSeconds: 120, ProgressTimeoutFloorSeconds: 60, ProgressTimeoutCeilingSeconds: 600,
					},
					Protocol: &provider.ProtocolSettings{
						Store: new(false), MediaReplayRecovery: new(false),
					},
					ExtraBody: map[string]any{"include_reasoning": true},
				},
			},
		},
		TurnLogsEnabled: new(true),
		Agents:          &session.AgentsConfig{Enabled: true, ActiveProfile: "default"},
		Theme: &setting.Theme{
			Preset:    "dark",
			Bg:        "#0d1117",
			Fg:        "#e6edf3",
			Accent:    "#f0883e",
			SubPaneBg: "#1c2333",
		},
		Editor: &setting.Editor{
			TabSize:       4,
			WordWrap:      true,
			LineNumbers:   true,
			SyntaxTheme:   "catppuccin",
			AutoSaveDelay: 1000,
		},
		LSP: &setting.LSP{
			Enabled:     true,
			AutoDetect:  true,
			Diagnostics: true,
		},
		UI: &setting.UI{
			SidebarWidth:    30,
			ShowHiddenFiles: new(false),
			ShowIcons:       new(true),
			UseNerdFont:     new(true),
			ShowGitStatus:   new(true),
			ShowDiagnostics: new(true),
		},
	}

	// Save
	if err := SaveFileConfig(fc); err != nil {
		t.Fatalf("SaveFileConfig failed: %v", err)
	}

	// Load back
	loaded := LoadFileConfig()

	// Verify loaded values match saved values.
	if loaded.Accounts["work"].APIKey != fc.Accounts["work"].APIKey {
		t.Errorf("account mismatch")
	}
	if !reflect.DeepEqual(loaded.Accounts["work"].Connection, fc.Accounts["work"].Connection) {
		t.Fatalf("account connection mismatch")
	}

	// Verify Theme settings.
	if loaded.Theme == nil {
		t.Fatal("Theme is nil after load")
	}
	if loaded.Theme.Preset != "dark" {
		t.Errorf("Theme.Preset: expected 'dark', got %q", loaded.Theme.Preset)
	}
	if loaded.Theme.Bg != "#0d1117" {
		t.Errorf("Theme.Bg: expected '#0d1117', got %q", loaded.Theme.Bg)
	}

	// Verify Editor settings.
	if loaded.Editor == nil {
		t.Fatal("Editor is nil after load")
	}
	if loaded.Editor.TabSize != 4 {
		t.Errorf("Editor.TabSize: expected 4, got %d", loaded.Editor.TabSize)
	}
	if loaded.Editor.SyntaxTheme != "catppuccin" {
		t.Errorf("Editor.SyntaxTheme: expected 'catppuccin', got %q", loaded.Editor.SyntaxTheme)
	}

	// Verify LSP settings.
	if loaded.LSP == nil {
		t.Fatal("LSP is nil after load")
	}
	if !loaded.LSP.Enabled {
		t.Error("LSP.Enabled: expected true")
	}

	// Verify UI settings.
	if loaded.UI == nil {
		t.Fatal("UI is nil after load")
	}
	if loaded.UI.SidebarWidth != 30 {
		t.Errorf("UI.SidebarWidth: expected 30, got %d", loaded.UI.SidebarWidth)
	}
}

func TestDefaultFileConfigHasNoExtendedSettings(t *testing.T) {
	fc := DefaultFileConfig()
	if len(fc.Accounts) != 0 {
		t.Fatal("default config invented an account")
	}
	if fc.Theme != nil {
		t.Error("Default FileConfig should have nil Theme")
	}
	if fc.Editor != nil {
		t.Error("Default FileConfig should have nil Editor")
	}
	if fc.LSP != nil {
		t.Error("Default FileConfig should have nil LSP")
	}
	if fc.UI != nil {
		t.Error("Default FileConfig should have nil UI")
	}
}

func TestHiddenFilesDefaultAndExplicitPreference(t *testing.T) {
	for _, tc := range []struct {
		name, config string
		want         bool
	}{
		{"empty", `{}`, true},
		{"unrelated UI preference", `{"ui":{"sidebar_width":40}}`, true},
		{"explicitly hidden", `{"ui":{"show_hidden_files":false}}`, false},
		{"explicitly shown", `{"ui":{"show_hidden_files":true}}`, true},
		{"invalid value", `{"ui":{"show_hidden_files":"no"}}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.json")
			if err := os.WriteFile(path, []byte(tc.config), 0o600); err != nil {
				t.Fatal(err)
			}
			cfg, err := loadFileConfigFrom(path)
			if err != nil {
				t.Fatal(err)
			}
			if got := FileConfigToAppSettings(cfg).UI.ShowHiddenFilesOrDefault(); got != tc.want {
				t.Fatalf("ShowHiddenFiles=%v, want %v", got, tc.want)
			}
		})
	}
}

// Line numbers are on unless the user turns them off. An editor section that
// only stores other choices (the shape written before line numbers had a live
// consumer) must not hide the number lane.
func TestLineNumbersDefaultOnAndExplicitOffPersists(t *testing.T) {
	for _, tc := range []struct {
		name, config string
		want         bool
	}{
		{"empty", `{}`, true},
		{"other editor choices", `{"editor":{"auto_save":"off","auto_save_delay":1000,"render_whitespace":"none","syntax_theme":"catppuccin","tab_size":4}}`, true},
		{"explicitly hidden", `{"editor":{"line_numbers":false}}`, false},
		{"explicitly shown", `{"editor":{"line_numbers":true}}`, true},
		{"invalid value", `{"editor":{"line_numbers":"no"}}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.json")
			if err := os.WriteFile(path, []byte(tc.config), 0o600); err != nil {
				t.Fatal(err)
			}
			cfg, err := loadFileConfigFrom(path)
			if err != nil {
				t.Fatal(err)
			}
			editor := FileConfigToAppSettings(cfg).Editor
			if editor.LineNumbers != tc.want {
				t.Fatalf("LineNumbers=%v, want %v", editor.LineNumbers, tc.want)
			}
			if !editor.IndentGuides {
				t.Fatal("indent guides are on unless explicitly turned off")
			}
		})
	}
	// Turning the lane off through the stored-edit path survives a reload.
	before := FileConfigToAppSettings(FileConfig{})
	after := before
	after.Editor.LineNumbers = false
	raw, err := setting.PatchStored(nil, setting.Edits(before, after))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadFileConfigFrom(path)
	if err != nil {
		t.Fatal(err)
	}
	if FileConfigToAppSettings(cfg).Editor.LineNumbers {
		t.Fatalf("explicit off was lost: stored %s", raw)
	}
}

func TestApplyAppSettingsPersistsMultiAgentOff(t *testing.T) {
	agents := session.DefaultAgentsConfig()
	fc := FileConfig{Agents: &agents}
	settings := FileConfigToAppSettings(fc)
	settings.Agents.Enabled = false

	ApplyAppSettingsToFileConfig(&fc, settings)
	if fc.Agents == nil {
		t.Fatal("agents config was dropped")
	}
	cfg := &session.Config{Agents: *fc.Agents}
	if cfg.IsMultiAgentEnabled() || fc.Agents.Enabled {
		t.Fatalf("multi-agent off was not persisted: %#v", fc.Agents)
	}
}

func TestContextRetentionRoundTripsThroughFileConfig(t *testing.T) {
	retention := 8_000
	settings := setting.App{Agents: setting.Agents{Categories: map[string]setting.Category{
		"default": {ContextRetentionTokens: &retention},
	}}}
	var file FileConfig
	ApplyAppSettingsToFileConfig(&file, settings)
	got := FileConfigToAppSettings(file).Agents.Categories["default"].ContextRetentionTokens
	if got == nil || *got != retention {
		t.Fatalf("context retention round trip = %#v, want %d", got, retention)
	}
}

func TestSafetySettingsRoundTripThroughFileConfig(t *testing.T) {
	settings := setting.App{Safety: setting.Safety{
		ConfirmAt: "network", UnknownCommandRisk: "project-write", ScriptExecutionRisk: "safe",
		NotifyDangerous: "off", CommandRules: []setting.CommandSeverityRule{{Pattern: "scripts/*.sh", Risk: "safe"}},
		AutoPermission: setting.AutoPermission{
			Enabled: "on", Provider: "openai", Model: "gpt-5-mini", DenyMode: "deny",
			Instructions: "Never approve deployment commands.", TimeoutSeconds: 11,
			MaxOutputTokens: 80, MaxInputBytes: 64 << 10,
		},
	}}
	fc := DefaultFileConfig()
	ApplyAppSettingsToFileConfig(&fc, settings)
	got := FileConfigToAppSettings(fc).Safety
	if got.ConfirmAt != "network" || got.UnknownCommandRisk != "project-write" || got.ScriptExecutionRisk != "safe" ||
		got.NotifyDangerous != "off" || len(got.CommandRules) != 1 || got.CommandRules[0].Pattern != "scripts/*.sh" {
		t.Fatalf("safety round-trip = %#v", got)
	}
	auto := got.AutoPermission
	if auto.Enabled != "on" || auto.Provider != "openai" || auto.Model != "gpt-5-mini" || auto.DenyMode != "deny" ||
		auto.Instructions != "Never approve deployment commands." || auto.TimeoutSeconds != 11 ||
		auto.MaxOutputTokens != 80 || auto.MaxInputBytes != 64<<10 {
		t.Fatalf("auto permission round-trip = %#v", auto)
	}
}

func TestFileConfigLoadsMissingFileGracefully(t *testing.T) {
	tmpDir := t.TempDir()
	restore := setTestHome(t, tmpDir)
	defer restore()

	// Config path should not exist.
	cfgPath := ConfigPath()
	if _, err := os.Stat(cfgPath); err == nil {
		t.Fatal("config should not exist yet")
	}

	// Loading a missing config should return defaults.
	fc := LoadFileConfig()
	if len(fc.Accounts) != 0 {
		t.Fatal("missing config invented an account")
	}
}

func TestSessionToFileConfigPreservesNewSettings(t *testing.T) {
	tmpDir := t.TempDir()
	restore := setTestHome(t, tmpDir)
	defer restore()

	sc := &session.Config{

		TurnLogsEnabled: true,
		Agents:          session.DefaultAgentsConfig(),
	}

	fc := SessionToFileConfig(sc)
	if len(fc.Accounts) != 0 {
		t.Fatal("conversion invented account configuration")
	}
	if fc.Theme != nil {
		t.Error("SessionToFileConfig should not invent Theme when none on disk")
	}
}

func TestSaveFileConfigOmitsAgentProfileAPIKeys(t *testing.T) {
	tmpDir := t.TempDir()
	restore := setTestHome(t, tmpDir)
	defer restore()

	fc := FileConfig{

		Accounts: map[string]provider.Account{"go-account": {ID: "go-account", ProviderID: "deepseek", APIKey: "provider-key", Connection: provider.Template{Name: "DeepSeek", ProviderURL: "https://api.deepseek.com/v1", APIStandard: "openai", AuthType: provider.AuthProtocol}}},
		Agents: &session.AgentsConfig{
			ActiveProfile: "test",
			Profiles: map[string]session.ProfileConfig{
				"test": {Categories: map[string]session.CategoryConfig{
					"default": {AccountID: "go-account", Model: "deepseek-v4-flash"},
				}},
			},
		},
	}
	if err := SaveFileConfig(fc); err != nil {
		t.Fatalf("SaveFileConfig: %v", err)
	}
	data, err := os.ReadFile(ConfigPath())
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	if strings.Contains(string(data), "should-not-persist") {
		t.Fatalf("agent profile API key leaked into config.json: %s", data)
	}
	if !strings.Contains(string(data), `"accounts"`) || !strings.Contains(string(data), "provider-key") {
		t.Fatal("account credential should persist in accounts only")
	}
	if strings.Contains(string(data), "should-not-persist") {
		t.Fatal("profile credential leaked")
	}
}

func TestPresetConnectionsAreNotPersistedInNewConfig(t *testing.T) {
	defer setTestHome(t, t.TempDir())()
	cfg := DefaultFileConfig()
	if err := SaveFileConfig(cfg); err != nil {
		t.Fatal(err)
	}
	bytes, err := os.ReadFile(ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(bytes), "providers") || strings.Contains(string(bytes), "chatgpt") {
		t.Fatal("presets appeared as user-owned configuration")
	}
}

func TestLoadFileConfigRejectsRemovedProviderFormatWithoutWriting(t *testing.T) {
	tmpDir := t.TempDir()
	restore := setTestHome(t, tmpDir)
	defer restore()
	if err := os.MkdirAll(filepath.Dir(ConfigPath()), 0700); err != nil {
		t.Fatal(err)
	}
	raw := `{
  "active_provider": "deepseek",
  "providers": {
    "deepseek": {"api_key": "provider-key"}
  },
  "agents": {
    "active_profile": "test",
    "profiles": {
      "test": {
        "categories": {
          "default": {
            "provider": "deepseek",
            "api_key": "stale-profile-key",
            "model": "deepseek-v4-flash"
          }
        }
      }
    }
  }
}`
	if err := os.WriteFile(ConfigPath(), []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	prepared := PrepareStartup(CLIFlags{})
	if len(prepared.Config.Accounts) != 0 {
		t.Fatal("removed credential format was revived")
	}
	after, err := os.ReadFile(ConfigPath())
	if err != nil || string(after) != raw {
		t.Fatal("format rejection changed original data")
	}
}

func TestConfigPath(t *testing.T) {
	tmpDir := t.TempDir()
	restore := setTestHome(t, tmpDir)
	defer restore()

	path := ConfigPath()
	if path == "" {
		t.Fatal("ConfigPath returned empty")
	}
	if !filepath.IsAbs(path) {
		t.Errorf("ConfigPath should return absolute path, got %q", path)
	}
}

func TestHistoryPath(t *testing.T) {
	tmpDir := t.TempDir()
	restore := setTestHome(t, tmpDir)
	defer restore()

	// HistoryPath moved to the history package (history.DefaultPath).
	path := prompthistory.DefaultPath()
	if path == "" {
		t.Fatal("DefaultPath returned empty")
	}
}

func TestLocalHistorySettingsFileConfigRoundTrip(t *testing.T) {
	want := setting.LocalHistory{Enabled: "off", UseGitIgnore: "on", ExtraIgnorePatterns: []string{"vendor/"}, MaxFileSizeMB: 50, StorageBudgetMB: 512}
	var fc FileConfig
	ApplyAppSettingsToFileConfig(&fc, setting.App{LocalHistory: want})
	got := FileConfigToAppSettings(fc).LocalHistory
	if got.Enabled != want.Enabled || got.MaxFileSizeMB != want.MaxFileSizeMB || len(got.ExtraIgnorePatterns) != 1 || got.StorageBudgetMB != want.StorageBudgetMB {
		t.Fatalf("local history round trip=%+v", got)
	}
}

// Turn dumps copy the whole prompt to disk after every request; a long run
// wrote 65 MB of them by default.
func TestTurnLogsAreOptIn(t *testing.T) {
	var fc FileConfig
	if fc.IsTurnLogsEnabled() {
		t.Fatal("turn logs are enabled without an explicit setting")
	}
	on := true
	fc.TurnLogsEnabled = &on
	if !fc.IsTurnLogsEnabled() {
		t.Fatal("explicit turn_logs_enabled=true was ignored")
	}
}

func TestDisconnectSavedChatGPTKeepsAccountAndRejectsStaleSignOut(t *testing.T) {
	defer setTestHome(t, t.TempDir())()
	a := provider.Account{ID: "work", Label: "Personal", ProviderID: "chatgpt", Connection: provider.DefaultTemplates()["chatgpt"], OAuth: &provider.OAuthCredentials{AccessToken: "fixture"}}
	fc := FileConfig{Accounts: map[string]provider.Account{a.ID: a}}
	if err := SaveFileConfig(fc); err != nil {
		t.Fatal(err)
	}
	a = LoadFileConfig().Accounts[a.ID]
	application := &App{accounts: provider.NewAccountManager(fc.Accounts, nil)}
	signedOut := provider.CloneAccount(a)
	signedOut.OAuth = nil
	change := setting.AccountChange{ID: a.ID, ProviderID: a.ProviderID, Before: &a, After: &signedOut}
	if _, err := application.commitCoreAccount(change); err != nil {
		t.Fatal(err)
	}
	if got, ok := LoadFileConfig().Accounts[a.ID]; !ok || got.OAuth != nil || got.Label != a.Label || got.Connection.AuthType != provider.AuthChatGPT {
		t.Fatal("sign-out lost the account or retained its credentials")
	}
	if _, err := application.commitCoreAccount(setting.AccountChange{ID: a.ID, ProviderID: a.ProviderID, After: &signedOut}); err == nil {
		t.Fatal("accepted an unsigned new connection")
	}
	newer := provider.CloneAccount(a)
	newer.OAuth.AccessToken = "replacement"
	if _, err := application.commitCoreAccount(setting.AccountChange{ID: a.ID, ProviderID: a.ProviderID, Before: &signedOut, After: &newer}); err != nil {
		t.Fatal(err)
	}
	if _, err := application.commitCoreAccount(change); err == nil {
		t.Fatal("a stale sign-out cleared a new sign-in")
	}
	if got := LoadFileConfig().Accounts[a.ID]; got.OAuth == nil || got.OAuth.AccessToken != "replacement" {
		t.Fatal("replacement sign-in lost")
	}
}
