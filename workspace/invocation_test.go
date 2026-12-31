package workspace

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"crude/agent/provider"
	"crude/agent/session"
	"crude/types/setting"
)

func TestInvocationConfigCapturesAndIsolatesCredentials(t *testing.T) {
	base := historyE2EConfig("http://127.0.0.1:1")
	main := base.ActiveDefaultCategory()
	account := base.Accounts[main.AccountID]
	base.AccountManager = provider.NewAccountManager(base.Accounts, nil)
	selection := InvocationSelection{AccountID: account.ID, ProviderID: account.ProviderID, Model: "invocation-model", APIKey: "write-only-secret", Instructions: "additional instructions"}
	cfg, err := invocationConfig(base, selection)
	if err != nil {
		t.Fatal(err)
	}
	got := cfg.ActiveDefaultCategory()
	if got.Model != "invocation-model" || !strings.Contains(got.Instructions, selection.Instructions) || got.AccountID == main.AccountID {
		t.Fatalf("selection not isolated: %+v", got)
	}
	bound, ok := cfg.AccountManager.Account(got.AccountID)
	if !ok || bound.APIKey != selection.APIKey {
		t.Fatal("saved manager overrode ephemeral key")
	}
	if base.ActiveDefaultCategory().Model != main.Model {
		t.Fatal("changed shared profile")
	}
	if _, ok := base.AccountManager.Account(got.AccountID); ok {
		t.Fatal("published ephemeral account globally")
	}
	snapshot, _ := json.Marshal(session.ConfigToSettings(cfg))
	if strings.Contains(string(snapshot), selection.APIKey) {
		t.Fatal("key entered settings read model")
	}
	for _, input := range []InvocationSelection{{APIKey: "secret"}, {AccountID: "missing"}, {AccountID: account.ID, ProviderID: "wrong"}, {AccountID: "new", APIKey: "secret", ProviderID: "unknown"}} {
		if _, err := invocationConfig(base, input); err == nil {
			t.Fatalf("invalid selection accepted: %+v", input)
		}
	}
	fresh, err := invocationConfig(base, InvocationSelection{AccountID: "new", APIKey: "secret", ProviderID: "openai", Model: "model"})
	if err != nil || fresh.ActiveDefaultCategory().AccountID == "new" {
		t.Fatalf("new ephemeral account: %v", err)
	}
}

func TestInvocationLifecycleSelectionAndLiveRefusal(t *testing.T) {
	setTestHome(t)
	w := NewWorkspace(t.TempDir(), "history-model", "tester", setting.Settings{}, nopLogger{})
	t.Cleanup(w.Close)
	w.SetAppDefaults(setting.App{LocalHistory: setting.LocalHistory{Enabled: "off"}})
	w.SetBackendConfig(historyE2EConfig("http://127.0.0.1:1"), t.TempDir())
	w.SetEventSender(&historyE2ESender{events: make(chan historyE2EEvent, 1024)})
	op, err := w.PrepareInvocationSession("", InvocationSelection{Model: "chosen-model", Instructions: "extra"})
	if err != nil {
		t.Fatal(err)
	}
	result := op.Run(t.Context())
	if result.Err != nil {
		t.Fatal(result.Err)
	}
	created := w.ApplyAgentSession(result)
	if created.Error != "" {
		t.Fatal(created.Error)
	}
	if w.BackendSession(created.SessionID).ModelName() != "chosen-model" {
		t.Fatal("new session ignored selector")
	}
	if w.sessionCfg.ActiveDefaultCategory().Model == "chosen-model" {
		t.Fatal("invocation changed peer defaults")
	}
	if _, err := w.PrepareInvocationSession(created.SessionID, InvocationSelection{Model: "other"}); err == nil {
		t.Fatal("mutated already-live session")
	}
	warm, err := w.PrepareInvocationSession(created.SessionID, InvocationSelection{})
	if err != nil {
		t.Fatal(err)
	}
	opened := w.ApplyAgentSession(warm.Run(t.Context()))
	if opened.OrchID != created.OrchID || opened.Error != "" {
		t.Fatalf("warm reuse: %+v", opened)
	}
}

func TestInvocationColdResumeSelection(t *testing.T) {
	setTestHome(t)
	root, home := t.TempDir(), os.Getenv("HOME")
	makeWorkspace := func() *Workspace {
		w := NewWorkspace(root, "history-model", "tester", setting.Settings{}, nopLogger{})
		w.SetAppDefaults(setting.App{LocalHistory: setting.LocalHistory{Enabled: "off"}})
		w.SetBackendConfig(historyE2EConfig("http://127.0.0.1:1"), home)
		w.SetEventSender(&historyE2ESender{events: make(chan historyE2EEvent, 1024)})
		return w
	}
	w := makeWorkspace()
	op, err := w.PrepareInvocationSession("", InvocationSelection{})
	if err != nil {
		t.Fatal(err)
	}
	created := w.ApplyAgentSession(op.Run(t.Context()))
	if created.Error != "" {
		t.Fatal(created.Error)
	}
	if err := w.BackendSession(created.SessionID).AppendWorkspaceHistoryEvent("retained fixture history", "retained fixture history"); err != nil {
		t.Fatal(err)
	}
	w.CloseAllSessions()
	w.Close()
	w = makeWorkspace()
	t.Cleanup(w.Close)
	op, err = w.PrepareInvocationSession(created.SessionID, InvocationSelection{Model: "resumed-choice", Instructions: "cold resume extra policy"})
	if err != nil {
		t.Fatal(err)
	}
	result := op.Run(t.Context())
	if result.Err != nil {
		t.Fatal(result.Err)
	}
	opened := w.ApplyAgentSession(result)
	if opened.Error != "" || w.BackendSession(created.SessionID).ModelName() != "resumed-choice" {
		t.Fatalf("cold selector ignored: %+v", opened)
	}
	if again := op.Run(t.Context()); again.agentID != result.agentID {
		t.Fatal("duplicate lifecycle owner")
	}
	if got := w.BackendSession(created.SessionID).SettingsSnapshot().Agents.Categories[session.CategoryDefault].Instructions; !strings.Contains(got, "cold resume extra policy") {
		t.Fatalf("cold resume lost additive instructions: %q", got)
	}
}

func TestInvocationColdResumeValidatesRetainedProvider(t *testing.T) {
	setTestHome(t)
	root, home := t.TempDir(), os.Getenv("HOME")
	cfg := historyE2EConfig("http://127.0.0.1:1")
	main := cfg.ActiveDefaultCategory()
	other := cfg.Accounts[main.AccountID]
	other.ID, other.ProviderID = "retained-account", "retained-provider"
	cfg.Accounts[other.ID] = other
	makeWorkspace := func() *Workspace {
		w := NewWorkspace(root, "history-model", "tester", setting.Settings{}, nopLogger{})
		w.SetAppDefaults(setting.App{LocalHistory: setting.LocalHistory{Enabled: "off"}})
		w.SetBackendConfig(cfg, home)
		w.SetEventSender(&historyE2ESender{events: make(chan historyE2EEvent, 1024)})
		return w
	}
	w := makeWorkspace()
	op, err := w.PrepareInvocationSession("", InvocationSelection{AccountID: other.ID})
	if err != nil {
		t.Fatal(err)
	}
	created := w.ApplyAgentSession(op.Run(t.Context()))
	if created.Error != "" {
		t.Fatal(created.Error)
	}
	if err := w.BackendSession(created.SessionID).AppendWorkspaceHistoryEvent("provider retention fixture", "provider retention fixture"); err != nil {
		t.Fatal(err)
	}
	w.CloseAllSessions()
	w.Close()
	w = makeWorkspace()
	t.Cleanup(w.Close)
	op, err = w.PrepareInvocationSession(created.SessionID, InvocationSelection{ProviderID: cfg.Accounts[main.AccountID].ProviderID})
	if err != nil {
		t.Fatal(err)
	}
	if result := op.Run(t.Context()); result.Err == nil || !strings.Contains(result.Err.Error(), "does not match --provider") {
		t.Fatalf("workspace provider accepted over retained account: %v", result.Err)
	}
	op, err = w.PrepareInvocationSession(created.SessionID, InvocationSelection{ProviderID: other.ProviderID})
	if err != nil {
		t.Fatal(err)
	}
	if result := op.Run(t.Context()); result.Err != nil {
		t.Fatal(result.Err)
	} else {
		result.owner.backend.Close()
	}
}

// A person starts an agent on an account from the bar at the right edge. The
// model must belong to that account.
func TestSelectedSessionTakesAModelOfTheAccount(t *testing.T) {
	setTestHome(t)
	w := NewWorkspace(t.TempDir(), "history-model", "tester", setting.Settings{}, nopLogger{})
	t.Cleanup(w.Close)
	w.SetAppDefaults(setting.App{LocalHistory: setting.LocalHistory{Enabled: "off"}})
	cfg := historyE2EConfig("http://127.0.0.1:1")
	add := func(id, service, standard string) {
		account := cfg.Accounts["test-account"]
		account.ID, account.ProviderID, account.Connection.APIStandard = id, service, standard
		cfg.Accounts[id] = account
	}
	add("sibling", "openai", "openai")
	add("router", "openrouter", "openai")
	add("claude", "acp", provider.AgentProtocolID)
	w.SetBackendConfig(cfg, t.TempDir())
	w.SetEventSender(&historyE2ESender{events: make(chan historyE2EEvent, 1024)})
	for account, want := range map[string]struct {
		model string
		known bool
	}{
		"test-account": {"", true}, "sibling": {"", true}, "claude": {session.AgentDefaultModel, true}, "router": {"", false},
	} {
		if model, known := w.accountModel(cfg.ActiveDefaultCategory(), account); model != want.model || known != want.known {
			t.Errorf("model of %s = %q, %v; want %q, %v", account, model, known, want.model, want.known)
		}
	}
	if got := w.NewSelectedSession(InvocationSelection{AccountID: "router"}, false); !got.NeedsModel || got.SessionID != "" {
		t.Fatalf("an account without a known model started: %+v", got)
	}
	op, err := w.PrepareInvocationSession("", InvocationSelection{AccountID: "router", Model: "vendor/one"})
	if err != nil {
		t.Fatal(err)
	}
	if created := w.ApplyAgentSession(op.Run(t.Context())); created.Error != "" {
		t.Fatal(created.Error)
	}
	if model, known := w.accountModel(cfg.ActiveDefaultCategory(), "router"); model != "vendor/one" || !known {
		t.Fatalf("the last model of the account is %q, %v", model, known)
	}
}

func TestSelectedSessionIndependentRootConnections(t *testing.T) {
	setTestHome(t)
	cfg := historyE2EConfig("http://127.0.0.1:1")
	for _, id := range []string{"role", "named", "chosen"} {
		a := cfg.Accounts["test-account"]
		a.ID = id
		cfg.Accounts[id] = a
	}
	cfg.Accounts["program"] = provider.Account{ID: "program", ProviderID: "acp", Connection: provider.Template{Name: "Program", ProviderURL: "acp:codex-acp", APIStandard: provider.AgentProtocolID, AuthType: provider.AuthNone}}
	profile := cfg.Agents.Profiles["default"]
	profile.Categories[session.CategoryResearcher] = session.CategoryConfig{AccountID: "role", Model: "role-model"}
	cfg.Agents.AgentProfiles = map[string]setting.AgentProfile{"writer": {Category: session.CategoryResearcher, AccountID: "named", Model: "named-model"}}
	w := NewWorkspace(t.TempDir(), "history-model", "tester", setting.Settings{}, nopLogger{})
	t.Cleanup(w.Close)
	w.SetAppDefaults(setting.App{LocalHistory: setting.LocalHistory{Enabled: "off"}})
	w.SetBackendConfig(cfg, t.TempDir())
	w.SetEventSender(&historyE2ESender{events: make(chan historyE2EEvent, 4096)})
	for _, tc := range []struct{ role, account, model string }{
		{"", "test-account", "history-model"},
		{session.CategoryResearcher, "role", "role-model"},
		{"profile/writer", "named", "named-model"},
	} {
		key := session.CategoryDefault
		if tc.role != "" {
			key = "root/" + tc.role
		}
		for _, pick := range []struct{ account, model, wantAccount, wantModel string }{
			{"", "", tc.account, tc.model},
			{"", "override", tc.account, "override"},
			{"chosen", "chosen-model", "chosen", "chosen-model"},
			{"program", session.AgentDefaultModel, "program", session.AgentDefaultModel},
			{tc.account, "", tc.account, tc.model},
		} {
			selection := InvocationSelection{MainAgent: tc.role, AccountID: pick.account, Model: pick.model}
			got := w.NewSelectedSession(selection, false)
			if got.Error != "" {
				t.Fatal(selection, got)
			}
			check := func() {
				t.Helper()
				owner := w.SessionsByID[got.SessionID]
				if owner == nil || owner.Settings == nil {
					t.Fatal("missing session")
				}
				if base := owner.Settings.Base; base.AccountID != "test-account" || base.Model != "history-model" || base.SessionMainAgent != "" {
					t.Fatal("root choice leaked into the inherited connection", base.AccountID, base.Model, base.SessionMainAgent)
				}
				state := owner.Settings.Effective
				if state.SessionMainAgent != tc.role || state.AccountID != pick.wantAccount || state.Model != pick.wantModel || w.BackendSession(got.SessionID).ModelName() != pick.wantModel {
					t.Fatal(selection, state.SessionMainAgent, state.AccountID, state.Model)
				}
				pins := w.BackendSession(got.SessionID).SessionOverridesSnapshot()
				pin := pins[key]
				if pin.AccountID != pick.account || pin.Model != pick.model || len(pins) > 1 || pick.account == "" && pick.model == "" && len(pins) != 0 {
					t.Fatal(selection, pins)
				}
			}
			check()
			if err := w.BackendSession(got.SessionID).AppendWorkspaceHistoryEvent("keep", "keep"); err != nil {
				t.Fatal(err)
			}
			w.CloseAllSessions()
			if reopened := w.OpenAgentSession(got.SessionID); reopened.Error != "" {
				t.Fatal(reopened)
			}
			check()
			backend := w.BackendSession(got.SessionID)
			form := backend.SettingsSnapshot()
			delete(form.SessionOverrides, key)
			if _, err := backend.SaveSettingsSnapshot(form); err != nil {
				t.Fatal(err)
			}
			state := backend.SettingsSnapshot()
			if state.AccountID != tc.account || state.Model != tc.model || state.SessionMainAgent != tc.role {
				t.Fatal("reset after reopen", selection, state.AccountID, state.Model)
			}
			w.CloseAllSessions()
		}
	}
	selected := InvocationSelection{MainAgent: "profile/writer", AccountID: "chosen", Model: "session-only"}
	private := w.NewSelectedSession(selected, true)
	if private.Error != "" || !w.SessionsByID[private.SessionID].Incognito {
		t.Fatal(private)
	}
	if got := w.BackendSession(private.SessionID).SettingsSnapshot(); got.Model != "session-only" || got.AccountID != "chosen" {
		t.Fatal(got.Model, got.AccountID)
	}
	if got := w.NewSelectedSession(InvocationSelection{AccountID: "missing", Model: "x"}, false); !got.NeedsAccount || got.SessionID != "" {
		t.Fatal(got)
	}
	if got := cfg.ActiveDefaultCategory(); got.Model != "history-model" || got.AccountID != "test-account" {
		t.Fatal(got)
	}
}
