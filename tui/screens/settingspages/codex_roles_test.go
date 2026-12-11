package settingspages

import (
	"strings"
	"testing"

	"crude/agent/provider"
	"crude/tui/theme"
	"crude/types/setting"
)

// With a ChatGPT account, the background agents use the models the Codex
// client uses for the same work, and Settings names them as the ChatGPT
// default. Agents that do their own coding keep Main Agent's model.
func TestChatGPTAccountShowsItsBackgroundDefaults(t *testing.T) {
	cfg := setting.App{
		Accounts: map[string]provider.Account{
			"gpt": {ID: "gpt", ProviderID: "chatgpt", Label: "ChatGPT", Connection: provider.DefaultTemplates()["chatgpt"]},
		},
		Agents: setting.Agents{Categories: map[string]setting.Category{
			"default": {AccountID: "gpt", Model: "gpt-6.2-sol"}, "researcher": {}, "crafter": {}, setting.ErrandRoleID: {},
		}},
	}
	m := New(theme.DefaultDark(), cfg, nil)
	s := NewSurface(theme.DefaultDark(), m)
	for _, tc := range []struct{ key, model string }{
		{"role/researcher", "gpt-6.2-sol · Main Agent"},
		{"role/errand", provider.CodexBackgroundModel + " · " + setting.CodexRoleDefaultName},
		{"role/memory", provider.CodexBackgroundModel + " · Errand"},
		{"role/auto-review", provider.CodexAutoReviewModel + " · " + setting.CodexRoleDefaultName},
	} {
		openAgent(s, tc.key)
		if got := s.agents.draft.Field(fieldModel).Placeholder; got != tc.model {
			t.Errorf("%s model = %q, want %q", tc.key, got, tc.model)
		}
		s.agents.back()
	}
	rows := bufferPlain(paintAccountSurface(t, s, 180, 40))
	for _, want := range []string{provider.CodexBackgroundModel + " · " + setting.CodexRoleDefaultName, provider.CodexAutoReviewModel + " · " + setting.CodexRoleDefaultName} {
		if !strings.Contains(rows, want) {
			t.Fatalf("the agent list does not show %q:\n%s", want, rows)
		}
	}

	// A model the user chose wins over the ChatGPT default.
	cfg.Agents.Categories[setting.ErrandRoleID] = setting.Category{Model: "gpt-6.2-astra"}
	s = NewSurface(theme.DefaultDark(), New(theme.DefaultDark(), cfg, nil))
	openAgent(s, "role/memory")
	if got := s.agents.draft.Field(fieldModel).Placeholder; got != "gpt-6.2-astra · Errand" {
		t.Fatalf("Memory Agent does not follow the chosen Errand model: %q", got)
	}
}
