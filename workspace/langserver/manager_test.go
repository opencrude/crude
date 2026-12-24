package langserver

import (
	"os"
	"path/filepath"
	"testing"

	"crude/internal/fileuri"
	"crude/types/insight"
	"crude/types/setting"
)

// Logger

type testLogger struct{}

func (testLogger) Info(tag, msg string, pairs ...any)  {}
func (testLogger) Warn(tag, msg string, pairs ...any)  {}
func (testLogger) Error(tag, msg string, pairs ...any) {}
func (testLogger) Debug(tag, msg string, pairs ...any) {}

func TestFileURIPathRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "with space")
	if got, err := fileuri.ToPath(fileuri.FromPath(path)); err != nil || got != filepath.Clean(path) {
		t.Fatalf("file URI round trip = %q, want %q", got, filepath.Clean(path))
	}
}

func createFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func mkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0755); err != nil {
		t.Fatal(err)
	}
}

func TestLSPManager_New(t *testing.T) {
	m := New(testLogger{})
	t.Cleanup(m.Close)
	if m == nil {
		t.Fatal("langserver.New returned nil")
	}
	conn, status, errMsg := m.Status()
	if conn {
		t.Error("new manager should not be connected")
	}
	if status != insight.LSPIdle {
		t.Errorf("new manager status = %d, want insight.LSPIdle", status)
	}
	if errMsg != "" {
		t.Errorf("new manager errMsg = %q, want empty", errMsg)
	}
}

func TestEmptyWorkspaceStaysIdleWithoutServers(t *testing.T) {
	m := New(testLogger{})
	t.Cleanup(m.Close)
	m.StartForWorkspace(t.TempDir())

	if connected, status, detail := m.Status(); connected || status != insight.LSPIdle || detail != "" || len(m.ServerHealthSnapshots()) != 0 {
		t.Fatalf("empty workspace reported a language server: connected=%t status=%v detail=%q", connected, status, detail)
	}
}

func TestLSPManager_FeatureGates(t *testing.T) {
	m := New(testLogger{})
	t.Cleanup(m.Close)
	trustAnalysis(t, m, t.TempDir())
	if !m.ShowDiagnosticsInEditor() || !m.ShowDiagnosticsInTree() || !m.ShowDiagnosticsInStatus() {
		t.Fatal("default LSP settings should show diagnostics in editor, tree, and status")
	}

	off := setting.DefaultLSP()
	off.Enabled = false
	m.SetSettings(off)
	if m.ShowDiagnosticsInEditor() || m.ShowDiagnosticsInTree() || m.ShowDiagnosticsInStatus() {
		t.Fatal("master switch must hide every diagnostic surface")
	}

	s := setting.DefaultLSP()
	s.DiagInEditor = false
	m.SetSettings(s)
	if m.ShowDiagnosticsInEditor() {
		t.Fatal("diag-in-editor off should hide editor underlines")
	}
	if !m.ShowDiagnosticsInTree() {
		t.Fatal("tree diagnostics should stay on when only editor display is off")
	}

	s = setting.DefaultLSP()
	s.Languages["go"] = setting.LSPLanguage{Enabled: false, Command: "gopls"}
	m.SetSettings(s)
	if m.Settings().LanguageEnabled(".go") {
		t.Fatal("disabled go language must not start")
	}
}

func TestLSPManager_QueueFileUpdateCoalescesWithoutBlocking(t *testing.T) {
	m := New(nil)
	path := filepath.Join(t.TempDir(), "queued.go")
	editorSource(t, m, path, "initial")
	t.Cleanup(m.Close)
	editorSource(t, m, path, "first")
	editorSource(t, m, path, "latest")

	m.mu.Lock()
	queued := m.documents[path].text
	timerCount := len(m.updateTimers)
	m.mu.Unlock()
	if queued != "latest" {
		t.Fatalf("queued text=%q", queued)
	}
	if timerCount != 1 {
		t.Fatalf("expected one coalesced timer, got %d", timerCount)
	}

	m.Stop()
	m.mu.Lock()
	remaining := len(m.updateTimers)
	m.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("Stop should cancel queued updates, got %d", remaining)
	}
}

func TestLSPManager_CloseFile_NoClient(t *testing.T) {
	m := New(testLogger{})
	t.Cleanup(m.Close)
	path := filepath.Join(t.TempDir(), "queued.go")
	editorSource(t, m, path, "open with no server")
	editorSource(t, m, path, "pending change")
	m.CloseFile(t.Context(), path, false)
	m.CloseFile(t.Context(), path, false)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.documents[path] != nil || m.updateTimers[path] != nil || m.activeFilePath == path {
		t.Fatal("closing the last editor without a client retained the file or an update")
	}
}

func TestLSPManager_Stop_Idempotent(t *testing.T) {
	m, client, snapshot := diagnosticFixture(t)
	m.Stop()
	m.Stop()
	awaitLSP(t, func() bool {
		client.Mu.Lock()
		defer client.Mu.Unlock()
		return client.Stopped
	})
	if connected, status, detail := m.Status(); connected || status != insight.LSPIdle || detail != "" || m.clientForFile(snapshot.Path) != nil {
		t.Fatalf("stopped client still available: connected=%t status=%v detail=%q", connected, status, detail)
	}
}

func TestLSPManager_AggregateConnectedServerIgnoresBackgroundFailure(t *testing.T) {
	m := New(testLogger{})
	t.Cleanup(m.Close)
	trustAnalysis(t, m, t.TempDir())
	m.mu.Lock()
	m.states["go"] = &lspClientState{
		rootURI: "file:///project",
		cmd:     "gopls",
		status:  insight.LSPConnected,
	}
	m.states["json"] = &lspClientState{
		rootURI: "file:///project",
		cmd:     "vscode-json-language-server",
		status:  insight.LSPFailed,
		err:     "vscode-json-language-server not found in PATH",
	}
	m.recomputeActiveStatusLocked()
	m.mu.Unlock()

	connected, status, errMsg := m.Status()
	if !connected || status != insight.LSPConnected || errMsg != "" {
		t.Fatalf("aggregate status connected=%v status=%v error=%q", connected, status, errMsg)
	}
}

func TestLSPManager_AggregateActiveFileFailureTakesPrecedence(t *testing.T) {
	m := New(testLogger{})
	t.Cleanup(m.Close)
	trustAnalysis(t, m, t.TempDir())
	m.mu.Lock()
	m.activeFilePath = "/project/data.json"
	// Compute the rootURI the same way the production code does so the
	// state key matches regardless of platform (Linux: file:///project,
	// Windows: file://<drive>:\project). The test is about aggregation
	// precedence, not URI formatting.
	rootURI := fileuri.FromPath(filepath.Dir(m.activeFilePath))
	m.documents[m.activeFilePath] = &lspDocument{key: "json"}
	m.states["go"] = &lspClientState{
		rootURI: rootURI,
		cmd:     "gopls",
		status:  insight.LSPConnected,
	}
	m.states["json"] = &lspClientState{
		rootURI: rootURI,
		cmd:     "vscode-json-language-server",
		status:  insight.LSPFailed,
		err:     "vscode-json-language-server not found in PATH",
	}
	m.recomputeActiveStatusLocked()
	m.mu.Unlock()

	connected, status, errMsg := m.Status()
	if connected || status != insight.LSPFailed || errMsg == "" {
		t.Fatalf("active JSON status connected=%v status=%v error=%q", connected, status, errMsg)
	}
}

func TestProjectDiagnosticCounts_Empty(t *testing.T) {
	m := New(testLogger{})
	t.Cleanup(m.Close)
	errs, warns, hints := m.ProjectDiagnosticCounts()
	if errs != 0 || warns != 0 || hints != 0 {
		t.Errorf("expected (0,0,0), got (%d,%d,%d)", errs, warns, hints)
	}
}

func TestClientForFile_UnsupportedExt(t *testing.T) {
	m := New(testLogger{})
	t.Cleanup(m.Close)
	c := m.clientForFile("/tmp/test.xyz")
	if c != nil {
		t.Error("clientForFile should return nil for unsupported extension")
	}
}

func TestClientForFile_NoClient(t *testing.T) {
	m := New(testLogger{})
	t.Cleanup(m.Close)
	c := m.clientForFile("/tmp/test.go")
	if c != nil {
		t.Error("clientForFile should return nil when no server is started")
	}
}

func TestCloseFile_WrongClient(t *testing.T) {
	m, client, snapshot := diagnosticFixture(t)
	client.Emit(client.Publication(snapshot.Path, []insight.LSPDiagnostic{{Message: "keep", Severity: insight.DiagError}}))
	before := requireDiagnostic(t, m, snapshot.Path, "keep")
	m.CloseFile(t.Context(), filepath.Join(t.TempDir(), filepath.Base(snapshot.Path)), false)
	if after := requireDiagnostic(t, m, snapshot.Path, "keep"); after.ID != before.ID || m.clientForFile(snapshot.Path) == nil {
		t.Fatal("closing an unknown path disturbed the open file with the same name")
	}
}

func TestLSPServerHealthCountsCurrentFactsIncludingCleanFiles(t *testing.T) {
	m, r, root, producer := projectFixture(t)
	m.SetProjectProducers([]insight.LSPProjectProducer{producer})
	client := startedProject(t, m, r)
	problem := filepath.Join(root, "util.go")
	clean := filepath.Join(root, "main.go")
	warning := filepath.Join(root, "warning.go")
	client.EmitUnopened(problem, insight.LSPDiagnostic{Message: "problem", Severity: insight.DiagError}, insight.LSPDiagnostic{Message: "info", Severity: insight.DiagInfo}, insight.LSPDiagnostic{Message: "hint", Severity: insight.DiagHint})
	client.EmitUnopened(clean)
	client.EmitUnopened(warning, insight.LSPDiagnostic{Message: "warning", Severity: insight.DiagWarning})
	health := m.ServerHealthSnapshots()[0]
	if health.FilesTracked != 3 || health.FilesAffected != 1 || health.Errors != 1 || health.Warnings != 1 || health.Information != 1 || health.Hints != 1 || health.LastDiagnostics.IsZero() {
		t.Fatalf("server counters omit current files: %+v", health)
	}
	m.mu.Lock()
	m.facts().InvalidateMatching(func(b insight.Boundary) bool { return b.Source.Path == problem }, "File changed.")
	m.mu.Unlock()
	health = m.ServerHealthSnapshots()[0]
	if health.FilesTracked != 2 || health.FilesAffected != 0 || health.Errors != 0 || health.Warnings != 1 {
		t.Fatalf("server counted stale errors: %+v", health)
	}
}
