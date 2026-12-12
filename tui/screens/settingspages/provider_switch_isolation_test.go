package settingspages

import (
	"testing"

	"crude/agent/provider"
	"crude/tui/theme"
	"crude/types/setting"
)

// TestAccountEditDoesNotCorruptOtherAccountConnection reproduces the reported
// cross-connection corruption with the current account-owned transport model.
func TestAccountEditDoesNotCorruptOtherAccountConnection(t *testing.T) {
	th := theme.DefaultDark()
	model := New(th, setting.App{
		Accounts: map[string]provider.Account{
			"ocg": {ID: "ocg", ProviderID: "deepseek", Label: "DeepSeek", Connection: provider.Template{Name: "DeepSeek", ProviderURL: "https://api.deepseek.com/v1", APIStandard: "openai", AuthType: provider.AuthProtocol}},
			"cg":  {ID: "cg", ProviderID: "chatgpt", Label: "Work", Connection: provider.DefaultTemplates()["chatgpt"]},
		},
	}, []setting.ProviderPreset{
		{ID: "deepseek", Name: "DeepSeek", BaseURL: "https://api.deepseek.com/v1", StandardID: "openai"},
		chatgptPreset(),
	})

	// Editing the ChatGPT account must not switch or mutate DeepSeek's connection.
	model.selectAccount("cg")
	if err := model.beginAccountEdit(false, ""); err != nil {
		t.Fatal(err)
	}

	// Sign in. Update mutates the model in place (the popup HandleEvent keeps
	// the same pointer so form onChanged closures stay valid).
	_, generation := model.SignInRequest()
	_, _ = model.Update(ChatGPTSignInResultMsg{AccountID: "cg", Generation: generation, Creds: &provider.OAuthCredentials{AccessToken: "AT", Email: "u@example.com"}})

	// Save.
	got := model.AppSettings()

	ocg := got.Accounts["ocg"].Connection
	if ocg.ProviderURL != "https://api.deepseek.com/v1" {
		t.Errorf("DeepSeek account ProviderURL = %q, want deepseek URL", ocg.ProviderURL)
	}
	if ocg.APIStandard != "openai" {
		t.Errorf("DeepSeek account APIStandard = %q, want openai", ocg.APIStandard)
	}
	// Preferences cannot commit the still-unconfirmed account edit.
	if got.Accounts["cg"].OAuth != nil || model.accountEditor.draft.OAuth == nil || model.accountEditor.draft.OAuth.Email != "u@example.com" {
		t.Fatal("provider switch committed or discarded an account draft")
	}
}
