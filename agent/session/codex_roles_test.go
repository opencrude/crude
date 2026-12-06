package session

import (
	"testing"

	"crude/agent/provider"
	"crude/types/setting"
)

// Adding a ChatGPT account is enough to run Errand, the Memory Agent and Auto
// Review: each uses the model the Codex client uses for the same work until
// the user chooses another. Accounts of other services keep inheritance.
func TestChatGPTAccountConfiguresBackgroundRoles(t *testing.T) {
	cfg := &Config{
		Accounts: map[string]provider.Account{
			"gpt":   {ID: "gpt", ProviderID: "chatgpt", Label: "ChatGPT", Connection: provider.DefaultTemplates()["chatgpt"]},
			"other": {ID: "other", ProviderID: "custom", Label: "Other", Connection: provider.Template{APIStandard: "openai", ProviderURL: "https://example.invalid/v1"}},
		},
		Agents: DefaultAgentsConfig(),
	}
	profile := cfg.Agents.Profiles["default"]
	profile.Categories[CategoryDefault] = CategoryConfig{AccountID: "gpt", Model: "gpt-6.2-sol"}
	cfg.Agents.Profiles["default"] = profile

	if got := cfg.CategoryConfig(CategoryErrand); got.AccountID != "gpt" || got.Model != provider.CodexBackgroundModel {
		t.Fatalf("Errand = %s/%s, want the ChatGPT background model", got.AccountID, got.Model)
	}
	if got := cfg.MemoryCategory(); got.AccountID != "gpt" || got.Model != provider.CodexBackgroundModel {
		t.Fatalf("Memory Agent = %s/%s, want the ChatGPT background model", got.AccountID, got.Model)
	}
	if got := cfg.CategoryConfig("researcher"); got.Model != "gpt-6.2-sol" {
		t.Fatalf("Researcher = %s, want Main Agent's model", got.Model)
	}

	cfg.Safety.AutoPermission = setting.AutoPermission{Enabled: "on"}
	s, err := NewWithSessionDir("codex-roles", cfg, t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.mu.Lock()
	review := s.permissionReviewSettingsLocked()
	s.mu.Unlock()
	if review.AccountID != "gpt" || review.Model != provider.CodexAutoReviewModel {
		t.Fatalf("Auto Review = %s/%s, want the Codex review model", review.AccountID, review.Model)
	}

	// A chosen model wins, and another service keeps Main Agent's model.
	errand := profile.Categories[CategoryErrand]
	errand.Model = "gpt-6.2-astra"
	profile.Categories[CategoryErrand] = errand
	if got := cfg.CategoryConfig(CategoryErrand); got.Model != "gpt-6.2-astra" {
		t.Fatalf("chosen Errand model = %s", got.Model)
	}
	profile.Categories[CategoryDefault] = CategoryConfig{AccountID: "other", Model: "main-model"}
	errand.Model = ""
	profile.Categories[CategoryErrand] = errand
	if got := cfg.CategoryConfig(CategoryErrand); got.AccountID != "other" || got.Model != "main-model" {
		t.Fatalf("Errand on another service = %s/%s, want Main Agent's", got.AccountID, got.Model)
	}
}
