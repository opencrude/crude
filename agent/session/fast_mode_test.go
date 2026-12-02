package session

import (
	"path/filepath"
	"testing"

	"crude/agent/provider"
	"crude/types/setting"
)

// The snapshot describes what the configured connection can request, not what
// a provider may subsequently report as the served tier.
func TestSpeedSnapshotFollowsEffectiveConnection(t *testing.T) {
	tests := []struct {
		name, protocol, accountTier, roleTier string
		want                                  setting.Speed
		wantWireTier                          string
	}{
		{"default", "openai", "", "", setting.Speed{}, ""},
		{"role fast", "openai", "", "fast", setting.Speed{Tier: "fast"}, "fast"},
		{"account fast", "openai-responses", "fast", "", setting.Speed{Tier: "fast"}, "fast"},
		{"role overrides account", "openai", "fast", "standard", setting.Speed{}, "default"},
		// OpenAI renamed Priority processing to Fast mode; both names send the same speed.
		{"account priority is fast", "openai", "priority", "", setting.Speed{Tier: "fast"}, "priority"},
		{"role priority is fast", "openai-responses", "", "priority", setting.Speed{Tier: "fast"}, "priority"},
		{"anthropic fast mode", "anthropic", "", "fast", setting.Speed{Tier: "fast"}, "fast"},
		{"gemini fast is priority", "gemini", "", "fast", setting.Speed{Tier: "fast"}, "priority"},
		// ChatGPT plans serve Fast as priority and Ultrafast; Standard is explicit.
		{"codex fast is priority", "codex", "", "fast", setting.Speed{Tier: "fast"}, "priority"},
		{"codex ultrafast", "codex", "", "ultrafast", setting.Speed{Tier: "ultrafast"}, "ultrafast"},
		{"codex account fast", "codex", "priority", "", setting.Speed{Tier: "fast"}, "priority"},
		{"codex standard overrides account", "codex", "ultrafast", "standard", setting.Speed{Tier: "standard"}, "default"},
		{"codex flex", "codex", "", "flex", setting.Speed{Tier: "flex"}, "flex"},
		{"responses ultrafast", "openai-responses", "", "ultrafast", setting.Speed{Tier: "ultrafast"}, "ultrafast"},
		{"account ultrafast", "openai-responses", "ultrafast", "", setting.Speed{Tier: "ultrafast"}, "ultrafast"},
		// Chat Completions has no Ultrafast; the account's tier stays in effect.
		{"chat ultrafast unsupported", "openai", "fast", "ultrafast", setting.Speed{Tier: "ultrafast", State: setting.SpeedUnsupported}, "fast"},
		{"anthropic ultrafast unsupported", "anthropic", "", "ultrafast", setting.Speed{Tier: "ultrafast", State: setting.SpeedUnsupported}, ""},
		{"openai flex", "openai", "", "flex", setting.Speed{Tier: "flex"}, "flex"},
		{"anthropic flex unsupported", "anthropic", "", "flex", setting.Speed{Tier: "flex", State: setting.SpeedUnsupported}, ""},
		{"auto is ordinary speed", "openai", "auto", "", setting.Speed{}, "auto"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cfg := modelAttributionConfig("https://example.invalid/v1", "m")
			account := cfg.Accounts["account"]
			account.Connection.APIStandard = test.protocol
			account.Connection.Protocol = &provider.ProtocolSettings{ServiceTier: test.accountTier}
			cfg.Accounts["account"] = account
			profile := cfg.Agents.Profiles["default"]
			main := profile.Categories[CategoryDefault]
			main.ServiceTier = test.roleTier
			profile.Categories[CategoryDefault] = main
			cfg.Agents.Profiles["default"] = profile

			if got := ConfigToSettings(cfg).Speed; got != test.want {
				t.Fatalf("speed projection = %+v, want %+v", got, test.want)
			}
			p, err := cfg.providerForCategory(cfg.ActiveDefaultCategory())
			if err != nil {
				t.Fatal(err)
			}
			if got := p.ProtocolSettings().ServiceTier; got != test.wantWireTier {
				t.Fatalf("next request tier = %q, want %q", got, test.wantWireTier)
			}
		})
	}
}

func TestSpeedSnapshotUsesSelectedRootAndMissingConnection(t *testing.T) {
	cfg := modelAttributionConfig("https://example.invalid/v1", "main")
	profile := cfg.Agents.Profiles["default"]
	profile.Categories[CategoryCrafter] = CategoryConfig{AccountID: "account", Model: "other", ServiceTier: "fast"}
	cfg.Agents.Profiles["default"] = profile
	cfg.SelectedAgent = CategoryCrafter
	if got := ConfigToSettings(cfg); got.Model != "other" || got.Speed != (setting.Speed{Tier: "fast"}) {
		t.Fatalf("selected root projection = %+v", got)
	}
	account := cfg.Accounts["account"]
	account.Connection.ProviderURL = "not-an-endpoint"
	cfg.Accounts["account"] = account
	if got := ConfigToSettings(cfg).Speed; got != (setting.Speed{Tier: "fast", State: setting.SpeedUnavailable}) {
		t.Fatalf("invalid connection was represented as fast: %q", got)
	}
	delete(cfg.Accounts, "account")
	if got := ConfigToSettings(cfg).Speed; got != (setting.Speed{Tier: "fast", State: setting.SpeedUnavailable}) {
		t.Fatalf("missing connection was represented as fast: %q", got)
	}
}

func TestInvalidAccountFastConnectionIsUnavailable(t *testing.T) {
	cfg := modelAttributionConfig("https://example.invalid/v1", "main")
	account := cfg.Accounts["account"]
	account.Connection.Protocol = &provider.ProtocolSettings{ServiceTier: "fast"}
	account.Connection.ProviderURL = "not-an-endpoint"
	cfg.Accounts["account"] = account
	if got := ConfigToSettings(cfg).Speed; got != (setting.Speed{Tier: "fast", State: setting.SpeedUnavailable}) {
		t.Fatalf("invalid fast account connection = %q", got)
	}
}

func TestFastModeOverrideSurvivesSessionResume(t *testing.T) {
	home := t.TempDir()
	cfg := testConfig()
	s, err := NewWithSessionDir("", cfg, home, home)
	if err != nil {
		t.Fatal(err)
	}
	settings := s.SettingsSnapshot()
	settings.SessionOverrides = map[string]setting.Category{CategoryDefault: {ServiceTier: "fast"}}
	if err := s.HandleSettingsSave(settings); err != nil {
		t.Fatal(err)
	}
	if got := s.SettingsSnapshot().Speed; got != (setting.Speed{Tier: "fast"}) {
		t.Fatalf("saved fast mode = %q", got)
	}
	id := s.SessionID()
	s.msgs = []provider.ChatMessage{provider.NewTextMessage("user", "Keep this session")}
	s.Close()
	resumed, err := ResumeSessionWithDir(filepath.Join(home, id+".db"), cfg, home, home)
	if err != nil {
		t.Fatal(err)
	}
	defer resumed.Close()
	if got := resumed.SettingsSnapshot(); got.Speed != (setting.Speed{Tier: "fast"}) || got.SessionOverrides[CategoryDefault].ServiceTier != "fast" {
		t.Fatalf("resumed settings lost fast mode: %+v", got)
	}
}
