package app

import (
	"crude/agent/provider"
	"crude/types/setting"
	"crude/workspace"
	"errors"
	"reflect"
	"testing"
)

func TestOpenRouterRuleDurableChangeRejectsStaleAccount(t *testing.T) {
	defer setTestHome(t, t.TempDir())()
	account := provider.Account{ID: "route", ProviderID: "openrouter", Label: "Research", APIKey: "stored", Connection: provider.DefaultTemplates()["openrouter"]}
	fc := FileConfig{Accounts: map[string]provider.Account{account.ID: account}}
	if err := SaveFileConfig(fc); err != nil {
		t.Fatal(err)
	}
	a, err := New(Opts{FC: LoadFileConfig()})
	if err != nil {
		t.Fatal(err)
	}
	before := LoadFileConfig().Accounts[account.ID]
	after := provider.CloneAccount(before)
	after.Connection.OpenRouter = &provider.OpenRouterRouting{
		Default: provider.OpenRouterRule{Ignore: []string{"one"}, MaxRequestPrice: new(0.0)},
		Models:  map[string]provider.OpenRouterRule{"vendor/name.v1": {Only: []string{"two"}, AllowFallbacks: new(false)}},
	}
	change := setting.AccountChange{Before: &before, After: &after, ID: after.ID, ProviderID: after.ProviderID, RequireMatch: true}
	if _, err := a.commitCoreAccount(change); err != nil {
		t.Fatal(err)
	}
	if got := LoadFileConfig().Accounts[account.ID]; !reflect.DeepEqual(got, after) {
		t.Fatal("routing did not survive reload with the rest of the account intact")
	}
	stale := provider.CloneAccount(before)
	stale.Label = "stale"
	change.After = &stale
	if _, err := a.commitCoreAccount(change); !errors.Is(err, setting.ErrAccountChanged) {
		t.Fatalf("stale editor: %v", err)
	}
	if !reflect.DeepEqual(LoadFileConfig().Accounts[account.ID], after) {
		t.Fatal("stale save overwrote the rule")
	}
	reopened := LoadFileConfig().Accounts[account.ID]
	tuned := provider.CloneAccount(reopened)
	rule := tuned.Connection.OpenRouter.Models["vendor/name.v1"]
	rule.MaxLatency = map[string]float64{"p50": 0.5, "p99": 2}
	tuned.Connection.OpenRouter = tuned.Connection.OpenRouter.SetRule("vendor/name.v1", rule)
	change.Before, change.After = &reopened, &tuned
	if _, err := a.commitCoreAccount(change); err != nil || !reflect.DeepEqual(LoadFileConfig().Accounts[account.ID], tuned) {
		t.Fatalf("could not update the saved model rule after reopening: %v", err)
	}
	change.Before, change.After = &tuned, &before
	if _, err := a.commitCoreAccount(change); err != nil || !reflect.DeepEqual(LoadFileConfig().Accounts[account.ID], before) {
		t.Fatalf("could not restore the original account: %v", err)
	}
}

func TestAccountConnectionChangesAreAtomicAndIndependent(t *testing.T) {
	defer setTestHome(t, t.TempDir())()
	connection := provider.Template{Name: "Gateway", ProviderURL: "https://old.example/v1", APIStandard: "openai", AuthType: provider.AuthBearer}
	fc := FileConfig{Accounts: map[string]provider.Account{"work": {ID: "work", ProviderID: "gateway", Label: "Work", APIKey: "work-secret", Connection: connection}, "home": {ID: "home", ProviderID: "gateway", Label: "Home", APIKey: "home-secret", Connection: connection}}}
	if err := SaveFileConfig(fc); err != nil {
		t.Fatal(err)
	}
	a, err := New(Opts{FC: fc})
	if err != nil {
		t.Fatal(err)
	}
	ws := &workspace.Workspace{Logger: &appLogger{}}
	a.configureWorkspace(ws)
	opened := ws.AppDefaults()
	before := provider.CloneAccount(fc.Accounts["work"])
	after := provider.CloneAccount(before)
	after.Connection.ProviderURL = "https://new.example/v1"
	after.Connection.Protocol = &provider.ProtocolSettings{Store: new(false)}
	if err := ws.SaveAccountChange(setting.AccountChange{ID: after.ID, ProviderID: after.ProviderID, Before: &before, After: &after}); err != nil {
		t.Fatal(err)
	}
	if err := ws.SaveAppSettings(opened); err != nil {
		t.Fatal(err)
	}
	loaded := LoadFileConfig()
	if !reflect.DeepEqual(loaded.Accounts["work"], after) || !reflect.DeepEqual(loaded.Accounts["home"], fc.Accounts["home"]) {
		t.Fatal("preference save or connection edit affected another owner")
	}
	latest := provider.CloneAccount(before)
	latest.Connection.ProviderURL = "https://last-explicit.example/v1"
	if err := ws.SaveAccountChange(setting.AccountChange{ID: latest.ID, ProviderID: latest.ProviderID, Before: &before, After: &latest}); err != nil {
		t.Fatal(err)
	}
	if got := LoadFileConfig().Accounts["work"]; got.Connection.ProviderURL != latest.Connection.ProviderURL || !reflect.DeepEqual(got.Connection.Protocol, after.Connection.Protocol) {
		t.Fatal("last explicit account field lost or neighbor replayed")
	}
}

// Forgetting compaction checks rides on an ordinary account save and refuses
// a stale editor, so it can never clear evidence for a different account state.
func TestForgetCompactionChecksNeedsTheReviewedAccount(t *testing.T) {
	defer setTestHome(t, t.TempDir())()
	connection := provider.Template{Name: "Gateway", ProviderURL: "https://gateway.example/v1", APIStandard: "openai-responses", AuthType: provider.AuthBearer}
	fc := FileConfig{Accounts: map[string]provider.Account{"work": {ID: "work", ProviderID: "gateway", Label: "Work", APIKey: "secret", Connection: connection}}}
	if err := SaveFileConfig(fc); err != nil {
		t.Fatal(err)
	}
	a, err := New(Opts{FC: fc})
	if err != nil {
		t.Fatal(err)
	}
	ws := &workspace.Workspace{Logger: &appLogger{}}
	a.configureWorkspace(ws)
	reviewed := provider.CloneAccount(fc.Accounts["work"])
	stale := provider.CloneAccount(reviewed)
	stale.Connection.ProviderURL = "https://elsewhere.example/v1"
	after := provider.CloneAccount(reviewed)
	after.Connection.Protocol = &provider.ProtocolSettings{Compaction: provider.CompactionProviderOnly}
	if err := ws.SaveAccountChange(setting.AccountChange{ID: "work", ProviderID: "gateway", Before: &stale, After: &after, ForgetCompaction: true}); err == nil {
		t.Fatal("forgot checks for an account the user did not review")
	}
	if got := LoadFileConfig().Accounts["work"]; got.Connection.Protocol != nil {
		t.Fatal("refused change was saved")
	}
	if err := ws.SaveAccountChange(setting.AccountChange{ID: "work", ProviderID: "gateway", Before: &reviewed, After: &after, ForgetCompaction: true}); err != nil {
		t.Fatal(err)
	}
	if got := LoadFileConfig().Accounts["work"]; got.Connection.Protocol == nil || got.Connection.Protocol.Compaction != provider.CompactionProviderOnly {
		t.Fatal("compaction choice was not saved with the forget request")
	}
}
