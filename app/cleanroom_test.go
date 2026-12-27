package app

import (
	"encoding/json"
	"strings"
	"testing"

	"crude/agent/cleanroom"
	"crude/agent/provider"
	"crude/agent/session"
	"crude/types/setting"
)

func TestGuestConfigHoldsOnlyGrantedAccountsWithoutCredentials(t *testing.T) {
	host := DefaultFileConfig()
	host.Accounts = map[string]provider.Account{
		"main": {ID: "main", ProviderID: "openai", Label: "Main", APIKey: "sk-main-secret", Connection: provider.Template{
			Name: "OpenAI", ProviderURL: "https://api.openai.com/v1", APIStandard: "openai", AuthType: provider.AuthProtocol,
			Headers: map[string]string{"X-Org-Token": "org-secret"},
		}},
		"chatgpt": {ID: "chatgpt", ProviderID: "chatgpt", Label: "ChatGPT", OAuth: &provider.OAuthCredentials{AccessToken: "real-access", RefreshToken: "real-refresh"}, Connection: provider.Template{
			Name: "ChatGPT", ProviderURL: "https://chatgpt.com/backend-api/codex", APIStandard: "codex", AuthType: provider.AuthChatGPT,
		}},
		"other": {ID: "other", ProviderID: "anthropic", Label: "Other", APIKey: "sk-other-secret", Connection: provider.Template{
			Name: "Anthropic", ProviderURL: "https://api.anthropic.com", APIStandard: "anthropic", AuthType: provider.AuthProtocol,
		}},
	}
	agents := session.DefaultAgentsConfig()
	profile := agents.Profiles["default"]
	profile.Categories[session.CategoryDefault] = session.CategoryConfig{AccountID: "other", Model: "claude"}
	agents.Profiles["default"] = profile
	host.Agents = &agents
	enabled := true
	host.TurnLogsEnabled = &enabled
	grant := cleanroom.Grant{Accounts: []string{"main", "chatgpt"}, Bases: map[string]string{
		"main":    "http://127.0.0.1:47011/r/aaaa",
		"chatgpt": "http://127.0.0.1:47011/r/bbbb",
	}}
	data, err := guestConfig(host, grant)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, secret := range []string{"sk-main-secret", "org-secret", "real-access", "real-refresh", "sk-other-secret", "api.openai.com", "api.anthropic.com"} {
		if strings.Contains(text, secret) {
			t.Errorf("the clean room configuration holds %q", secret)
		}
	}
	var guest FileConfig
	if err := json.Unmarshal(data, &guest); err != nil {
		t.Fatal(err)
	}
	if len(guest.Accounts) != 2 {
		t.Fatalf("accounts = %v", guest.Accounts)
	}
	main := guest.Accounts["main"]
	if main.Connection.ProviderURL != grant.Bases["main"] || main.Connection.AuthType != provider.AuthNone || main.APIKey != "" {
		t.Fatalf("main = %+v", main)
	}
	if chatgpt := guest.Accounts["chatgpt"]; chatgpt.Connection.AuthType != provider.AuthChatGPT || chatgpt.OAuth == nil || chatgpt.OAuth.RefreshToken != "" {
		t.Fatalf("chatgpt = %+v", chatgpt)
	}
	settings := FileConfigToAppSettings(guest)
	if got := settings.Agents.Categories[session.CategoryDefault].AccountID; got != "main" {
		t.Fatalf("the clean room's main agent uses %q", got)
	}
	if guest.IsTurnLogsEnabled() || guest.Network != nil || guest.Capabilities != nil {
		t.Fatalf("host-only settings reached the clean room: %+v", guest)
	}
	if settings.Updates.Mode != setting.UpdatesOff {
		t.Fatalf("updates = %+v", settings.Updates)
	}
}

func TestGuestConfigRefusesAgentProgramsAndMissingAccounts(t *testing.T) {
	host := DefaultFileConfig()
	host.Accounts = map[string]provider.Account{
		"agent": {ID: "agent", Label: "Codex CLI", Connection: provider.Template{Name: "Codex CLI", ProviderURL: "acp:codex-acp", APIStandard: provider.AgentProtocolID, AuthType: provider.AuthNone}},
	}
	if _, err := guestConfig(host, cleanroom.Grant{Accounts: []string{"agent"}, Bases: map[string]string{"agent": "http://127.0.0.1:1/r/x"}}); err == nil {
		t.Fatal("an agent program account went into a clean room")
	}
	if _, err := guestConfig(host, cleanroom.Grant{Accounts: []string{"gone"}}); err == nil {
		t.Fatal("a removed account went into a clean room")
	}
}
