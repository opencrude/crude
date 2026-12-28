package settingspages

import (
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/agent/provider"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/setting"
)

func chatgptPreset() setting.ProviderPreset {
	return setting.ProviderPreset{ID: "chatgpt", Name: "OpenAI (ChatGPT subscription)", StandardID: "codex"}
}

func TestChatGPTFormShowsSignInWhenNoOAuth(t *testing.T) {
	m := New(theme.DefaultDark(), setting.App{

		Accounts: map[string]provider.Account{"cg": {ID: "cg", ProviderID: "chatgpt", Label: "Personal", Connection: provider.DefaultTemplates()["chatgpt"]}},
	}, []setting.ProviderPreset{chatgptPreset()})
	if err := m.beginAccountEdit(false, ""); err != nil {
		t.Fatal(err)
	}

	if f := m.categories[catAccounts].Form.Field(fieldAPIKey); f != nil {
		t.Errorf("chatgpt form must not show an API-key field")
	}
	status := m.value(catAccounts, "chatgpt-status")
	if status != "Not signed in" {
		t.Errorf("status = %q, want 'Not signed in'", status)
	}
	m.SelectCategory(catAccounts)
	buttons := strings.Join(NewSurface(theme.DefaultDark(), m).accountAuthBar.ButtonLabelsForTest(), " ")
	if !strings.Contains(buttons, "Sign in with ChatGPT") || strings.Contains(buttons, "Disconnect") {
		t.Errorf("sign-in controls = %q", buttons)
	}
}

func TestChatGPTFormShowsSignOutWhenSignedIn(t *testing.T) {
	m := New(theme.DefaultDark(), setting.App{

		Accounts: map[string]provider.Account{"cg": {ID: "cg", ProviderID: "chatgpt", Label: "Personal", OAuth: &provider.OAuthCredentials{AccessToken: "AT", Email: "u@example.com"}, Connection: provider.DefaultTemplates()["chatgpt"]}},
	}, []setting.ProviderPreset{chatgptPreset()})
	if err := m.beginAccountEdit(false, ""); err != nil {
		t.Fatal(err)
	}

	if status := m.value(catAccounts, "chatgpt-status"); status != "Sign-in stored" {
		t.Errorf("status = %q", status)
	}
	m.SelectCategory(catAccounts)
	buttons := strings.Join(NewSurface(theme.DefaultDark(), m).accountAuthBar.ButtonLabelsForTest(), " ")
	if !strings.Contains(buttons, "Disconnect") || !strings.Contains(buttons, "Reconnect") {
		t.Errorf("connected account controls = %q", buttons)
	}
}

func TestSwitchToChatGPTRebuildsFormWithAuthRows(t *testing.T) {
	m := New(theme.DefaultDark(), setting.App{

		Accounts: map[string]provider.Account{"router": {ID: "router", ProviderID: "openrouter", Label: "Work", Connection: provider.DefaultTemplates()["openrouter"]}, "cg": {ID: "cg", ProviderID: "chatgpt", Label: "Personal", OAuth: &provider.OAuthCredentials{AccessToken: "AT", AccountID: "acct_1"}, Connection: provider.DefaultTemplates()["chatgpt"]}},
	}, []setting.ProviderPreset{{ID: "openrouter", Name: "OpenRouter"}, chatgptPreset()})

	// Selecting a connection opens that account's own authentication rows.
	m.selectAccount("cg")
	if err := m.beginAccountEdit(false, ""); err != nil {
		t.Fatal(err)
	}
	if f := m.categories[catAccounts].Form.Field(fieldAPIKey); f != nil {
		t.Errorf("chatgpt form must not show an API-key field after switch")
	}
	if buttons := strings.Join(NewSurface(theme.DefaultDark(), m).accountAuthBar.ButtonLabelsForTest(), " "); !strings.Contains(buttons, "Disconnect") {
		t.Errorf("chatgpt actions not shown after selecting account: %q", buttons)
	}
	if status := m.value(catAccounts, "chatgpt-status"); status != "Sign-in stored" {
		t.Errorf("status = %q", status)
	}
}

func TestSetChatGPTAuthSwapsRowsAndPreservesOAuthOnCollect(t *testing.T) {
	m := New(theme.DefaultDark(), setting.App{

		Accounts: map[string]provider.Account{"cg": {ID: "cg", ProviderID: "chatgpt", Label: "Personal", Connection: provider.DefaultTemplates()["chatgpt"]}},
	}, []setting.ProviderPreset{chatgptPreset()})
	if err := m.beginAccountEdit(false, ""); err != nil {
		t.Fatal(err)
	}

	_, generation := m.SignInRequest()
	updated, _ := m.Update(ChatGPTSignInResultMsg{AccountID: "cg", Generation: generation, Creds: &provider.OAuthCredentials{AccessToken: "AT", Email: "a@b.com"}})
	m = &updated

	if status := m.value(catAccounts, "chatgpt-status"); status != "Signed in" {
		t.Errorf("status = %q", status)
	}
	if buttons := strings.Join(NewSurface(theme.DefaultDark(), m).accountAuthBar.ButtonLabelsForTest(), " "); !strings.Contains(buttons, "Disconnect") {
		t.Errorf("disconnect action missing after sign-in: %q", buttons)
	}

	// OAuth stays in the editor until the account change is confirmed.
	got := m.accountEditor.draft
	if got.OAuth == nil || got.OAuth.Email != "a@b.com" {
		t.Errorf("OAuth not preserved on account: %+v", got.OAuth)
	}
	if m.AppSettings().Accounts["cg"].OAuth != nil {
		t.Fatal("unconfirmed login changed saved accounts")
	}

	// Sign-out clears OAuth and swaps back to the sign-in button.
	_, generation = m.SignInRequest()
	updated, _ = m.Update(ChatGPTSignOutMsg{AccountID: "cg", Generation: generation})
	m = &updated
	if got := m.accountEditor.draft.OAuth; got != nil {
		t.Errorf("OAuth should be nil after sign-out: %+v", got)
	}
	if status := m.value(catAccounts, "chatgpt-status"); status != "Not signed in" {
		t.Errorf("status = %q after sign-out", status)
	}
	if buttons := strings.Join(NewSurface(theme.DefaultDark(), m).accountAuthBar.ButtonLabelsForTest(), " "); !strings.Contains(buttons, "Sign in") {
		t.Errorf("sign-in action missing after disconnect: %q", buttons)
	}
}

func TestChatGPTSignInErrorShownOnStatusRow(t *testing.T) {
	m := New(theme.DefaultDark(), setting.App{

		Accounts: map[string]provider.Account{"cg": {ID: "cg", ProviderID: "chatgpt", Label: "Personal", Connection: provider.DefaultTemplates()["chatgpt"]}},
	}, []setting.ProviderPreset{chatgptPreset()})
	if err := m.beginAccountEdit(false, ""); err != nil {
		t.Fatal(err)
	}

	_, generation := m.SignInRequest()
	updated, _ := m.Update(ChatGPTSignInResultMsg{AccountID: "cg", Generation: generation, Err: &provider.ChatGPTSignInError{Fatal: true, Msg: "authorization denied"}})
	m = &updated
	f := m.categories[catAccounts].Form.Field("chatgpt-status")
	if f == nil || len(f.Errors) == 0 || f.Errors[0] != "authorization denied" {
		t.Errorf("status errors = %#v", f)
	}
	if buttons := strings.Join(NewSurface(theme.DefaultDark(), m).accountAuthBar.ButtonLabelsForTest(), " "); !strings.Contains(buttons, "Sign in") {
		t.Errorf("sign-in action missing after failure: %q", buttons)
	}
}

func TestChatGPTSignInActionIsPaintedButton(t *testing.T) {
	th := theme.DefaultDark()
	model := New(th, setting.App{

		Accounts: map[string]provider.Account{"cg": {ID: "cg", ProviderID: "chatgpt", Label: "Personal", Connection: provider.DefaultTemplates()["chatgpt"]}},
	}, []setting.ProviderPreset{chatgptPreset()})
	if err := model.beginAccountEdit(false, ""); err != nil {
		t.Fatal(err)
	}
	surfaceRoot := NewSurface(th, model)
	frame := ui.NewWindowFrameWidget(th, "settings-frame", ui.FrameWindow, "Settings", surfaceRoot, nil, true, 90, 36)
	surfaceRoot.SetFocusHandler(frame.Focus)
	host := frame.Host()
	host.Resize(90, 36)
	host.Layout()

	model.SelectCategory(catAccounts)
	surfaceRoot.refreshForm()
	host.Layout()
	host.MarkLayout()
	host.Layout()
	buf := newTestBuffer(90, 36)
	host.Paint(buf)
	if !strings.Contains(bufferPlain(buf), "Sign in") {
		t.Fatalf("sign-in button not painted:\n%s", bufferPlain(buf))
	}
}

func TestChatGPTDisconnectWaitsForUpdate(t *testing.T) {
	m := planAccountModel(t, map[string]provider.Account{"cg": signedInChatGPT("cg")})
	s := NewSurface(theme.DefaultDark(), m)
	s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.edit"})
	out := s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.chatgpt.signout"})
	m.Update(out.Cmd())
	s.SetModel(m)
	if !s.accountEditorBar.ActionEnabled("settings.account.commit") || m.accounts["cg"].OAuth == nil || m.value(catAccounts, "chatgpt-status") != "Ready to disconnect" {
		t.Fatal("sign-out must be staged and possible to save")
	}
	change, err := m.accountEditChange()
	if err != nil || !change.DisconnectsChatGPT() {
		t.Fatalf("could not sign out: %v", err)
	}
	m.cancelAccountEdit()
	if m.accounts["cg"].OAuth == nil {
		t.Fatal("cancelling removed the sign-in")
	}
}

// The browser step is the last one: Crude saves the account by itself. Other
// edits of a saved account are neither saved nor lost.
func TestSignInSavesTheAccount(t *testing.T) {
	signIn := func(m *Model, s *WorkspaceSettingsSurface) tea.Cmd {
		id, generation := m.SignInRequest()
		result := ChatGPTSignInResultMsg{Target: m, AccountID: id, Generation: generation, Creds: &provider.OAuthCredentials{AccessToken: "AT", RefreshToken: "RT", Email: "u@example.com"}}
		m.Update(result)
		s.SetModel(m)
		return s.FinishSignIn(result)
	}
	newAccount := func() (*Model, *WorkspaceSettingsSurface) {
		m := newTestModel(t, setting.App{})
		m.SelectPage(PageAccounts)
		s := NewSurface(theme.DefaultDark(), m)
		s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.begin-add"})
		if !m.chooseAccountConnection("chatgpt") {
			t.Fatal("ChatGPT is not offered")
		}
		return m, s
	}
	m, s := newAccount()
	cmd := signIn(m, s)
	if cmd == nil {
		t.Fatalf("the new account still waits for Add account: %s", m.accountError)
	}
	change, ok := cmd().(AccountChangeMsg)
	if !ok || change.Change.After == nil || change.Change.After.OAuth == nil || change.Change.After.OAuth.AccessToken != "AT" {
		t.Fatalf("change = %#v", change)
	}

	saved := *change.Change.After
	saved.OAuth = nil
	for name, edit := range map[string]bool{"reconnect": false, "with another edit": true} {
		m := newTestModel(t, setting.App{Accounts: map[string]provider.Account{saved.ID: saved}})
		m.SelectPage(PageAccounts)
		s := NewSurface(theme.DefaultDark(), m)
		m.selectAccount(saved.ID)
		s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.edit"})
		if edit {
			m.SetValueForTest(catAccounts, fieldAccountLabel, "Not finished")
		}
		save := signIn(m, s)
		if save == nil {
			t.Fatalf("%s: the sign-in still waits: %s", name, m.accountError)
		}
		change := save().(AccountChangeMsg).Change
		if change.Before == nil || change.After.OAuth.AccessToken != "AT" || change.After.Label != saved.Label {
			t.Fatalf("%s: change = %+v", name, change)
		}
		m.Update(AccountChangeResultMsg{Target: m, Change: change, Settings: setting.App{Accounts: map[string]provider.Account{saved.ID: *change.After}}})
		if open := m.accountEditor != nil; open != edit {
			t.Fatalf("%s: editor open = %v", name, open)
		}
		if edit {
			rest, err := m.accountEditChange()
			if err != nil || rest.After.Label != "Not finished" || rest.Before.OAuth == nil {
				t.Fatalf("the other edit was lost: %+v %v", rest, err)
			}
		}
	}

	m, s = newAccount()
	id, generation := m.SignInRequest()
	if s.FinishSignIn(ChatGPTSignInResultMsg{Target: m, AccountID: id, Generation: generation, Err: errors.New("stopped")}) != nil {
		t.Fatal("a failed sign-in saved an account")
	}
}
