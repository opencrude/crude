package viewmodel

import (
	"testing"

	"crude/agent/provider"
	"crude/types/setting"
)

// First setup asks for Errand's model only when Errand would otherwise run on
// Main Agent's model. A ChatGPT account already has a background model, so
// setup is done once Main Agent has a model.
func TestFirstSetupSkipsErrandOnAChatGPTAccount(t *testing.T) {
	app := func(account provider.Account, errand setting.Category) setting.App {
		return setting.App{
			Accounts: map[string]provider.Account{account.ID: account},
			Agents: setting.Agents{Categories: map[string]setting.Category{
				"default": {AccountID: account.ID, Model: "main-model"}, setting.ErrandRoleID: errand,
			}},
		}
	}
	chatgpt := provider.Account{ID: "gpt", ProviderID: "chatgpt", Connection: provider.DefaultTemplates()["chatgpt"]}
	other := provider.Account{ID: "other", ProviderID: "custom", Connection: provider.Template{APIStandard: "openai", ProviderURL: "https://example.invalid/v1"}}
	if errandNeedsModel(app(chatgpt, setting.Category{})) {
		t.Fatal("setup asks for an Errand model on a ChatGPT account")
	}
	if !errandNeedsModel(app(other, setting.Category{})) {
		t.Fatal("setup does not ask for an Errand model on another service")
	}
	if errandNeedsModel(app(other, setting.Category{Model: "chosen"})) {
		t.Fatal("setup asks again for a chosen Errand model")
	}
}
