//go:build !js

package remote

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"crude/agent/provider"
	"crude/agent/session"
	"crude/agent/sessionimport"
	"crude/core"
	"crude/core/coreclient"
	"crude/core/shellport"
	"crude/types/setting"
	"crude/workspace"
	"crude/workspace/eventbus"
)

func historyShell(t *testing.T) *Workspace { return historyStartup(t, false) }

type historyStartupOwner struct {
	startupTestOwner
	history setting.History
}

func (o *historyStartupOwner) ReadStartupSettings(context.Context) (setting.App, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return setting.App{History: o.history.Clone()}, nil
}

func historyStartup(t testing.TB, refresh bool) *Workspace {
	t.Helper()
	home := t.TempDir()
	t.Setenv("CRUDE_HOME", t.TempDir())
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	for _, key := range []string{"APPDATA", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "CODEX_HOME", "KIMI_CODE_HOME", "PI_CODING_AGENT_DIR", "GEMINI_CLI_HOME", "CLAUDE_CONFIG_DIR"} {
		t.Setenv(key, "")
	}
	if err := os.CopyFS(home, os.DirFS(filepath.Join("..", "..", "..", "agent", "sessionimport", "testdata", "pi", "home"))); err != nil {
		t.Fatal(err)
	}
	runtime, err := core.New(func(path string) (*workspace.Workspace, error) {
		ws := workspace.NewWorkspace(path, "", "history", setting.Settings{}, nil)
		ws.SetAppDefaults(setting.App{Memory: setting.Memory{AutoRecall: "off", AutoExtract: "off", Consolidation: "off"}})
		cfg := session.DefaultAgentsConfig()
		profile := cfg.Profiles[cfg.ActiveProfile]
		profile.Categories[session.CategoryDefault] = session.CategoryConfig{AccountID: "test", Model: "stub"}
		cfg.Profiles[cfg.ActiveProfile] = profile
		ws.SetBackendConfig(&session.Config{Agents: cfg, Accounts: map[string]provider.Account{"test": {ID: "test", ProviderID: "openai", Connection: provider.Template{Name: "Test", ProviderURL: "http://127.0.0.1:1", APIStandard: "openai", AuthType: provider.AuthNone}}}}, home)
		return ws, nil
	}, filepath.Join(t.TempDir(), "receipts.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { runtime.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	var workers sync.WaitGroup
	t.Cleanup(workers.Wait)
	t.Cleanup(cancel)
	dial := func(ctx context.Context, id string) (*coreclient.Client, error) {
		server, client := net.Pipe()
		workers.Go(func() { _ = core.ServeConnection(ctx, runtime, server) })
		return coreclient.Dial(ctx, coreclient.SingleCarrier(client), id)
	}
	opts := Options{Root: t.TempDir(), Dial: dial}
	if refresh {
		owner := &historyStartupOwner{}
		if err := runtime.SetStartupOwner(owner); err != nil {
			t.Fatal(err)
		}
		startup, err := ConnectStartup(ctx, opts)
		if err != nil {
			t.Fatal(err)
		}
		var service shellport.HistoryIndex = startup
		r, err := service.HistoryRefresh(ctx)
		if err != nil || r.Changed != 1 {
			t.Fatal(r, err)
		}
		folders, err := service.HistoryFolders(ctx, sessionimport.Query{})
		if err != nil || len(folders.Folders) != 1 {
			t.Fatal(folders, err)
		}
		owner.mu.Lock()
		owner.history.HiddenSources = []string{"pi"}
		owner.mu.Unlock()
		if page, err := service.HistoryBrowse(ctx, sessionimport.Query{}); err != nil || len(page.Entries) != 0 || len(page.Counts) != 0 {
			t.Fatal(page, err)
		}
		owner.mu.Lock()
		owner.history = setting.History{Enabled: new(false)}
		owner.mu.Unlock()
		if folders, err := service.HistoryFolders(ctx, sessionimport.Query{}); err != nil || len(folders.Folders) != 0 {
			t.Fatal(folders, err)
		}
		if result, err := service.HistoryRefresh(ctx); err != nil || result.Scanned != 0 || !result.Refreshed.IsZero() {
			t.Fatal(result, err)
		}
		if err := startup.Close(); err != nil {
			t.Fatal(err)
		}
		opts.Root = t.TempDir()
	}
	w, err := Attach(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { w.Close() })
	return w
}

func TestHistoryIndexThroughConnectedShell(t *testing.T) {
	var w shellport.HistoryIndex = historyShell(t)
	ctx := t.Context()
	q := sessionimport.Query{Sources: []string{"pi"}}
	before, err := w.HistoryBrowse(ctx, q)
	if err != nil || len(before.Entries) != 0 || !before.Refreshed.IsZero() {
		t.Fatal(before, err)
	}
	result, err := w.HistoryRefresh(ctx)
	if err != nil || result.Changed != 1 {
		t.Fatal(result, err)
	}
	page, err := w.HistoryBrowse(ctx, q)
	if err != nil || len(page.Entries) != 1 || page.Entries[0].ID != "01a2a9b7-247e-73e0-9cc1-aefd167ce5d9" || page.Entries[0].Store == "" || page.Counts[0].Matching != 1 {
		t.Fatal(page, err)
	}
	folders, err := w.HistoryFolders(ctx, q)
	if err != nil || len(folders.Folders) != 1 || folders.Folders[0].Path != page.Entries[0].Workspace || !folders.Refreshed.Equal(result.Refreshed) {
		t.Fatal(folders, err)
	}
}

func TestHistoryIndexBeforeWorkspaceAttachment(t *testing.T) {
	w := historyStartup(t, true)
	page, err := w.HistoryBrowse(t.Context(), sessionimport.Query{})
	if err != nil || len(page.Entries) != 1 || page.Refreshed.IsZero() {
		t.Fatal(page, err)
	}
}

func TestHistoryPickupThroughConnectedShell(t *testing.T) {
	w := historyShell(t)
	var pickup shellport.HistoryPickup = w
	ctx := t.Context()
	if _, err := pickup.HistoryRefresh(ctx); err != nil {
		t.Fatal(err)
	}
	page, err := pickup.HistoryBrowse(ctx, sessionimport.Query{})
	if err != nil || len(page.Entries) != 1 {
		t.Fatal(page, err)
	}
	entry := page.Entries[0]
	o, err := pickup.HistoryLatest(ctx, entry)
	if err != nil || o.Partial || o.Version == "" || len(o.Messages) < 6 || len(w.Sessions()) != 0 {
		t.Fatal(len(o.Messages), o.Partial, err)
	}
	if saved, err := pickup.HistorySave(ctx, workspace.HistorySaveRequest{Entry: entry, Version: o.Version + "X"}); err == nil || saved.SessionID != "" {
		t.Fatal(saved, err)
	}
	req := workspace.HistorySaveRequest{Entry: entry, Version: o.Version}
	saved, err := pickup.HistorySave(ctx, req)
	if err != nil || saved.Existing || saved.SessionID == "" || len(w.Sessions()) != 0 {
		t.Fatal(saved, err)
	}
	again, err := pickup.HistorySave(ctx, req)
	if err != nil || !again.Existing || again.SessionID != saved.SessionID {
		t.Fatal(again, err)
	}
	page, err = pickup.HistoryBrowse(ctx, sessionimport.Query{})
	if err != nil || page.Entries[0].Imported != saved.SessionID {
		t.Fatal(page, err)
	}
	opened := w.OpenAgentSession(saved.SessionID)
	if opened.Error != "" || opened.SessionID != saved.SessionID {
		t.Fatal(opened)
	}
	var routes shellport.HistoryContinuation = w
	settings, err := w.rpc().ReadSessionSettings(ctx, saved.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	change := workspace.HistoryContinuationRequest{SessionID: saved.SessionID, AccountID: "test", Model: "second-model", ExpectedRevision: settings.Revision}
	changed, err := routes.SetHistoryContinuation(ctx, change)
	if err != nil || changed.SessionID != saved.SessionID || changed.Revision <= settings.Revision {
		t.Fatal(changed, err)
	}
	if _, err = routes.SetHistoryContinuation(ctx, change); err == nil {
		t.Fatal("stale route mutation succeeded")
	}
	change.Original = true
	change.ExpectedRevision = changed.Revision
	if _, err = routes.SetHistoryContinuation(ctx, change); err == nil {
		t.Fatal("model account accepted as original program")
	}

}

func BenchmarkHistoryLatestRemote100MB(b *testing.B) {
	w := historyStartup(b, false)
	ctx := b.Context()
	dir := filepath.Join(os.Getenv("USERPROFILE"), ".pi", "agent", "sessions", "generated")
	if err := os.MkdirAll(dir, 0700); err != nil {
		b.Fatal(err)
	}
	file, err := os.Create(filepath.Join(dir, "big.jsonl"))
	if err != nil {
		b.Fatal(err)
	}
	out := bufio.NewWriterSize(file, 1<<20)
	fmt.Fprintln(out, `{"type":"session","version":3,"id":"big","timestamp":"2026-12-01T00:00:00Z","cwd":"/work"}`)
	body := strings.Repeat("q", 4096)
	for n := range 24500 {
		fmt.Fprintf(out, `{"type":"message","id":"m%d","timestamp":"2026-12-01T00:00:01Z","message":{"role":"user","content":[{"type":"text","text":"%s"}]}}`+"\n", n, body)
	}
	fmt.Fprintln(out, `{"type":"message","id":"last","timestamp":"2026-12-01T00:00:02Z","message":{"role":"user","content":[{"type":"text","text":"Newest turn"}]}}`)
	if err = out.Flush(); err != nil {
		b.Fatal(err)
	}
	if err = file.Close(); err != nil {
		b.Fatal(err)
	}
	if _, err = w.HistoryRefresh(ctx); err != nil {
		b.Fatal(err)
	}
	page, err := w.HistoryBrowse(ctx, sessionimport.Query{Text: "big"})
	if err != nil || len(page.Entries) != 1 || page.Entries[0].Size < 100_000_000 {
		b.Fatal(page, err)
	}
	for b.Loop() {
		o, err := w.HistoryLatest(ctx, page.Entries[0])
		if err != nil || !o.Partial || len(o.Messages) == 0 || o.Messages[len(o.Messages)-1].Content != "Newest turn" {
			b.Fatal(len(o.Messages), err)
		}
	}
	if elapsed := b.Elapsed() / time.Duration(b.N); elapsed >= 100*time.Millisecond {
		b.Fatalf("%s per opening, want under 100ms", elapsed)
	}
}

func TestHistoryBatchThroughConnectedShell(t *testing.T) {
	w := historyShell(t)
	ctx := t.Context()
	if _, err := w.HistoryRefresh(ctx); err != nil {
		t.Fatal(err)
	}
	page, err := w.HistoryBrowse(ctx, sessionimport.Query{})
	if err != nil || len(page.Entries) != 1 {
		t.Fatal(page, err)
	}
	entry := page.Entries[0]
	bad := entry
	bad.Store = "not-this-store"
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	var progress []shellport.HistoryProgress
	got := shellport.ImportHistoryBatch(run, w, []sessionimport.Entry{entry, bad, entry, entry}, func(p shellport.HistoryProgress) {
		progress = append(progress, p)
		if p.Index == 2 {
			cancel()
		}
	})
	if len(got) != 3 || len(progress) != 3 || got[0].Err != nil || got[0].Saved.SessionID == "" || got[1].Err == nil || got[2].Err != nil || !got[2].Saved.Existing || got[2].Saved.SessionID != got[0].Saved.SessionID || len(w.Sessions()) != 0 {
		t.Fatal(got, progress)
	}
}

func TestHistoryDiscoveryLiveRPC(t *testing.T) {
	w := historyShell(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	messages := make(chan any, 128)
	bus := eventbus.New()
	bus.SetSink(pushSink{messages})
	w.SetEventBus(bus)
	w.StartReplica()
	pushUntil(t, w, messages, func() bool { return w.initialized })
	if _, err := w.HistoryRefresh(ctx); err != nil {
		t.Fatal(err)
	}
	for _, enabled := range []bool{false, true} {
		raw, _ := json.Marshal(enabled)
		save := w.PreparePreferencesSave(setting.ScopeWorkspace, []setting.Edit{{Path: []string{"history", "enabled"}, After: raw}})
		done := make(chan workspace.PreferencesSaveResult, 1)
		go func() { done <- save() }()
		saving := true
		for saving {
			select {
			case msg := <-messages:
				if change, ok := msg.(shellport.ReplicaChangesMsg); ok {
					w.ApplyReplicaChanges(change)
				}
			case result := <-done:
				if result.Err != nil || result.RefreshErr != nil {
					t.Fatal(result.Err, result.RefreshErr)
				}
				saving = false
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		}
		if got := w.settingsBase().Effective.History.EnabledValue(); got != enabled {
			t.Fatal(got)
		}
		want := 0
		if enabled {
			want = 1
		}
		q := sessionimport.Query{Sources: []string{"pi"}}
		page, err := w.HistoryBrowse(ctx, q)
		if err != nil || len(page.Entries) != want {
			t.Fatal(enabled, page, err)
		}
		folders, err := w.HistoryFolders(ctx, q)
		if err != nil || len(folders.Folders) != want {
			t.Fatal(enabled, folders, err)
		}
		refresh, err := w.HistoryRefresh(ctx)
		if err != nil || refresh.Scanned != want {
			t.Fatal(enabled, refresh, err)
		}
	}
}
