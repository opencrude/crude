package setting

import (
	"testing"

	"crude/agent/provider"
)

// When Errand has a model, its helpers work without more setup. The person can
// still turn one off, and a heavy Main Agent model starts nothing.
func TestAutoReviewIsOnWhenErrandHasAModel(t *testing.T) {
	key := provider.Account{ID: "key", ProviderID: "openai", APIKey: "x"}
	chatgpt := provider.Account{ID: "yek", ProviderID: "chatgpt", OAuth: &provider.OAuthCredentials{AccessToken: "x"}}
	for _, c := range []struct {
		name          string
		account       provider.Account
		main, errand  Category
		stored, shown string
	}{
		{"no model of its own", key, Category{AccountID: "key", Model: "large"}, Category{}, "", ""},
		{"a chosen model", key, Category{AccountID: "key", Model: "large"}, Category{AccountID: "key", Model: "small"}, "", "on"},
		{"a chosen model, turned off", key, Category{AccountID: "key", Model: "large"}, Category{AccountID: "key", Model: "small"}, "off", "off"},
		{"a removed account", key, Category{AccountID: "key", Model: "large"}, Category{AccountID: "gone", Model: "small"}, "", ""},
		{"a ChatGPT sign-in", chatgpt, Category{AccountID: "yek", Model: "large"}, Category{}, "", "on"},
	} {
		app := App{Accounts: map[string]provider.Account{c.account.ID: c.account}, Agents: Agents{Categories: map[string]Category{"default": c.main, ErrandRoleID: c.errand}}}
		app.Safety.AutoPermission.Enabled = c.stored
		ApplyAppDefaults(&app)
		if got := app.Safety.AutoPermission.Enabled; got != c.shown {
			t.Errorf("%s: Auto Review is %q, want %q", c.name, got, c.shown)
		}
	}
}
