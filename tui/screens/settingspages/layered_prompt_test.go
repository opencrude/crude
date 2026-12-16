package settingspages

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

func settingsPrompt(t *testing.T, result ui.EventResult) PromptMsg {
	t.Helper()
	if !result.Handled || result.Cmd == nil {
		t.Fatalf("expected handled settings prompt command: %+v", result)
	}
	msg, ok := result.Cmd().(PromptMsg)
	if !ok {
		t.Fatalf("command returned %T, want PromptMsg", result.Cmd())
	}
	return msg
}

func TestLayeredRemovalPromptsKeepCatalogMounted(t *testing.T) {
	for _, size := range []ui.Size{{W: 124, H: 28}, {W: 70, H: 18}} {
		settings := accountSettingsFixture()
		th := theme.DefaultDark()
		m := New(th, settings, nil)
		s := NewSurface(th, m)
		openAccounts(s)
		m.selectAccount("work")
		s.refreshForm()
		host := ui.NewHost(th, s)
		host.Resize(size.W, size.H)
		host.Layout()
		before := bufferPlain(paintAccountSurface(t, s, size.W, size.H))
		prompt := settingsPrompt(t, s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.remove"}))
		if prompt.Target != m || prompt.Kind != PromptRemoveAccount || !s.PromptRelevant(prompt) {
			t.Fatalf("size=%+v wrong prompt: %+v", size, prompt)
		}
		host.MarkLayout()
		host.Layout()
		buf := surface.NewCellBuffer(size.W, size.H)
		host.Paint(buf)
		after := bufferPlain(buf)
		for _, label := range []string{"Search accounts", "Work", "[ Edit ]", "[ Remove ]"} {
			if !strings.Contains(after, label) {
				t.Fatalf("size=%+v missing %q while prompt is pending:\n%s", size, label, after)
			}
		}
		if before != after || strings.Contains(after, "Keep account") || strings.Contains(after, "Remove Work?") {
			t.Fatalf("size=%+v prompt replaced the catalog inline:\nbefore:\n%s\nafter:\n%s", size, before, after)
		}
		if len(m.accounts) != len(settings.Accounts) {
			t.Fatal("requesting removal changed the accounts")
		}
	}
}

func TestLayeredPromptRejectsStaleRemovalAndRequiresPayload(t *testing.T) {
	th := theme.DefaultDark()
	settings := accountSettingsFixture()
	m := New(th, settings, nil)
	s := NewSurface(th, m)
	openAccounts(s)
	m.selectAccount("work")
	s.refreshForm()
	account := settingsPrompt(t, s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.remove"}))
	if account.ID != "work" || account.Label != "Work" || !s.PromptRelevant(account) {
		t.Fatalf("account prompt not relevant: %+v", account)
	}
	if res := s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.confirm-remove"}); res.Cmd != nil {
		t.Fatal("account removed without a prompt payload")
	}
	if res := s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.confirm-remove", Payload: "home"}); res.Cmd != nil {
		t.Fatal("different account ID was accepted for the selected account")
	}
	m.selectAccount("home")
	if s.PromptRelevant(account) {
		t.Fatal("old account selection accepted a queued prompt")
	}
	m.selectAccount("work")
	changed := m.accounts["work"]
	changed.Label = "Updated"
	m.accounts["work"] = changed
	if s.PromptRelevant(account) {
		t.Fatal("modified account preimage accepted a queued prompt")
	}
	m.accounts["work"] = settings.Accounts["work"]
	m.accountBusy = true
	if s.PromptRelevant(account) {
		t.Fatal("busy settings accepted an account prompt")
	}
	m.accountBusy = false
	replacement := NewSurface(th, New(th, settings, nil))
	if replacement.PromptRelevant(account) {
		t.Fatal("replaced settings owner accepted the old prompt")
	}
	if !s.PromptRelevant(account) {
		t.Fatal("unchanged account prompt became stale")
	}
	request := s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.confirm-remove", Payload: account.ID})
	if request.Cmd == nil {
		t.Fatal("accepted account removal did not request persistence")
	}
	change, ok := request.Cmd().(AccountChangeMsg)
	if !ok || change.Target != m || change.Change.ID != "work" || change.Change.Before == nil || change.Change.After != nil || len(m.accounts) != 2 {
		t.Fatalf("account changed before acknowledgement: %+v", change)
	}
	m.accountBusy = false
}

func TestLayeredDirtyEditorBackAndEscDiscard(t *testing.T) {
	th := theme.DefaultDark()
	m := New(th, accountSettingsFixture(), nil)
	s := NewSurface(th, m)
	openAccounts(s)
	edit := func() {
		s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.edit"})
		m.SetValueForTest(catAccounts, fieldAccountLabel, "Unsaved edit")
		s.refreshForm()
	}
	// Back and Esc are cancel: they discard the editor without asking.
	for _, action := range []string{"settings.account.cancel-edit", "form.cancel"} {
		edit()
		result := s.HandleAction(ui.EventContext{}, ui.Action{ID: action})
		if result.Cmd != nil || m.accountEditor != nil || m.accounts["work"].Label != "Work" {
			t.Fatalf("%s did not discard the account editor: %+v", action, result)
		}
	}
	// An open account edit is work no automatic save carries.
	edit()
	if !s.Unfinished() || s.unfinishedEditor() != "The account changes are not saved." {
		t.Fatalf("account edit is not unfinished work: %q", s.unfinishedEditor())
	}
}
func TestInvalidEditorBackDiscardsWithoutSubmitting(t *testing.T) {
	th := theme.DefaultDark()
	m := New(th, accountSettingsFixture(), nil)
	s := NewSurface(th, m)
	openAccounts(s)
	s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.edit"})
	m.SetValueForTest(catAccounts, fieldAccountLabel, "")
	res := s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.commit"})
	if res.Cmd != nil || m.accountEditor == nil {
		t.Fatalf("invalid account was submitted or its editor closed: %+v", res)
	}
	if field := m.categories[catAccounts].Form.Field(fieldAccountLabel); field == nil || len(field.Errors) == 0 {
		t.Fatal("validation error is not attached to the account name field")
	}
	if res := s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.cancel-edit"}); res.Cmd != nil || m.accountEditor != nil {
		t.Fatalf("Back from an invalid editor did not discard it: %+v", res)
	}
	if m.accounts["work"].Label != "Work" {
		t.Fatal("discarded edit reached the account")
	}
}
func TestPreferenceCloseDoesNotPromptForPendingAutosave(t *testing.T) {
	m := New(theme.DefaultDark(), accountSettingsFixture(), nil)
	m.SelectCategory(catAppearance)
	s := NewSurface(theme.DefaultDark(), m)
	m.SetValueForTest(catAppearance, "preset", "light")
	res := s.RequestClose()
	if res.Cmd == nil {
		t.Fatal("could not request close")
	}
	if msg, ok := res.Cmd().(CancelMsg); !ok || msg.Target != m || !m.SaveDue() {
		t.Fatal("close either asked about a preference draft or dropped the edit")
	}
}

func TestDirtyEditorEscDiscardsFromHost(t *testing.T) {
	th := theme.DefaultDark()
	m := New(th, accountSettingsFixture(), nil)
	s := NewSurface(th, m)
	openAccounts(s)
	s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.edit"})
	m.SetValueForTest(catAccounts, fieldAccountLabel, "Unsaved edit")
	host := ui.NewHost(th, s)
	host.Resize(70, 18)
	host.Layout()
	host.Focus(WorkspaceSettingsEditorBarID)
	host.Handle(tea.KeyPressMsg{Code: tea.KeyEsc})
	if m.accountEditor != nil || m.accounts["work"].Label != "Work" {
		t.Fatal("Esc did not discard the dirty editor")
	}
}
func TestLayeredDiscardPromptRejectsChangedDraft(t *testing.T) {
	th := theme.DefaultDark()
	m := New(th, accountSettingsFixture(), nil)
	s := NewSurface(th, m)
	openAccounts(s)
	s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.edit"})
	m.SetValueForTest(catAccounts, fieldAccountLabel, "Proposed")
	prompt := settingsPrompt(t, s.RequestClose())
	if !s.PromptRelevant(prompt) {
		t.Fatal("unchanged account draft was rejected")
	}
	m.SetValueForTest(catAccounts, fieldAccountLabel, "Later result")
	if s.PromptRelevant(prompt) {
		t.Fatal("prompt could discard a newer account draft")
	}
	s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.discard.confirm", Payload: prompt})
	if m.accountEditor == nil {
		t.Fatal("stale confirmation discarded the newer draft")
	}
}
