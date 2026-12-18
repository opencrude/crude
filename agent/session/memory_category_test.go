package session

import (
	"testing"

	"crude/internal/providersim"
	"crude/types/setting"
)

func TestSessionMemorySettingsMatchJobAfterThinkingEdit(t *testing.T) {
	server := newRequestCapture(t, "done")
	cfg := modelAttributionConfig(server.BaseURL(providersim.Chat), "main-model")
	cfg.Agents.Profiles["default"].Categories[CategoryErrand] = CategoryConfig{Model: "errand-model"}
	s, err := NewWithSessionDir("", cfg, t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	settings := s.SettingsSnapshot()
	settings.SessionOverrides[CategoryMemory] = setting.Category{ThinkingEffort: "medium"}
	if err := s.HandleSettingsSave(settings); err != nil {
		t.Fatal(err)
	}
	complete, err := s.memoryCompleter()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := complete(t.Context(), "Extract memory", "observations"); err != nil {
		t.Fatal(err)
	}
	request, ok := server.Last()
	if !ok || request.Model != "errand-model" {
		t.Fatalf("memory request model = %q, want errand-model", request.Model)
	}
	row := s.SettingsSnapshot().Agents.Categories[CategoryMemory]
	if row.Model != request.Model || row.AccountID != "account" || row.ThinkingEffort != "medium" {
		t.Fatalf("memory request uses %s, session shows %s/%s (%s)", request.Model, row.AccountID, row.Model, row.ThinkingEffort)
	}
}

func TestGetMemoryCategoryInheritsErrandByDefault(t *testing.T) {
	cfg := &Config{Agents: AgentsConfig{
		Profiles: map[string]ProfileConfig{"default": {Categories: map[string]CategoryConfig{
			CategoryDefault: {AccountID: "openai-account", Model: "main-model"},
			CategoryErrand:  {AccountID: "errand-account", Model: "errand-model", ThinkingEffort: "high", ServiceTier: "fast", Instructions: "Errand tools and prompt", AllowedTools: []string{"execute_command"}},
		}}},
	}}
	got := cfg.MemoryCategory()
	if got.Model != "errand-model" || got.AccountID != "errand-account" || got.ThinkingEffort != "" || got.ServiceTier != "" || got.Instructions != "" || len(got.AllowedTools) != 0 {
		t.Fatalf("memory category = %+v, want only the Errand binding", got)
	}
}

func TestGetMemoryCategoryUsesProfileOverride(t *testing.T) {
	cfg := &Config{Agents: AgentsConfig{
		Profiles: map[string]ProfileConfig{"default": {Categories: map[string]CategoryConfig{
			CategoryDefault: {AccountID: "openai-account", Model: "gpt-5.6"},
			CategoryMemory:  {AccountID: "anthropic-account", Model: "claude-sonnet-4"},
		}}},
	}}
	got := cfg.MemoryCategory()
	if got.Model != "claude-sonnet-4" || got.AccountID != "anthropic-account" {
		t.Fatalf("memory category = %+v, want anthropic claude-sonnet-4", got)
	}
}
