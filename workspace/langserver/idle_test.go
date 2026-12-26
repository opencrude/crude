package langserver

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"crude/lsp/lspclient"
	"crude/types/insight"
	"crude/types/setting"
)

func TestLSPIdleReasonsExplainLazyStartupAndPolicy(t *testing.T) {
	m, runtime, root := lifecycleManager(t)
	if got := m.ProjectInsights(); got.Language.State != insight.LanguageIdle || !strings.Contains(got.Language.Message, "Open a source file") {
		t.Fatalf("enabled unused workspace reason=%+v", got)
	}
	settings := setting.DefaultLSP()
	settings.Enabled = false
	m.SetSettings(settings)
	if got := m.ProjectInsights(); got.Language.State != insight.LanguageOff {
		t.Fatalf("disabled reason=%+v", got)
	}
	path := filepath.Join(root, "main.go")
	editorSource(t, m, path, "package main\n")
	if len(runtime.Snapshot()) != 0 {
		t.Fatal("disabled editor launched a server")
	}
	settings.Enabled, settings.StartOnOpen = true, false
	m.SetSettings(settings)
	if got := m.ProjectInsights(); got.Language.State != insight.LanguageIdle || got.Language.Action != insight.LanguageActionStartServers {
		t.Fatalf("manual startup reason=%+v", got)
	}
	m.StartForWorkspace(root)
	awaitLSP(t, m.ServerReady)
	if got := m.ProjectInsights(); got.Language.State != insight.LanguageReady || got.Language.Label != "" {
		t.Fatalf("connected server retained idle explanation=%+v", got)
	}
	m.Stop()
	if got := m.ProjectInsights(); got.Language.State != insight.LanguageOff {
		t.Fatalf("paused reason=%+v", got)
	}
}

func TestLSPSettingsEnableStartsAlreadyOpenDocumentWithoutReopen(t *testing.T) {
	m, runtime, root := lifecycleManager(t)
	settings := setting.DefaultLSP()
	settings.Enabled = false
	m.SetSettings(settings)
	path := filepath.Join(root, "main.go")
	editorSource(t, m, path, "package main\nvar _ = acceptedUnsavedText\n")
	settings.Enabled = true
	m.SetSettings(settings)
	awaitLSP(t, func() bool {
		clients := runtime.Snapshot()
		return len(clients) == 1 && len(clients[0].Snapshot()) == 1
	})
	if got := runtime.Snapshot()[0].Snapshot()[0]; got != "open:main.go:go:package main\nvar _ = acceptedUnsavedText\n" {
		t.Fatalf("enable lost retained buffer=%q", got)
	}
}

func TestLSPIdleResumeWithoutDocumentsRefreshesReason(t *testing.T) {
	m, runtime, root := lifecycleManager(t)
	m.Stop()
	m.StartForWorkspace(root)
	if got := m.ProjectInsights(); got.Language.State != insight.LanguageIdle {
		t.Fatalf("resume retained paused reason=%+v", got)
	}
	if len(runtime.Snapshot()) != 0 {
		t.Fatal("resume eagerly launched a server without documents")
	}
}

func TestLSPUnsupportedDocumentExplainsNoMatchingServer(t *testing.T) {
	m, runtime, root := lifecycleManager(t)
	editorSource(t, m, filepath.Join(root, "notes.unknownext"), "No language owns this file type.\n")
	if got := m.ProjectInsights(); got.Language.State != insight.LanguageNoServer || !strings.Contains(got.Language.Message, "Language servers settings") {
		t.Fatalf("unmatched source reason=%+v", got)
	}
	if len(runtime.Snapshot()) != 0 {
		t.Fatal("unsupported file launched an arbitrary server")
	}
}

func assertLSPBroadcast(t *testing.T, m *Manager, mutate func()) {
	t.Helper()
	// An earlier mutation, such as a stopped server, can still finish in
	// the background and broadcast once. Check the reuse when it is quiet.
	var version uint64
	var wake <-chan struct{}
	for deadline := time.Now().Add(5 * time.Second); ; {
		var second <-chan struct{}
		version, wake = m.Changed()
		_, second = m.Changed()
		if wake != nil && second == wake {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("unchanged LSP owner did not reuse broadcast")
		}
		time.Sleep(10 * time.Millisecond)
	}
	mutate()
	select {
	case <-wake:
	default:
		t.Fatal("LSP mutation did not broadcast")
	}
	next, nextWake := m.Changed()
	if next <= version || nextWake == wake {
		t.Fatal("LSP mutation did not advance fenced version")
	}
}

func TestLSPChangedDiagnosticsClearAndStop(t *testing.T) {
	m, client, snapshot := diagnosticFixture(t)
	assertLSPBroadcast(t, m, func() {
		client.Emit(client.Publication(snapshot.Path, []insight.LSPDiagnostic{{Severity: insight.DiagError, Message: "bad"}}))
	})
	if m.ProjectInsights().Errors != 1 {
		t.Fatal("diagnostic absent from projection")
	}
	assertLSPBroadcast(t, m, func() { m.StopServer(m.ServerHealthSnapshots()[0].ID) })
	if batch, ok := m.FileDiagnostics(snapshot.Path); !ok || batch.State != insight.Stale || m.ProjectInsights().Errors != 0 {
		t.Fatal("diagnostic retirement lost provenance or retained current counts")
	}
	assertLSPBroadcast(t, m, m.Stop)
	if m.ProjectInsights().Language.State != insight.LanguageOff {
		t.Fatal("stop not projected")
	}
}

func TestLSPChangedBusyCancellationAndPanic(t *testing.T) {
	m := New(nil)
	defer m.Close()
	ctx, cancel := context.WithCancel(t.Context())
	entered, done := make(chan struct{}), make(chan struct{})
	_, wake := m.Changed()
	go func() {
		defer close(done)
		_ = m.trackInflight(func() error { close(entered); <-ctx.Done(); return ctx.Err() })
	}()
	<-entered
	select {
	case <-wake:
	default:
		t.Fatal("query busy did not broadcast")
	}
	if !m.ProjectInsights().ServerBusy {
		t.Fatal("query missing busy state")
	}
	_, wake = m.Changed()
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("query cancellation did not finish")
	}
	select {
	case <-wake:
	default:
		t.Fatal("query cancellation did not broadcast")
	}
	if m.ProjectInsights().ServerBusy {
		t.Fatal("cancelled query remained busy")
	}
	_, wake = m.Changed()
	func() {
		defer func() {
			if recover() == nil {
				t.Error("query panic swallowed")
			}
		}()
		_ = m.trackInflight(func() error { panic("query failure") })
	}()
	select {
	case <-wake:
	default:
		t.Fatal("query failure did not broadcast")
	}
	if m.ProjectInsights().ServerBusy {
		t.Fatal("failed query remained busy")
	}
}

type idleSymbolsClient struct{ lspclient.Client }

func (idleSymbolsClient) Stop() error { return nil }

func (idleSymbolsClient) RequestDocumentSymbols(context.Context, string) []insight.LSPSymbol {
	return []insight.LSPSymbol{{Name: "visibleSymbol"}}
}

func TestLSPChangedSymbols(t *testing.T) {
	m := New(nil)
	defer m.Close()
	trustAnalysis(t, m, t.TempDir())
	path := filepath.Clean("symbols.go")
	// Install a connected, already-synchronized transport so the real request
	// path caches symbols, without starting a process or a lifecycle worker.
	m.mu.Lock()
	m.documents[path] = &lspDocument{key: "server", editor: true, opened: true, revision: 1, syncedRevision: 1}
	m.states["server"] = &lspClientState{status: insight.LSPConnected, client: idleSymbolsClient{}}
	m.mu.Unlock()
	assertLSPBroadcast(t, m, func() { m.RequestDocumentSymbols(t.Context(), path) })
	if m.ProjectInsights().SymbolsCount != 1 || m.DocumentSymbols(path)[0].Name != "visibleSymbol" {
		t.Fatal("symbol result not retained")
	}
}
