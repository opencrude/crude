package langserver

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"crude/internal/fileuri"
	"crude/lsp/lspclient/lspclienttest"
	"crude/types/insight"

	"crude/internal/sysload"
)

func awaitLSP(t *testing.T, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !check() {
		if time.Now().After(deadline) {
			t.Fatal("LSP lifecycle did not settle")
		}
		time.Sleep(time.Millisecond)
	}
}
func lifecycleManager(t *testing.T) (*Manager, *lspclienttest.Runtime, string) {
	t.Helper()
	r := &lspclienttest.Runtime{}
	m := New(nil, r)
	// A quiet computer on wall power, so that the project check does not
	// depend on the machine that runs the tests.
	m.loadProbe = func() sysload.Sample {
		return sysload.Sample{PowerKnown: true, IdleCores: -1, MemoryKnown: true, AvailableMemory: 8 << 30}
	}
	m.contention = func() bool { return false }
	root := t.TempDir()
	m.SetWorkspaceRoot(root)
	trustAnalysis(t, m, root)
	t.Cleanup(m.Close)
	return m, r, root
}

func TestLSPDocumentLifetimesAreLazyAndRetainLatestDuringStart(t *testing.T) {
	m, r, root := lifecycleManager(t)
	gate := make(chan struct{})
	r.StartGate = gate
	for _, name := range []string{"main.go", "platform_windows.go", "unopened.go"} {
		createFile(t, filepath.Join(root, name), "package main")
	}
	m.StartForWorkspace(root)
	if len(r.Snapshot()) != 0 {
		t.Fatal("workspace start spawned unused server")
	}
	path := filepath.Join(root, "main.go")
	closed := filepath.Join(root, "closed.go")
	editorSource(t, m, path, "initial")
	editorSource(t, m, closed, "never open")
	awaitLSP(t, func() bool { return len(r.Snapshot()) == 1 })
	editorSource(t, m, path, "latest unsaved")
	closeEditor(t, m, closed)
	close(gate)
	c := r.Snapshot()[0]
	awaitLSP(t, func() bool { return len(c.Snapshot()) == 1 })
	if got := c.Snapshot()[0]; got != "open:main.go:go:latest unsaved" {
		t.Fatalf("startup sync=%s", got)
	}
	editorSource(t, m, path, "latest unsaved")
	m.mu.Lock()
	m.signalLocked()
	m.mu.Unlock()
	time.Sleep(10 * time.Millisecond)
	if len(c.Snapshot()) != 1 {
		t.Fatalf("duplicate didOpen: %v", c.Snapshot())
	}
}

func TestLSPStopRestartRetainsDocumentAndRejectsStaleDiagnostics(t *testing.T) {
	m, r, root := lifecycleManager(t)
	path := filepath.Join(root, "main.go")
	initial := editorSource(t, m, path, "unsaved")
	awaitLSP(t, func() bool { cs := r.Snapshot(); return len(cs) == 1 && len(cs[0].Snapshot()) == 1 })
	old := r.Snapshot()[0]
	waitDiagnosticSend(t, m, old, initial)
	old.Emit(old.Publication(path, []insight.LSPDiagnostic{{Message: "error", Severity: 1}}))
	requireDiagnostic(t, m, path, "error")
	id := m.ServerHealthSnapshots()[0].ID
	if !m.StopServer(id) {
		t.Fatal("stop rejected")
	}
	awaitLSP(t, func() bool { old.Mu.Lock(); defer old.Mu.Unlock(); return old.Stopped })
	editorSource(t, m, path, "kept while stopped")
	old.Emit(old.Publication(path, []insight.LSPDiagnostic{{Message: "stale", Severity: 1}}))
	if batch, _ := m.FileDiagnostics(path); batch.HasExactSource() {
		t.Fatal("stale diagnostics revived stopped state")
	}
	if !m.RestartServer(id) {
		t.Fatal("stopped server lost restart identity")
	}
	awaitLSP(t, func() bool { cs := r.Snapshot(); return len(cs) == 2 && len(cs[1].Snapshot()) == 1 })
	if got := r.Snapshot()[1].Snapshot()[0]; got != "open:main.go:go:kept while stopped" {
		t.Fatal(got)
	}
	old.Emit(old.Publication(path, []insight.LSPDiagnostic{{Message: "old owner", Severity: 1}}))
	if batch, _ := m.FileDiagnostics(path); batch.HasExactSource() {
		t.Fatal("old process wrote new process cache")
	}
	if batch, ok := m.FileDiagnostics(path); !ok || batch.State != insight.Stale {
		t.Fatal("retirement did not retain stale publication evidence")
	}
}

// A missing server is reported as such, and Retry after installing it starts
// the server for the documents still open, without reopening them.
func TestLSPRetryAfterInstallingMissingServer(t *testing.T) {
	m, r, root := lifecycleManager(t)
	r.StartErrs = []error{fmt.Errorf("failed to start process: %w", &exec.Error{Name: "gopls", Err: exec.ErrNotFound})}
	path := filepath.Join(root, "main.go")
	editorSource(t, m, path, "unsaved")
	awaitLSP(t, func() bool { h := m.ServerHealthSnapshots(); return len(h) == 1 && h[0].Error != "" })
	server := m.ServerHealthSnapshots()[0]
	if server.Error != "gopls is not installed or not on PATH. Install it, then choose Retry." {
		t.Fatalf("missing server error = %q", server.Error)
	}
	if !m.RestartServer(server.ID) {
		t.Fatal("retry rejected for a failed server")
	}
	// A successful initialize precedes the worker's didOpen. Wait for the
	// document receipt, not just the connection, before checking its contents.
	awaitLSP(t, func() bool { cs := r.Snapshot(); return len(cs) == 2 && len(cs[1].Snapshot()) > 0 })
	calls := r.Snapshot()[1].Snapshot()
	if len(calls) != 1 || calls[0] != "open:main.go:go:unsaved" {
		t.Fatalf("retry document traffic = %v", calls)
	}
	if h := m.ServerHealthSnapshots(); len(h) != 1 || !h[0].Connected {
		t.Fatalf("retry server health = %+v", h)
	}
}

func TestLSPBudgetWaitsForOwnedShutdownBeforeReplacement(t *testing.T) {
	m, r, root := lifecycleManager(t)
	s := m.Settings()
	s.MaxServers = 1
	m.SetSettings(s)
	stop := make(chan struct{})
	r.StopGate = stop
	a, b := filepath.Join(root, "main.go"), filepath.Join(root, "app.py")
	editorSource(t, m, a, "go")
	awaitLSP(t, func() bool { cs := r.Snapshot(); return len(cs) == 1 && len(cs[0].Snapshot()) == 1 })
	editorSource(t, m, b, "python")
	awaitLSP(t, func() bool {
		for _, h := range m.ServerHealthSnapshots() {
			if h.Status == "Waiting for slot" {
				return true
			}
		}
		return false
	})
	closeEditor(t, m, a)
	time.Sleep(10 * time.Millisecond)
	if len(r.Snapshot()) != 1 {
		t.Fatal("started replacement while old process still alive")
	}
	close(stop)
	awaitLSP(t, func() bool { cs := r.Snapshot(); return len(cs) == 2 && len(cs[1].Snapshot()) == 1 })
	r.Mu.Lock()
	peak := r.Peak
	r.Mu.Unlock()
	if peak != 1 {
		t.Fatalf("process budget peak=%d", peak)
	}
}

func TestLSPCloseJoinsServersAcrossWorkerWake(t *testing.T) {
	// Close races ordinary worker wakeups, as detaching the final editor and
	// publishing server health do during real core teardown. A returned Close
	// must mean the transport was stopped, not just that its worker disappeared.
	root := t.TempDir()
	for attempt := range 250 {
		r := &lspclienttest.Runtime{}
		m := New(nil, r)
		t.Cleanup(m.Close)
		m.SetWorkspaceRoot(root)
		trustAnalysis(t, m, root)
		editorSource(t, m, filepath.Join(root, "main.go"), "package main")
		awaitLSP(t, func() bool { cs := r.Snapshot(); return len(cs) == 1 && len(cs[0].Snapshot()) == 1 })
		started, stopped := make(chan struct{}), make(chan struct{})
		go func() {
			defer close(stopped)
			close(started)
			for {
				m.mu.Lock()
				if m.closed {
					m.mu.Unlock()
					return
				}
				m.signalLocked()
				m.mu.Unlock()
				runtime.Gosched()
			}
		}()
		<-started
		m.Close()
		<-stopped
		m.sources.(*testSources).Close()
		r.Mu.Lock()
		active := r.Active
		r.Mu.Unlock()
		if active != 0 {
			t.Fatalf("Close returned with %d owned language servers on wake %d", active, attempt)
		}
		m.Close() // The terminal join is also idempotent.
	}
}

func TestLSPDisableCancelsPendingStartAndDoesNotResurrect(t *testing.T) {
	m, r, root := lifecycleManager(t)
	gate := make(chan struct{})
	r.StartGate = gate
	editorSource(t, m, filepath.Join(root, "main.go"), "data")
	awaitLSP(t, func() bool { return len(r.Snapshot()) == 1 })
	s := m.Settings()
	s.Enabled = false
	m.SetSettings(s)
	awaitLSP(t, func() bool { return len(m.ServerHealthSnapshots()) == 0 })
	close(gate)
	if connected, _, _ := m.Status(); connected {
		t.Fatal("disabled manager reports connected")
	}
	if len(r.Snapshot()[0].Snapshot()) != 0 {
		t.Fatal("late didOpen after disable")
	}
}

func TestLSPRequestsFlushDebounceAndWatchersDoNotOpenFiles(t *testing.T) {
	m, r, root := lifecycleManager(t)
	path := filepath.Join(root, "main.go")
	editorSource(t, m, path, "initial")
	awaitLSP(t, func() bool { cs := r.Snapshot(); return len(cs) == 1 && len(cs[0].Snapshot()) == 1 })
	editorSource(t, m, path, "changed")
	if _, err := m.RequestCompletions(t.Context(), path, 0, 1, insight.LSPCompletionContext{}); err != nil {
		t.Fatal(err)
	}
	m.NotifyWatchedFilesChanged(t.Context(), filepath.Join(root, "go.mod"), 2)
	m.NotifyWatchedFilesChanged(t.Context(), filepath.Join(root, "external.go"), 2)
	calls := r.Snapshot()[0].Snapshot()
	if len(calls) < 3 || calls[1] != "change:main.go:changed" || calls[2] != "complete" {
		t.Fatalf("stale request context: %v", calls)
	}
	for _, call := range calls[1:] {
		if strings.HasPrefix(call, "open:") {
			t.Fatalf("watcher fabricated overlay: %v", calls)
		}
	}
}

func TestLSPLargeDocumentDoesNotPoisonOtherDocuments(t *testing.T) {
	m, r, root := lifecycleManager(t)
	s := m.Settings()
	s.MaxDocumentBytes = 64
	m.SetSettings(s)
	editorSource(t, m, filepath.Join(root, "large.go"), strings.Repeat("x", 65))
	editorSource(t, m, filepath.Join(root, "small.go"), "small")
	awaitLSP(t, func() bool { cs := r.Snapshot(); return len(cs) == 1 && len(cs[0].Snapshot()) == 1 })
	if got := r.Snapshot()[0].Snapshot()[0]; got != "open:small.go:go:small" {
		t.Fatal(got)
	}
}

func TestLSPIdleProcessEviction(t *testing.T) {
	m, r, root := lifecycleManager(t)
	path := filepath.Join(root, "main.go")
	editorSource(t, m, path, "data")
	awaitLSP(t, func() bool { cs := r.Snapshot(); return len(cs) == 1 && len(cs[0].Snapshot()) == 1 })
	closeEditor(t, m, path)
	m.mu.Lock()
	for _, state := range m.states {
		state.lastUsed = time.Now().Add(-time.Hour)
	}
	m.signalLocked()
	m.mu.Unlock()
	awaitLSP(t, func() bool { return len(m.ServerHealthSnapshots()) == 0 })
}

func TestLSPRootUsesLanguageMarkersAndWorkspaceBoundary(t *testing.T) {
	root := t.TempDir()
	nested := filepath.Join(root, "src", "nested")
	mkdir(t, nested)
	createFile(t, filepath.Join(root, "go.work"), "go 1.25\n")
	createFile(t, filepath.Join(root, "src", "go.mod"), "module nested")
	if got := resolveLSPRoot(filepath.Join(nested, "main.go"), root, []string{"go.work", "go.mod"}, []string{"go.work"}); got != fileuri.FromPath(root) {
		t.Fatal(got)
	}
	createFile(t, filepath.Join(root, "Solution.sln"), "")
	createFile(t, filepath.Join(nested, "Project.csproj"), "")
	if got := resolveLSPRoot(filepath.Join(nested, "Main.cs"), root, []string{"*.sln", "*.csproj"}, []string{"*.sln"}); got != fileuri.FromPath(root) {
		t.Fatal(got)
	}
	if got := resolveLSPRoot(filepath.Join(nested, "test.xyz"), root, nil, nil); got != fileuri.FromPath(root) {
		t.Fatal("fallback fragmented workspace root", got)
	}
	if got := resolveLSPRoot(filepath.Join(nested, "main.go"), nested, []string{"go.work", "go.mod"}, []string{"go.work"}); got != fileuri.FromPath(nested) {
		t.Fatal("escaped workspace boundary", got)
	}
}

// A server that exits by itself starts again with the open documents, as in
// established IDEs. A crash loop stops after a bounded number of restarts and
// says so; the user's explicit Restart then starts it again.
func TestLSPUnexpectedExitRestartsWithinBound(t *testing.T) {
	m, r, root := lifecycleManager(t)
	path := filepath.Join(root, "main.go")
	editorSource(t, m, path, "unsaved")
	connected := func(clients int) func() bool {
		return func() bool {
			h := m.ServerHealthSnapshots()
			cs := r.Snapshot()
			return len(h) == 1 && h[0].Connected && len(cs) == clients && len(cs[clients-1].Snapshot()) == 1
		}
	}
	awaitLSP(t, connected(1))
	for crash := 1; crash <= lspAutomaticRestarts; crash++ {
		close(r.Snapshot()[crash-1].Exited)
		awaitLSP(t, connected(crash+1))
		if got := r.Snapshot()[crash].Snapshot()[0]; got != "open:main.go:go:unsaved" {
			t.Fatalf("restart %d did not reopen the document: %q", crash, got)
		}
	}
	close(r.Snapshot()[lspAutomaticRestarts].Exited)
	awaitLSP(t, func() bool { h := m.ServerHealthSnapshots(); return len(h) == 1 && h[0].Error != "" })
	time.Sleep(50 * time.Millisecond)
	if cs := r.Snapshot(); len(cs) != lspAutomaticRestarts+1 {
		t.Fatalf("crash loop kept restarting: %d processes", len(cs))
	}
	server := m.ServerHealthSnapshots()[0]
	if !strings.Contains(server.Error, "stopped unexpectedly 5 times") {
		t.Fatalf("crash-loop error = %q", server.Error)
	}
	if !m.RestartServer(server.ID) {
		t.Fatal("explicit restart refused after a crash loop")
	}
	awaitLSP(t, connected(lspAutomaticRestarts+2))
}

func TestLSPServerEvidenceSurvivesCrashBudgetAndResetsLiveError(t *testing.T) {
	m, r, root := probeManager(t)
	path := filepath.Join(root, "main.py")
	editorSource(t, m, path, "x\n")
	awaitLSP(t, func() bool { h := m.ServerHealthSnapshots(); return len(h) == 1 && h[0].Connected })
	client := r.Snapshot()[0]
	client.Mu.Lock()
	client.EvidenceLines = []string{"stderr: missing executable"}
	client.ErrorText = "Build tool is missing"
	client.Mu.Unlock()
	health := m.ServerHealthSnapshots()[0]
	if len(health.Evidence) != 1 || health.ErrorMessage == "" {
		t.Fatalf("live evidence missing: %+v", health)
	}
	// Hold the actual joined Stop, making the automatic restart observable.
	stopGate := make(chan struct{})
	releaseStop := sync.OnceFunc(func() { close(stopGate) })
	defer releaseStop()
	client.Mu.Lock()
	client.StopGate = stopGate
	client.Mu.Unlock()
	close(client.Exited)
	awaitLSP(t, func() bool { h := m.ServerHealthSnapshots()[0]; return h.Restarting && h.Restarts == 1 })
	releaseStop()
	awaitLSP(t, func() bool {
		h := m.ServerHealthSnapshots()
		return len(r.Snapshot()) == 2 && len(h) == 1 && h[0].Connected
	})
	health = m.ServerHealthSnapshots()[0]
	if health.Restarting || health.ErrorMessage != "" || len(health.Evidence) != 0 {
		t.Fatalf("new launch inherited evidence or restart state: %+v", health)
	}
	m.mu.Lock()
	m.crashes[health.ID] = []time.Time{time.Now(), time.Now(), time.Now(), time.Now()}
	m.mu.Unlock()
	client = r.Snapshot()[1]
	client.Mu.Lock()
	client.EvidenceLines = []string{"stderr: final failure"}
	client.ErrorText = "Final error"
	client.Mu.Unlock()
	close(client.Exited)
	awaitLSP(t, func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		state := m.states[health.ID]
		return state != nil && state.status == insight.LSPFailed && state.client == nil
	})
	health = m.ServerHealthSnapshots()[0]
	if health.Restarting || health.Restarts != 5 || health.ErrorMessage != "" || len(health.Evidence) != 1 || health.Evidence[0] != "stderr: final failure" {
		t.Fatalf("failed launch lost evidence or promised another restart: %+v", health)
	}
}

// Found in a lab project: taplo did not answer initialize within its time on
// a busy computer and stayed "Could not start" until the user restarted it.
// A start that timed out tries again within the restart budget.
func TestLSPStartTimeoutStartsAgain(t *testing.T) {
	m, r, root := lifecycleManager(t)
	r.StartErrs = []error{fmt.Errorf("initialize request failed: %w", context.DeadlineExceeded)}
	editorSource(t, m, filepath.Join(root, "main.go"), "package main\n")
	awaitLSP(t, func() bool {
		h := m.ServerHealthSnapshots()
		return len(r.Snapshot()) == 2 && len(h) == 1 && h[0].Connected
	})
}
