package settingspages

import (
	"crude/agent/provider"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/setting"
	"strings"
	"testing"
)

func TestAccountsReplaceProvidersAndOwnCompleteConnection(t *testing.T) {
	m := New(theme.DefaultDark(), accountSettingsFixture(), nil)
	s := NewSurface(theme.DefaultDark(), m)
	for _, item := range m.CategoryItems() {
		if item.Label == "Providers" {
			t.Fatal("Providers remains in Settings navigation")
		}
	}
	m.SelectCategory(catAccounts)
	m.selectAccount("work")
	s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.edit"})
	form := m.categories[catAccounts].Form
	for _, id := range []string{accountFieldEndpoint, accountFieldAuthType, accountFieldHeaders, accountFieldProtocol, fieldDialTimeout, fieldExtraBody} {
		if form.Field(id) == nil {
			t.Fatalf("unified account editor omitted %s", id)
		}
	}
	if form.Field(accountConnectPrefix+"openai") != nil || form.Field(fieldModel) != nil {
		t.Fatal("existing account has preset/model selector")
	}
	for _, field := range form.Fields() {
		if strings.Contains(field.ID, "override") {
			t.Fatal("account retained template override controls")
		}
	}
	m.SetValueForTest(catAccounts, accountFieldEndpoint, "https://lab.example/v1")
	m.SetValueForTest(catAccounts, accountFieldAuthType, provider.AuthCustomHeader)
	m.SetValueForTest(catAccounts, accountFieldAuthHeader, "X-Lab-Key")
	m.SetValueForTest(catAccounts, fieldAPIKey, "new-key")
	m.SetValueForTest(catAccounts, accountFieldHeaders, "X-Trace: enabled")
	m.SetValueForTest(catAccounts, accountFieldProtocol, "anthropic")
	change, err := m.accountEditChange()
	if err != nil {
		t.Fatal(err)
	}
	c := change.After.Connection
	if c.ProviderURL != "https://lab.example/v1" || c.AuthType != provider.AuthCustomHeader || c.AuthHeader != "X-Lab-Key" || c.APIStandard != "anthropic" || c.Headers["X-Trace"] != "enabled" {
		t.Fatal("unified fields did not commit one account connection")
	}
	if m.accounts["home"].APIKey != "home-secret" || m.accounts["work"].Connection.ProviderURL == c.ProviderURL {
		t.Fatal("draft altered saved account or neighbour")
	}
}

func TestNewAccountPresetIsCopyNotInheritance(t *testing.T) {
	m := New(theme.DefaultDark(), setting.App{}, nil)
	s := NewSurface(theme.DefaultDark(), m)
	openAccounts(s)
	s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.begin-add"})
	if m.accountEditor == nil || len(m.accounts) != 0 {
		t.Fatal("new account modified saved catalog")
	}
	s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.connect", Payload: accountConnectPrefix + "deepseek"})
	if got := m.value(catAccounts, accountFieldEndpoint); got != "https://api.deepseek.com/v1" {
		t.Fatalf("preset endpoint=%s", got)
	}
	m.SetValueForTest(catAccounts, fieldAccountLabel, "My DeepSeek")
	m.SetValueForTest(catAccounts, fieldAPIKey, "test-key")
	change, err := m.accountEditChange()
	if err != nil {
		t.Fatal(err)
	}
	if change.Before != nil || change.After == nil || change.After.Label != "My DeepSeek" || change.After.Connection.ProviderURL != "https://api.deepseek.com/v1" {
		t.Fatal("new account did not own preset copy")
	}
	change.After.Connection.ProviderURL = "https://edited.example/v1"
	if provider.DefaultTemplates()["deepseek"].ProviderURL == change.After.Connection.ProviderURL {
		t.Fatal("editing account changed immutable seed")
	}
}

func TestAccountEndpointExplainsWhatToChangeWithoutRepeatingCredentials(t *testing.T) {
	m := New(theme.DefaultDark(), accountSettingsFixture(), nil)
	s := NewSurface(theme.DefaultDark(), m)
	m.SelectCategory(catAccounts)
	m.selectAccount("work")
	s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.edit"})
	before := m.accounts["work"].Connection.ProviderURL
	for _, tt := range []struct{ endpoint, want string }{
		{"example.test", "Enter a full URL that starts with https:// or http://."},
		{"https://user:fixture-secret@example.test", "Remove the user name and password from the URL."},
		{"https://example.test/#docs", "Remove the part of the URL that starts with #."},
	} {
		m.SetValueForTest(catAccounts, accountFieldEndpoint, tt.endpoint)
		if result := s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.commit"}); result.Cmd != nil {
			t.Fatal("account editor sent a save with an invalid endpoint")
		}
		field := m.categories[catAccounts].Form.Field(accountFieldEndpoint)
		if len(field.Errors) != 1 || field.Errors[0] != tt.want || m.accounts["work"].Connection.ProviderURL != before {
			t.Fatalf("want safe instruction without changing the saved account: %v", field.Errors)
		}
	}
}

func TestAccountClonePreservesConnectionButNeverCredentials(t *testing.T) {
	settings := accountSettingsFixture()
	source := settings.Accounts["work"]
	source.Connection.ProviderURL = "https://custom.example/v1"
	source.Connection.Headers = map[string]string{"X-Team": "alpha"}
	source.OAuth = &provider.OAuthCredentials{AccessToken: "private-token"}
	settings.Accounts["work"] = source
	m := New(theme.DefaultDark(), settings, nil)
	s := NewSurface(theme.DefaultDark(), m)
	m.SelectCategory(catAccounts)
	m.selectAccount("work")
	s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.clone"})
	if m.accountEditor == nil {
		t.Fatal("Clone did not open a draft")
	}
	draft := m.accountEditor.draft
	if draft.ID == source.ID || draft.ID == "" || draft.APIKey != "" || draft.OAuth != nil || draft.Connection.ProviderURL != source.Connection.ProviderURL {
		t.Fatal("Clone lost custom config or copied credentials/identity")
	}
	draft.Connection.Headers["X-Team"] = "changed"
	if m.accounts["work"].Connection.Headers["X-Team"] != "alpha" {
		t.Fatal("clone connection aliases source")
	}
}
