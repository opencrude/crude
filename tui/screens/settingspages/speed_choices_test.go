package settingspages

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"crude/agent/provider"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/setting"
)

func speedTestAccounts() map[string]provider.Account {
	account := func(id, standard string) provider.Account {
		return provider.Account{ID: id, ProviderID: "openai", Label: id, APIKey: "test",
			Connection: provider.Template{ProviderURL: "https://" + id + ".example.invalid/v1", APIStandard: standard, AuthType: provider.AuthProtocol}}
	}
	return map[string]provider.Account{
		"chat":      account("chat", "openai"),
		"responses": account("responses", "openai-responses"),
		"claude":    account("claude", "anthropic"),
	}
}

func optionLabels(options []ui.FormOption) []string {
	labels := make([]string, 0, len(options))
	for _, option := range options {
		labels = append(labels, option.Label)
	}
	return labels
}

// The Speed control offers only the speeds the role's account can send,
// follows an account change inside the same draft, never offers Priority
// beside Fast, and keeps a saved Priority choice visible as what it sends.
func TestAgentSpeedChoicesFollowTheAccount(t *testing.T) {
	app := setting.App{Accounts: speedTestAccounts(), Agents: setting.Agents{Categories: map[string]setting.Category{
		"default": {AccountID: "responses", Model: "main-model", ServiceTier: "priority"},
	}}}
	for _, width := range []int{80, 130} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			model := New(theme.DefaultDark(), app, nil)
			surface := NewSurface(theme.DefaultDark(), model)
			model.SelectCategory(catAgents)
			surface.agents.begin("role/default", false)
			speed := func() []string { return optionLabels(model.categories[catAgents].Form.Field(fieldServiceTier).Options) }

			if got, want := speed(), []string{"Account", "Standard", "Fast", "Ultrafast", "Flex", "Priority (Fast)"}; !slices.Equal(got, want) {
				t.Fatalf("Responses speeds = %v, want %v", got, want)
			}
			// Wide panes show every segment; narrow panes cycle the current one.
			painted := bufferPlain(paintAccountSurface(t, surface, width, 40))
			visible := "Priority (Fast)"
			if width >= 130 {
				visible = "Ultrafast"
			}
			if !strings.Contains(painted, "Speed") || !strings.Contains(painted, visible) || strings.Contains(painted, "Priority  ") {
				t.Fatalf("Responses speeds are not painted at %d columns:\n%s", width, painted)
			}

			model.SetValueForTest(catAgents, fieldConnection, "chat")
			if got, want := speed(), []string{"Account", "Standard", "Fast", "Flex", "Priority (Fast)"}; !slices.Equal(got, want) {
				t.Fatalf("Chat Completions speeds = %v, want %v", got, want)
			}
			model.SetValueForTest(catAgents, fieldServiceTier, "ultrafast")
			model.SetValueForTest(catAgents, fieldConnection, "claude")
			if got, want := speed(), []string{"Account", "Standard", "Fast", "Ultrafast (not offered)"}; !slices.Equal(got, want) {
				t.Fatalf("Anthropic speeds = %v, want %v", got, want)
			}
			if got := model.categories[catAgents].Form.Field(fieldServiceTier).Value.String(); got != "ultrafast" {
				t.Fatalf("account change silently changed the saved speed to %q", got)
			}
		})
	}
}

// The account's own Service tier list uses the same speed names: OpenAI's two
// names for Fast show once, Flex says it is slower, and a saved second name
// stays visible.
func TestAccountServiceTierUsesSpeedNames(t *testing.T) {
	responses := []string{"auto", "default", "flex", "priority", "fast", "ultrafast"}
	for _, tc := range []struct {
		name    string
		tiers   []string
		current string
		want    []string
	}{
		{"responses", responses, "", []string{"Auto (default)", "Standard", "Flex (slower, cheaper)", "Fast", "Ultrafast"}},
		{"saved priority", responses, "priority", []string{"Auto (default)", "Standard", "Flex (slower, cheaper)", "Fast (priority)", "Fast", "Ultrafast"}},
		{"gemini", []string{"standard", "flex", "priority"}, "", []string{"Standard (default)", "Flex (slower, cheaper)", "Fast"}},
		{"anthropic", []string{"auto", "standard_only", "fast"}, "", []string{"Auto (default)", "Standard", "Fast"}},
		{"chatgpt", []string{"standard", "priority", "ultrafast"}, "", []string{"Standard (default)", "Fast", "Ultrafast"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := optionLabels(serviceTierOptions(tc.tiers, tc.current)); !slices.Equal(got, tc.want) {
				t.Fatalf("labels = %v, want %v", got, tc.want)
			}
		})
	}
}

// A ChatGPT sign-in account serves Standard, Fast and Ultrafast. Its agents'
// Speed control offers exactly those, not only "Account", and its own Service
// tier list names them the same way.
func TestChatGPTAccountOffersPlanSpeeds(t *testing.T) {
	accounts := speedTestAccounts()
	accounts["chatgpt"] = provider.Account{ID: "chatgpt", ProviderID: "codex", Label: "ChatGPT",
		Connection: provider.Template{ProviderURL: "https://chatgpt.com/backend-api/codex", APIStandard: "codex", AuthType: provider.AuthChatGPT}}
	app := setting.App{Accounts: accounts, Agents: setting.Agents{Categories: map[string]setting.Category{
		"default": {AccountID: "chatgpt", Model: "main-model"},
	}}}
	model := New(theme.DefaultDark(), app, nil)
	surface := NewSurface(theme.DefaultDark(), model)
	model.SelectCategory(catAgents)
	surface.agents.begin("role/default", false)
	if got, want := optionLabels(model.categories[catAgents].Form.Field(fieldServiceTier).Options), []string{"Account", "Standard", "Fast", "Ultrafast", "Flex"}; !slices.Equal(got, want) {
		t.Fatalf("ChatGPT speeds = %v, want %v", got, want)
	}
	if painted := bufferPlain(paintAccountSurface(t, surface, 130, 40)); !strings.Contains(painted, "Ultrafast") {
		t.Fatalf("ChatGPT speeds are not painted:\n%s", painted)
	}
	tiers, known := provider.AccountServiceTiers(accounts["chatgpt"])
	if !known {
		t.Fatal("ChatGPT account tiers are unknown")
	}
	if got, want := optionLabels(serviceTierOptions(tiers, "")), []string{"Model default", "Standard", "Fast", "Flex (slower, cheaper)", "Ultrafast"}; !slices.Equal(got, want) {
		t.Fatalf("ChatGPT service tiers = %v, want %v", got, want)
	}
	model.setModelsForAccount("codex", "chatgpt", []setting.ModelEntry{{ID: "main-model", Tiers: &provider.ListedTiers{Offered: []string{"priority"}}}, {ID: "batch", Tiers: &provider.ListedTiers{Offered: []string{"flex"}}}})
	speed := func() []string { return optionLabels(model.categories[catAgents].Form.Field(fieldServiceTier).Options) }
	if got := speed(); !slices.Equal(got, []string{"Account", "Standard", "Fast"}) {
		t.Fatalf("listed interactive speeds: %v", got)
	}
	model.SetValueForTest(catAgents, fieldModel, "batch")
	if got := speed(); !slices.Equal(got, []string{"Account", "Standard", "Flex"}) {
		t.Fatalf("switched model speeds: %v", got)
	}
}
