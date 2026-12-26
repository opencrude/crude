package settingspages

import (
	"testing"

	"crude/agent/provider"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/setting"
)

func TestAgentAccountRequestsLeaveKeysAndConsentToTheUser(t *testing.T) {
	m := New(theme.DefaultDark(), accountSettingsFixture(), []setting.ProviderPreset{{ID: "openrouter", Name: "OpenRouter"}})
	s := NewSurface(theme.DefaultDark(), m)
	m.SelectCategory(catAccounts)
	s.refreshForm()

	// A request that could move a saved or typed key is refused before any
	// editor opens.
	for name, r := range map[string]AccountRequest{
		"hidden address":  {Action: "add", Connection: "openai", URL: "https://example.com/v1"},
		"no connection":   {Action: "add", URL: "https://example.com/v1"},
		"saved address":   {Action: "edit", ID: "work", URL: "https://example.com/v1"},
		"saved sign-in":   {Action: "edit", ID: "work", Connection: "custom"},
		"unknown account": {Action: "remove", ID: "nobody"},
		"unknown action":  {Action: "save", ID: "work"},
	} {
		if _, err := s.OpenAccountRequest(r); err == nil || m.accountEditor != nil {
			t.Fatalf("%s: accepted (%v)", name, err)
		}
	}

	result, err := s.OpenAccountRequest(AccountRequest{Action: "add", Connection: "custom", Name: "Team server", URL: "http://localhost:11434/v1"})
	if err != nil {
		t.Fatal(err)
	}
	edit := m.accountEditor
	if edit == nil || !edit.requested || edit.draft.Label != "Team server" || edit.draft.Connection.ProviderURL != "http://localhost:11434/v1" || edit.draft.APIKey != "" {
		t.Fatalf("editor was not filled: %+v", edit)
	}
	if result.Cmd != nil {
		if msg, saved := result.Cmd().(AccountChangeMsg); saved {
			t.Fatalf("the request saved an account: %+v", msg)
		}
	}
	m.storeAccountForm()
	if m.accountEditor.draft.Label != "Team server" || m.accountEditor.draft.Connection.ProviderURL != "http://localhost:11434/v1" || len(m.accounts) != 2 {
		t.Fatal("the filled values did not stay in the editor")
	}

	// The user's unfinished editor is not replaced.
	if _, err := s.OpenAccountRequest(AccountRequest{Action: "edit", ID: "work"}); err == nil || m.accountEditor != edit {
		t.Fatal("an unfinished editor was replaced")
	}
	s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.cancel-edit"})
	m.cancelAccountEdit()
	s.refreshForm()

	before := provider.CloneAccount(m.accounts["work"])
	result, err = s.OpenAccountRequest(AccountRequest{Action: "remove", ID: "work"})
	if err != nil || result.Cmd == nil {
		t.Fatal(err)
	}
	prompt, ok := result.Cmd().(PromptMsg)
	if !ok || prompt.Kind != PromptRemoveAccount || prompt.ID != "work" || !prompt.Requested || !s.PromptRelevant(prompt) {
		t.Fatalf("removal did not ask the user: %+v", prompt)
	}
	if _, kept := m.accounts["work"]; !kept || m.accounts["work"].APIKey != before.APIKey {
		t.Fatal("the request changed the account")
	}
}
