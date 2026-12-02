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
// not read until it is saved, and an API-key account has no plan rows.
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
	if got := m.value(catAccounts, fieldPlanSummary); got != "Save the account to see its plan usage." {
		t.Fatalf("plan row = %q", got)
	}
	if buttons := strings.Join(NewSurface(theme.DefaultDark(), m).accountAuthBar.ButtonLabelsForTest(), " "); !strings.Contains(buttons, "Refresh usage") {
		t.Fatalf("plan actions are missing: %q", buttons)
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
		fieldPlanSummary: "Pro · limit reached · read at",
		"plan-window-0":  "100% used · resets ", // "at" today, "on" after midnight
		"plan-window-1":  "60% used · resets on",
		"plan-limit-0-0": "5-hour: 5% used",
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
	// The used share is drawn by the shared progress bar, not by text.
	if weekly.Progress == nil || *weekly.Progress != (ui.FieldProgress{Done: 60, Total: 100}) {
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
	if got := m.value(catAccounts, fieldPlanSummary); !strings.Contains(got, "reading…") {
		t.Fatalf("a refresh does not say it reads: %q", got)
	}
	const problem = "Could not reach the account. Check the network and try again."
	m.Update(PlanUsageResultMsg{Target: m, AccountID: "cg", Generation: again.Generation, Problem: problem})
	if got := m.value(catAccounts, "plan-window-0"); got != "42% used" {
		t.Fatalf("the last usage was dropped: %q", got)
	}
	if errs := m.categories[catAccounts].Form.Field(fieldPlanSummary).Errors; len(errs) != 1 || errs[0] != problem {
		t.Fatalf("the problem is not stated: %v", errs)
	}
}
