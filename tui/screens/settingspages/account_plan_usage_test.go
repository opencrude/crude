package settingspages

import (
	"strings"
	"testing"
	"time"

	"crude/agent/provider"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/accounting"
	"crude/types/setting"
)

func planAccountModel(t *testing.T, accounts map[string]provider.Account) *Model {
	t.Helper()
	m := New(theme.DefaultDark(), setting.App{Accounts: accounts}, []setting.ProviderPreset{chatgptPreset()})
	m.SelectCategory(catAccounts)
	return m
}

func signedInChatGPT(id string) provider.Account {
	return provider.Account{ID: id, ProviderID: "chatgpt", Label: "Personal", Connection: provider.DefaultTemplates()["chatgpt"],
		OAuth: &provider.OAuthCredentials{AccessToken: "AT", AccountID: "acct"}}
}

// A late plan usage result for an editor that was closed or replaced must not
// fill the next editor.
func TestPlanUsageResultForClosedEditorIsIgnored(t *testing.T) {
	m := planAccountModel(t, map[string]provider.Account{"cg": signedInChatGPT("cg")})
	m.selectAccount("cg")
	if err := m.beginAccountEdit(false, ""); err != nil {
		t.Fatal(err)
	}
	read := m.readPlanUsage()
	if read == nil {
		t.Fatal("a saved signed-in ChatGPT account does not read plan usage")
	}
	request := read().(PlanUsageRequestMsg)
	m.cancelAccountEdit()
	if err := m.beginAccountEdit(false, ""); err != nil {
		t.Fatal(err)
	}
	m.Update(PlanUsageResultMsg{Target: m, AccountID: request.AccountID, Generation: request.Generation,
		Usage: accounting.PlanUsage{Plan: "pro", Windows: []accounting.PlanWindow{{UsedPercent: 77, Minutes: 300}}}})
	if got := m.value(catAccounts, fieldPlanSummary); !strings.Contains(got, "Reading plan usage") {
		t.Fatalf("a stale result reached the new editor: %q", got)
	}
	if m.planUsage.usage != nil {
		t.Fatal("a stale result was stored")
	}
}

// Plan usage belongs to the saved sign-in: a new sign-in in the editor is
// not read until it is saved, and a key without a usage API has no plan rows.
func TestPlanUsageNeedsTheSavedChatGPTSignIn(t *testing.T) {
	m := planAccountModel(t, map[string]provider.Account{
		"cg":  signedInChatGPT("cg"),
		"key": {ID: "key", ProviderID: "openai", Label: "Key", APIKey: "sk", Connection: provider.DefaultTemplates()["openai"]},
	})
	m.selectAccount("cg")
	if err := m.beginAccountEdit(false, ""); err != nil {
		t.Fatal(err)
	}
	m.setChatGPTAuth("cg", &provider.OAuthCredentials{AccessToken: "NEW"}, "")
	if m.readPlanUsage() != nil {
		t.Fatal("an unsaved sign-in was used to read plan usage")
	}
	if got := m.value(catAccounts, fieldPlanSummary); got != "Save the account to see its usage." {
		t.Fatalf("plan row = %q", got)
	}
	if buttons := strings.Join(NewSurface(theme.DefaultDark(), m).accountAuthBar.ButtonLabelsForTest(), " "); strings.Contains(buttons, "Refresh usage") {
		t.Fatalf("unsaved sign-in offered plan actions: %q", buttons)
	}
	m.cancelAccountEdit()

	m.selectAccount("key")
	if err := m.beginAccountEdit(false, ""); err != nil {
		t.Fatal(err)
	}
	if m.categories[catAccounts].Form.Field(fieldPlanSummary) != nil || m.readPlanUsage() != nil {
		t.Fatal("an API-key account shows plan usage")
	}
}

// The rows name each window by its length and its reset time, and the reset
// a confirmation spends is the one that expires first.
func TestPlanUsageRowsAndResetChoice(t *testing.T) {
	m := planAccountModel(t, map[string]provider.Account{"cg": signedInChatGPT("cg")})
	m.selectAccount("cg")
	if err := m.beginAccountEdit(false, ""); err != nil {
		t.Fatal(err)
	}
	request := m.readPlanUsage()().(PlanUsageRequestMsg)
	now := time.Now()
	m.Update(PlanUsageResultMsg{Target: m, AccountID: "cg", Generation: request.Generation, Usage: accounting.PlanUsage{
		Plan: "pro", LimitReached: true, ReadAt: now,
		Windows: []accounting.PlanWindow{{UsedPercent: 100, Minutes: 300, ResetsAt: now.Add(time.Hour)}, {UsedPercent: 60, Minutes: 10080, ResetsAt: now.Add(100 * time.Hour)}},
		Limits:  []accounting.PlanLimit{{Name: "Codex Spark", Windows: []accounting.PlanWindow{{UsedPercent: 5, Minutes: 300}}}},
		Credits: &accounting.PlanCredits{Unlimited: true},
		Resets: accounting.PlanResets{Known: true, Available: 2, Offers: []accounting.PlanResetOffer{
			{ID: "later", ExpiresAt: now.Add(200 * time.Hour)}, {ID: "sooner", ExpiresAt: now.Add(50 * time.Hour)}}},
	}})
	for id, want := range map[string]string{
		fieldPlanSummary: "Pro 200 · limit reached · read at",
		"plan-window-0":  "0% left · resets ", // "at" today, "on" after midnight
		"plan-window-1":  "40% left · resets on",
		"plan-limit-0-0": "5-hour: 95% left",
		fieldPlanCredits: "Unlimited",
		fieldPlanResets:  "2 available · next expires on",
	} {
		if got := m.value(catAccounts, id); !strings.Contains(got, want) {
			t.Errorf("%s = %q, want %q", id, got, want)
		}
	}
	weekly := m.categories[catAccounts].Form.Field("plan-window-1")
	if weekly.Label != "Weekly limit" {
		t.Errorf("weekly window label = %q", weekly.Label)
	}
	// The bar must show the same remaining share as the caption.
	if weekly.Progress == nil || *weekly.Progress != (ui.FieldProgress{Done: 40, Total: 100}) {
		t.Errorf("weekly window progress = %+v", weekly.Progress)
	}
	prompt, ok := m.planResetPrompt()
	if !ok || prompt.OfferID != "sooner" || prompt.Available != 2 {
		t.Fatalf("reset choice = %+v, %v", prompt, ok)
	}
	// A confirmation for a reset the editor no longer offers spends nothing.
	stale := prompt
	stale.OfferID = "later"
	if m.redeemPlanReset(stale) != nil {
		t.Fatal("a stale confirmation spent a reset")
	}
	m.SetValueForTest(catAccounts, fieldPlanOffer, "later")
	chosen, ok := m.planResetPrompt()
	if !ok || chosen.OfferID != "later" || chosen.First || m.redeemPlanReset(prompt) != nil {
		t.Fatalf("changed reset did not invalidate the old confirmation: %+v", chosen)
	}
	cmd := m.redeemPlanReset(chosen)
	if cmd == nil || cmd().(PlanResetRequestMsg).OfferID != "later" || m.redeemPlanReset(chosen) != nil {
		t.Fatal("selected reset was not dispatched exactly once")
	}
}

// A failed refresh keeps the last usage on screen and states the problem on
// the Plan row; it does not replace the numbers with an empty state.
func TestPlanUsageFailedRefreshKeepsLastUsage(t *testing.T) {
	m := planAccountModel(t, map[string]provider.Account{"cg": signedInChatGPT("cg")})
	m.selectAccount("cg")
	if err := m.beginAccountEdit(false, ""); err != nil {
		t.Fatal(err)
	}
	first := m.readPlanUsage()().(PlanUsageRequestMsg)
	m.Update(PlanUsageResultMsg{Target: m, AccountID: "cg", Generation: first.Generation, Usage: accounting.PlanUsage{
		Plan: "plus", ReadAt: time.Now(), Windows: []accounting.PlanWindow{{UsedPercent: 42, Minutes: 300}}}})
	again := m.readPlanUsage()().(PlanUsageRequestMsg)
	// A refresh keeps every row and marks each value with the activity dot.
	for _, id := range []string{fieldPlanSummary, "plan-window-0"} {
		if field := m.categories[catAccounts].Form.Field(id); field == nil || !field.Loading {
			t.Fatalf("%s does not show that it reads: %+v", id, field)
		}
	}
	if got := m.value(catAccounts, "plan-window-0"); got != "58% left" {
		t.Fatalf("a refresh hid the last usage: %q", got)
	}
	const problem = "Could not reach the account. Check the network and try again."
	m.Update(PlanUsageResultMsg{Target: m, AccountID: "cg", Generation: again.Generation, Problem: problem})
	if got := m.value(catAccounts, "plan-window-0"); got != "58% left" {
		t.Fatalf("the last usage was dropped: %q", got)
	}
	if errs := m.categories[catAccounts].Form.Field(fieldPlanSummary).Errors; len(errs) != 1 || errs[0] != problem {
		t.Fatalf("the problem is not stated: %v", errs)
	}
}

func TestPlanLimitsKeepResetTimesOnPhones(t *testing.T) {
	m := planAccountModel(t, map[string]provider.Account{"cg": signedInChatGPT("cg")})
	th := theme.DefaultDark()
	s := NewSurface(th, m)
	host := ui.NewHost(th, s)
	s.SetFocusHandler(func(id ui.ComponentID) { host.Focus(id) })
	host.Resize(38, 17)
	host.Layout()
	open := s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.edit"})
	request := open.Cmd().(PlanUsageRequestMsg)
	now := time.Now()
	reset := now.Add(72 * time.Hour)
	m.Update(PlanUsageResultMsg{Target: m, AccountID: request.AccountID, Generation: request.Generation, Usage: accounting.PlanUsage{
		Plan: "self_serve_business_prolite", Windows: []accounting.PlanWindow{{Minutes: 10080, UsedPercent: 23, ResetsAt: reset}},
		Monthly: &accounting.PlanSpend{Unit: "credits", Used: "25", Limit: "100", Remaining: "75", RemainingPercent: 75, ResetsAt: reset}}})
	s.SetModel(m)
	host.MarkLayout()
	for _, width := range []int{38, 30, 90, 36} {
		host.Resize(width, 17)
		host.Layout()
		for id, want := range map[string]string{"plan-window-0": "77% left", "plan-monthly": "75 credits left."} {
			if !s.form.FocusField(id) {
				t.Fatal(id)
			}
			host.MarkLayout()
			host.Layout()
			buf := newTestBuffer(width, 17)
			host.Paint(buf)
			text := bufferPlain(buf)
			flat := strings.Join(strings.Fields(text), "")
			if !strings.Contains(flat, strings.ReplaceAll(want, " ", "")) || !strings.Contains(flat, reset.Format("15:04")) {
				t.Fatalf("%d: incomplete %s:\n%s", width, id, text)
			}
		}
	}
}

// While the account is read, the rows stay on the page and each value has
// the shared activity dot in front of it: on the first read and on Refresh.
func TestPlanUsageReadKeepsEveryRowBehindActivityDots(t *testing.T) {
	m := planAccountModel(t, map[string]provider.Account{"cg": signedInChatGPT("cg")})
	th := theme.DefaultDark()
	s := NewSurface(th, m)
	host := ui.NewHost(th, s)
	s.SetFocusHandler(func(id ui.ComponentID) { host.Focus(id) })
	host.Resize(100, 30)
	host.Layout()
	open := s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.edit"})
	request := open.Cmd().(PlanUsageRequestMsg)
	dot := ui.ActivityDot(0)
	paint := func() []string {
		t.Helper()
		s.SetModel(m)
		host.MarkLayout()
		host.Layout()
		buf := newTestBuffer(100, 30)
		host.Paint(buf)
		return strings.Split(bufferPlain(buf), "\n")
	}
	row := func(lines []string, label string) string {
		for _, line := range lines {
			// Skip the "Plan usage" separator rule.
			if strings.HasPrefix(strings.TrimSpace(line), label) && !strings.Contains(line, "──") {
				return line
			}
		}
		return ""
	}
	if !s.NeedsAnimation() {
		t.Fatal("a plan read does not animate its dots")
	}
	lines := paint()
	for _, label := range []string{"Plan", "Usage limits", "Credits", "Usage resets"} {
		line := row(lines, label)
		if !strings.Contains(line, dot+" Reading") {
			t.Fatalf("first read row %q has no dot before its value: %q", label, line)
		}
	}
	if row(lines, "[ Manage in ChatGPT ]") == "" {
		t.Fatal("the first read hides Manage in ChatGPT")
	}
	m.Update(PlanUsageResultMsg{Target: m, AccountID: request.AccountID, Generation: request.Generation, Usage: accounting.PlanUsage{
		Plan: "plus", ReadAt: time.Now(), Windows: []accounting.PlanWindow{{UsedPercent: 42, Minutes: 300}},
		Credits: &accounting.PlanCredits{HasCredits: false}, Resets: accounting.PlanResets{Known: true}}})
	lines = paint()
	if line := row(lines, "5-hour limit"); !strings.Contains(line, "58% left") || strings.Contains(line, dot) {
		t.Fatalf("settled row = %q", line)
	}
	if s.NeedsAnimation() {
		t.Fatal("a settled page keeps animating")
	}
	m.readPlanUsage()
	lines = paint()
	for label, value := range map[string]string{"5-hour limit": "58% left", "Credits": "None available", "Plan": "Plus"} {
		line := row(lines, label)
		if !strings.Contains(line, dot) || !strings.Contains(line, value) || strings.Index(line, dot) > strings.Index(line, value) {
			t.Fatalf("refresh row %q lost its value or dot: %q", label, line)
		}
	}
}

func TestPlanUsageShowsOnlySavedMeterAccounts(t *testing.T) {
	for _, id := range []string{"deepseek", "acp-kimi-code"} {
		a := provider.Account{ID: id, ProviderID: id, Label: "Work", Connection: provider.DefaultTemplates()[id]}
		if a.Connection.AuthType != provider.AuthNone {
			a.APIKey = "stored"
		}
		m := planAccountModel(t, map[string]provider.Account{id: a})
		m.selectAccount(id)
		if err := m.beginAccountEdit(false, ""); err != nil {
			t.Fatal(err)
		}
		read := m.readPlanUsage()
		if read == nil {
			t.Fatalf("no saved usage read for %s", id)
		}
		if m.categories[catAccounts].Form.Field("plan-manage") != nil || m.categories[catAccounts].Form.Field(fieldPlanResets) != nil {
			t.Fatal("an unrelated service inherited ChatGPT controls")
		}
		req := read().(PlanUsageRequestMsg)
		m.Update(PlanUsageResultMsg{Target: m, AccountID: id, Generation: req.Generation, Usage: accounting.PlanUsage{ReadAt: time.Now(), Meters: []accounting.PlanMeter{{Name: "Balance", Remaining: "0.30", Unit: "USD"}}}})
		if !strings.Contains(m.value(catAccounts, "plan-meter-0"), "$0.30") || m.categories[catAccounts].Form.Field("plan-manage") != nil {
			t.Fatalf("missing balance for %s", id)
		}
		m.accountEditor.draft.Connection.ProviderURL = "https://other.invalid"
		if m.readPlanUsage() != nil {
			t.Fatal("read from an unsaved endpoint")
		}
	}
}

func TestPlanAmountKeepsReportedMoneyExact(t *testing.T) {
	for _, tc := range [][3]string{
		{"12.5", "USD", "$12.50"}, {"0", "USD", "$0.00"}, {"-3.456", "EUR", "−€3.46"}, {"0.3", "CNY", "¥0.30"},
		{"0.0123", "USD", "$0.0123"}, {"0.00000042", "USD", "$0.00000042"},
		{"90071992547409931.07", "USD", "$90071992547409931.07"},
		{"1200", "requests", "1200 requests"}, {"1/3", "USD", "1/3 USD"}, {"1e9", "USD", "1e9 USD"}, {"", "USD", "USD"},
	} {
		if got := PlanAmount(tc[0], tc[1]); got != tc[2] {
			t.Errorf("%s %s = %q, want %q", tc[0], tc[1], got, tc[2])
		}
	}
}
