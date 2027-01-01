//go:build !js

package workspace

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"crude/agent/provider"
	"crude/agent/sessionimport"
	"crude/types/setting"
)

func TestHistoryAccountHomes(t *testing.T) {
	home, other := t.TempDir(), t.TempDir()
	for _, root := range []string{home, other} {
		if err := os.CopyFS(root, os.DirFS(filepath.Join("..", "agent", "sessionimport", "testdata", "codex", "home"))); err != nil {
			t.Fatal(err)
		}
	}
	catalog := sessionimport.NewCatalog(sessionimport.Environment{Home: home, GOOS: "linux", Getenv: func(string) string { return "" }})
	account := func(path string) provider.Account {
		return provider.Account{Connection: provider.Template{APIStandard: provider.AgentProtocolID, ProviderURL: "acp:command?path=" + url.QueryEscape(filepath.Join(home, "absent")) + "&env=" + url.QueryEscape("CODEX_HOME="+path) + "&env=TOKEN%3Dprivate-value&arg=private-argument"}}
	}
	accounts := map[string]provider.Account{"primary": account(filepath.Join(home, ".codex")), "other": account(filepath.Join(other, ".codex")), "unresolved": account(filepath.Join(other, "{{.Key}}"))}
	catalog.Accounts = programHomes(catalog, accounts, true)
	idx := sessionimport.NewIndex(t.TempDir())
	result, err := idx.Refresh(t.Context(), catalog)
	if err != nil || result.Changed != 2 {
		t.Fatal(result, err)
	}
	page, err := idx.Browse(t.Context(), sessionimport.Query{})
	if err != nil || len(page.Entries) != 2 || page.Entries[0].ID != page.Entries[1].ID || page.Entries[0].Store == page.Entries[1].Store {
		t.Fatal(page, err)
	}
	for _, e := range page.Entries {
		want := "primary"
		if strings.HasPrefix(e.Home, other) {
			want = "other"
		}
		if e.AccountID != want || len(e.Programs) != 1 || e.Programs[0].Installed != "no" || e.Programs[0].Load != "unknown" || e.Programs[0].Resume != "unknown" {
			t.Fatal(e)
		}
	}
	data, _ := json.Marshal(page)
	if strings.Contains(string(data), "private-") || strings.Contains(string(data), "TOKEN") {
		t.Fatal("account data in metadata")
	}
	delete(accounts, "other")
	catalog.Accounts = programHomes(catalog, accounts, true)
	result, err = idx.Refresh(t.Context(), catalog)
	if err != nil || result.Removed != 1 || result.Changed != 0 {
		t.Fatal(result, err)
	}
}

func TestHistoryDiscoveryLivePrivacyAndExtraRoots(t *testing.T) {
	setTestHome(t)
	ctx := t.Context()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	for _, key := range []string{"APPDATA", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "CODEX_HOME", "KIMI_CODE_HOME", "PI_CODING_AGENT_DIR", "GEMINI_CLI_HOME", "CLAUDE_CONFIG_DIR"} {
		t.Setenv(key, "")
	}
	w := NewWorkspace(t.TempDir(), "", "", setting.Settings{}, testLogger{})
	defer w.Close()
	root := t.TempDir()
	if err := os.CopyFS(root, os.DirFS(filepath.Join("..", "agent", "sessionimport", "testdata", "pi", "home", ".pi", "agent", "sessions"))); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(home, "missing")
	extra := setting.HistoryFolder{Source: "pi", Path: root}
	app := setting.App{History: setting.History{Folders: []setting.HistoryFolder{extra, extra, {Source: "pi", Path: missing}}}}
	w.SetAppDefaults(app)
	q := sessionimport.Query{Sources: []string{"pi"}, Limit: 1}
	r, err := w.HistoryDiscovery().Refresh(ctx)
	if err != nil || r.Scanned != 1 || len(r.Problems) != 1 || r.Problems[0].Kind != "missing" || r.Problems[0].Path != missing {
		t.Fatal(r, err)
	}
	check := func(n int) sessionimport.Entry {
		t.Helper()
		d := w.HistoryDiscovery()
		page, err := d.Browse(ctx, q)
		if err != nil || len(page.Entries) != n || len(page.Counts) != n || len(page.Problems) != n || page.Next != "" {
			t.Fatal(n, page, err)
		}
		folders, err := d.Folders(ctx, q)
		if err != nil || len(folders.Folders) != n {
			t.Fatal(folders, err)
		}
		if n == 0 {
			return sessionimport.Entry{}
		}
		return page.Entries[0]
	}
	entry := check(1)
	if entry.Home != root || len(entry.Programs) != 0 {
		t.Fatal(entry)
	}
	if _, err := w.PrepareHistoryLatest(entry)(ctx); err != nil {
		t.Fatal(err)
	}
	override := func(value json.RawMessage) {
		t.Helper()
		result := w.PreparePreferencesSave(setting.ScopeWorkspace, []setting.Edit{{Path: []string{"history", "enabled"}, After: value}})()
		if result.Err != nil {
			t.Fatal(result.Err)
		}
		w.ApplyPreferencesSave(result)
	}
	override(json.RawMessage("false"))
	check(0)
	if r, err := w.HistoryDiscovery().Refresh(ctx); err != nil || r.Scanned != 0 || len(r.Problems) != 0 || !r.Refreshed.IsZero() {
		t.Fatal(r, err)
	}
	if _, err := w.PrepareHistoryLatest(entry)(ctx); err == nil {
		t.Fatal("disabled source still opened")
	}
	override(nil)
	check(1)
	app.History.Enabled = new(false)
	w.SetAppDefaults(app)
	check(0)
	override(json.RawMessage("true"))
	check(1)
	app.History.Folders = nil
	w.SetAppDefaults(app)
	check(0)
	app.History.Folders = []setting.HistoryFolder{extra, {Source: "pi", Path: missing}}
	app.History.HiddenSources = []string{"pi"}
	w.SetAppDefaults(app)
	check(0)
	if r, err := w.HistoryDiscovery().Refresh(ctx); err != nil || r.Scanned != 0 || len(r.Problems) != 0 {
		t.Fatal(r, err)
	}
	if _, err := w.PrepareHistoryLatest(entry)(ctx); err == nil {
		t.Fatal("hidden source still opened")
	}
	for _, edit := range []setting.Edit{{Path: []string{"history", "hidden_sources"}, After: json.RawMessage(`[]`)}, {Path: []string{"history", "folders"}, After: json.RawMessage(`[]`)}, {Path: []string{"history"}, After: json.RawMessage(`{"folders":[]}`)}} {
		if result := w.PreparePreferencesSave(setting.ScopeWorkspace, []setting.Edit{edit})(); result.Err == nil {
			t.Fatal("workspace changed app-only list", edit)
		}
	}
	app.History.HiddenSources = nil
	w.SetAppDefaults(app)
	if _, err := w.HistoryDiscovery().Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	check(1)
}

func TestHistoryDiscoveryWithoutIndex(t *testing.T) {
	h := StartupHistory(nil, setting.App{History: setting.History{Enabled: new(true)}})
	if _, err := h.Browse(t.Context(), sessionimport.Query{}); err != errHistoryUnavailable {
		t.Errorf("browse: %v", err)
	}
	if _, err := h.Folders(t.Context(), sessionimport.Query{}); err != errHistoryUnavailable {
		t.Errorf("folders: %v", err)
	}
	if _, err := h.Refresh(t.Context()); err != errHistoryUnavailable {
		t.Errorf("refresh: %v", err)
	}
	h.settings.Enabled = new(false)
	if _, err := h.Browse(t.Context(), sessionimport.Query{}); err != nil {
		t.Errorf("disabled history: %v", err)
	}
}
