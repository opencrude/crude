package langserver

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"crude/insight/facts"
	"crude/internal/fileuri"
	"crude/internal/sysload"
	"crude/lsp/lspclient"
	"crude/lsp/lspclient/lspclienttest"
	"crude/types/insight"
	"crude/types/setting"
)

func countCalls(calls []string, prefix string) int {
	n := 0
	for _, call := range calls {
		if strings.HasPrefix(call, prefix) {
			n++
		}
	}
	return n
}

// Checking a closed file must not cost the files that are open: the server
// sees nothing new, so open files are not sent again and keep their results.
// The checked file keeps its result after the view closes, as a project
// result that Problems counts.
func TestDiskViewLeavesOpenFilesAloneAndKeepsItsResult(t *testing.T) {
	m, r, root := probeManager(t)
	open := filepath.Join(root, "open.go")
	source := editorSource(t, m, open, "package main\n")
	awaitLSP(t, func() bool { return len(r.Snapshot()) == 1 })
	client := r.Snapshot()[0]
	waitDiagnosticSend(t, m, client, source)
	client.Emit(client.Publication(open, []insight.LSPDiagnostic{{Message: "open problem", Severity: insight.DiagError}}))
	if batch, ok := m.FileDiagnostics(open); !ok || !batch.HasExactSource() {
		t.Fatalf("open file result = %+v, present=%v", batch, ok)
	}
	before := client.Snapshot()

	closed := filepath.Join(root, "closed.go")
	createFile(t, closed, "package main\n")
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if _, settled, _, err := m.ProbeDiagnostics(ctx, closed); err != nil || !settled {
		t.Fatalf("probe settled=%v err=%v", settled, err)
	}
	awaitLSP(t, func() bool { return slices.Contains(client.Snapshot(), "close:closed.go") })

	after := client.Snapshot()[len(before):]
	if n := countCalls(after, "change:open.go"); n != 0 {
		t.Fatalf("checking a closed file sent the open file again %d times: %v", n, after)
	}
	if batch, _ := m.FileDiagnostics(open); !batch.HasExactSource() || batch.State == insight.Stale {
		t.Fatalf("checking a closed file made the open file's result out of date: %+v", batch)
	}
	batch, ok := m.FileDiagnostics(closed)
	if !ok || !batch.FromProjectCheck() || len(batch.Diagnostics) != 1 {
		t.Fatalf("closed file result after the view closed = %+v, present=%v", batch, ok)
	}
	if summary := m.ProjectInsights(); summary.Errors != 2 || summary.FilesAffected != 2 {
		t.Fatalf("Problems does not count both files: %+v", summary)
	}
}

// A replacement server must answer before the prior finding leaves the list.
// A quiet new process says nothing about a particular file.
func TestRestartedServerReplacesOnlyAnAnsweredClosedFile(t *testing.T) {
	m, r, root := probeManager(t)
	open := filepath.Join(root, "open.go")
	editorSource(t, m, open, "package main\n")
	closed := filepath.Join(root, "closed.go")
	createFile(t, closed, "package main\n")
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if _, settled, _, err := m.ProbeDiagnostics(ctx, closed); err != nil || !settled {
		t.Fatalf("probe settled=%v err=%v", settled, err)
	}
	if batch, _ := m.FileDiagnostics(closed); !batch.FromProjectCheck() {
		t.Fatalf("closed file result = %+v", batch)
	}

	settings := m.Settings()
	settings.UpdateDebounceMS++
	m.SetSettings(settings)
	awaitLSP(t, func() bool {
		h := m.ServerHealthSnapshots()
		return len(r.Snapshot()) == 2 && len(h) == 1 && h[0].Connected
	})
	if batch, ok := m.FileDiagnostics(closed); !ok || batch.State != insight.Stale {
		t.Fatalf("before the new server settled the old result must stay out of date: %+v, present=%v", batch, ok)
	}
	m.mu.Lock()
	m.tickProjectCheckLocked(time.Now().Add(time.Hour))
	m.mu.Unlock()
	if batch, ok := m.FileDiagnostics(closed); !ok || !batch.Freshness.Superseded() || batch.Counted() {
		t.Fatalf("silence replaced the last finding instead of leaving it out of date: %+v", batch)
	}
	r.Snapshot()[1].EmitUnopened(closed, insight.LSPDiagnostic{Message: "new issue", Severity: insight.DiagError})
	awaitLSP(t, func() bool {
		batch, ok := m.FileDiagnostics(closed)
		return ok && batch.Counted() && len(batch.Diagnostics) == 1 && batch.Diagnostics[0].Message == "new issue"
	})
	if summary := m.ProjectInsights(); summary.DiagnosticsStale != 0 {
		t.Fatalf("out-of-date rows remain: %+v", summary)
	}
}

// The project check opens each closed file of a server that does not report
// closed files, skips vendored code, keeps every result and
// never sends the open file again. Turning it off stops it. A server that
// reports complete results for closed files (the fixture server) is not asked.
func TestProjectCheckCoversAllEligibleFiles(t *testing.T) {
	lspclienttest.UseFixturePack(t)
	m, r, root := probeManager(t)
	writeTree(t, filepath.Join(root, "fixture.project"), "")
	open := filepath.Join(root, "open.fxl")
	source := editorSource(t, m, open, "source\n")
	awaitLSP(t, func() bool { return len(r.Snapshot()) == 1 })
	projectClient := r.Snapshot()[0]
	waitDiagnosticSend(t, m, projectClient, source)

	files := []string{filepath.Join(root, "a.py"), filepath.Join(root, "pkg", "b.py")}
	vendored := filepath.Join(root, "third_party", "lib", "c.py")
	project := filepath.Join(root, "closed.fxl")
	for _, path := range append(slices.Clone(files), vendored, project) {
		mkdir(t, filepath.Dir(path))
		createFile(t, path, "x = 1\n")
	}
	projectCalls := len(projectClient.Snapshot())
	startProjectCheck(t, m, root, map[string][]string{"python": append(slices.Clone(files), vendored), "fixturelang": {open, project}})

	for _, path := range files {
		awaitProjectFact(t, m, path)
	}
	if _, ok := m.FileDiagnostics(vendored); ok {
		t.Fatal("the project check spent time on vendored code")
	}
	if _, ok := m.FileDiagnostics(project); ok {
		t.Fatal("the project check asked a server that reports the project itself")
	}
	if calls := projectClient.Snapshot()[projectCalls:]; len(calls) != 0 {
		t.Fatalf("the project check sent traffic to a native reporter: %v", calls)
	}
	clients := r.Snapshot()
	if len(clients) != 2 {
		t.Fatalf("servers started: %d", len(clients))
	}
	calls := clients[1].Snapshot()
	for _, name := range []string{"a.py", "b.py"} {
		if !slices.Contains(calls, "open:"+name+":python:x = 1\n") {
			t.Fatalf("missing fallback open: %v", calls)
		}
	}
	awaitLSP(t, func() bool { return len(m.ProjectInsights().Analysis) == 0 })

	// A changed file is checked again; with the check off it is not.
	settings := m.Settings()
	settings.ProjectCheck = setting.ProjectCheckOff
	m.SetSettings(settings)
	m.mu.Lock()
	m.invalidateCheckedFactsLocked(files[0])
	m.mu.Unlock()
	time.Sleep(1500 * time.Millisecond)
	if batch, _ := m.FileDiagnostics(files[0]); batch.State != insight.Stale {
		t.Fatalf("the check ran while it was off: %+v", batch)
	}
	settings.ProjectCheck = setting.ProjectCheckIdle
	m.SetSettings(settings)
	awaitProjectFact(t, m, files[0])
}

func awaitProjectFact(t *testing.T, m *Manager, path string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if batch, ok := m.FileDiagnostics(path); ok && batch.FromProjectCheck() {
			return
		}
		if time.Now().After(deadline) {
			batch, ok := m.FileDiagnostics(path)
			t.Fatalf("%s was not checked: present=%v state=%q unchecked=%+v project=%+v servers=%+v", filepath.Base(path), ok, batch.State, m.UncheckedFiles(), m.ProjectInsights(), m.ServerHealthSnapshots())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// The reported journey: a trusted project with no open file and no server
// that reports the project. The published assembly plan alone starts the
// check, and Problems gets the closed file's result.
func TestProjectCheckStartsFromAssemblyWithoutOpenFiles(t *testing.T) {
	m, _, root := probeManager(t)
	path := filepath.Join(root, "main.py")
	createFile(t, path, "x: int = 'text'\n")
	m.mu.Lock()
	generation := m.assemblyRequested
	m.mu.Unlock()
	m.publishAssembly(t.Context(), &assemblyDiscovery{root: root, languages: map[string]*discoveredLanguage{
		"python": {id: "python", name: "Python", files: 1, sample: path, paths: []string{path}},
	}}, insight.AssemblyPlan{State: insight.AssemblyReady, Generation: generation, Languages: []insight.AssemblyLanguage{{ID: "python", Status: insight.ToolReady}}})
	awaitProjectFact(t, m, path)
	if summary := m.ProjectInsights(); summary.Errors != 1 || summary.FilesAffected != 1 {
		t.Fatalf("Problems does not count the closed file: %+v", summary)
	}
}

// Found live with pyright: a server that checks only open files clears the
// file's results when it closes. That empty report must neither erase the
// result Crude kept nor make Crude treat the server as one that reports the
// project, which would stop the project check for its language.
func TestCloseTimeClearingKeepsTheCheckedResult(t *testing.T) {
	m, r, root := probeManager(t)
	path := filepath.Join(root, "main.py")
	createFile(t, path, "x: int = 'text'\n")
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if _, settled, _, err := m.ProbeDiagnostics(ctx, path); err != nil || !settled {
		t.Fatalf("probe settled=%v err=%v", settled, err)
	}
	client := r.Snapshot()[0]
	awaitLSP(t, func() bool { return slices.Contains(client.Snapshot(), "close:main.py") })
	client.EmitUnopened(path)
	if batch, ok := m.FileDiagnostics(path); !ok || !batch.FromProjectCheck() || len(batch.Diagnostics) != 1 {
		t.Fatalf("the close-time clearing erased the checked result: %+v, present=%v", batch, ok)
	}
	for _, h := range m.ServerHealthSnapshots() {
		if h.Scope == insight.CoverageProject {
			t.Fatal("a close-time report promoted the server")
		}
	}
}

type heldCleanCheckRuntime struct {
	*lspclienttest.Runtime
	ready chan<- struct{}
	allow <-chan struct{}
}

func (r heldCleanCheckRuntime) NewClient(spec setting.LSPServerSpec, root string, admit func() error) lspclient.Client {
	return heldCleanCheckClient{Client: r.Runtime.NewClient(spec, root, admit).(*lspclienttest.Client), ready: r.ready, allow: r.allow}
}

type heldCleanCheckClient struct {
	*lspclienttest.Client
	ready chan<- struct{}
	allow <-chan struct{}
}

func (c heldCleanCheckClient) AwaitDiagnostics(ctx context.Context, path string) (insight.DiagnosticPublication, bool) {
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "fixed\n" {
		return c.Client.AwaitDiagnostics(ctx, path)
	}
	select {
	case c.ready <- struct{}{}:
	case <-ctx.Done():
		return insight.DiagnosticPublication{}, false
	}
	select {
	case <-c.allow:
		p := c.Publication(path, nil)
		p.ReportedVersion, p.Arrival = nil, true
		c.Emit(p)
		return p, true
	case <-ctx.Done():
		return insight.DiagnosticPublication{}, false
	}
}

// A borrowed view keeps the file's status while the server is working, then
// removes it on an actual empty report. An unanswered view or a clean receipt
// alone cannot justify either transition.
func TestClosedFileStaysListedUntilCleanReport(t *testing.T) {
	m, runtime, root := probeManager(t)
	ready := make(chan struct{}, 1)
	allow := make(chan struct{})
	defer close(allow)
	m.SetRuntime(heldCleanCheckRuntime{Runtime: runtime, ready: ready, allow: allow})
	path := filepath.Join(root, "broken.py")
	createFile(t, path, "broken\n")
	// Closing the editor keeps a clean canonical document. An actual
	// unversioned answer to the later disk check can clear its old finding
	// even though that check borrowed the retained document to read the file.
	src := sourcesOf(t, m, root)
	doc := src.Open(path)
	src.CloseView(path)
	startProjectCheck(t, m, root, map[string][]string{"python": {path}})
	awaitProjectFact(t, m, path)
	awaitProjectCheckEnd(t, m)
	if got := m.ProjectInsights().Errors; got != 1 {
		t.Fatalf("initial finding count = %d", got)
	}
	createFile(t, path, "fixed\n")
	src.Edit(doc.ID, "fixed\n")
	m.NotifyWatchedFilesChanged(t.Context(), path, lspFileChanged)
	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		t.Fatal("the changed file did not reach its server")
	}
	if got, ok := m.FileDiagnostics(path); !ok || got.Freshness != insight.FreshRechecking || m.ProjectInsights().Errors != 0 {
		t.Fatalf("borrowing the file removed its checking status or kept the old count: %+v", got)
	}
	allow <- struct{}{}
	awaitProjectCheckEnd(t, m)
	if got, ok := m.FileDiagnostics(path); ok || m.ProjectInsights().DiagnosticsObserved != 1 {
		t.Fatalf("a clean report left the previous finding/state: %+v", got)
	}
}

// The check yields to the computer, not only to typing: on battery power and
// under contention it waits and says why; once the computer is free it goes
// on. Always is the user's override and checks anyway.
func TestProjectCheckYieldsToBatteryAndContention(t *testing.T) {
	m, _, root := probeManager(t)
	path := filepath.Join(root, "main.py")
	createFile(t, path, "x: int = 'text'\n")
	var mu sync.Mutex
	load := sysload.Sample{PowerKnown: true, OnBattery: true, CPUPressure: 0, MemoryPressure: 0, IOPressure: 0,
		IdleCores: -1, MemoryKnown: true, AvailableMemory: 8 << 30}
	m.mu.Lock()
	m.loadProbe = func() sysload.Sample { mu.Lock(); defer mu.Unlock(); return load }
	generation := m.assemblyRequested
	m.mu.Unlock()
	m.publishAssembly(t.Context(), &assemblyDiscovery{root: root, languages: map[string]*discoveredLanguage{
		"python": {id: "python", name: "Python", files: 1, sample: path, paths: []string{path}},
	}}, insight.AssemblyPlan{State: insight.AssemblyReady, Generation: generation, Languages: []insight.AssemblyLanguage{{ID: "python", Status: insight.ToolReady}}})

	waits := func(reason string) {
		t.Helper()
		awaitLSP(t, func() bool { return m.ProjectInsights().ProjectCheckWait == reason })
		if _, ok := m.FileDiagnostics(path); ok {
			t.Fatalf("the check ran while it should wait %s", reason)
		}
	}
	waits("on battery power")
	mu.Lock()
	load.OnBattery, load.IOPressure = false, 0.5
	mu.Unlock()
	waits("while the computer is busy")
	mu.Lock()
	load.IOPressure, load.AvailableMemory = 0, 64<<20
	mu.Unlock()
	waits("for free memory")

	// The user decides: Always checks on battery, under load and without free
	// memory, as Windows Search does with backoff turned off.
	mu.Lock()
	load.OnBattery, load.IOPressure = true, 0.5
	mu.Unlock()
	settings := m.Settings()
	settings.ProjectCheck = setting.ProjectCheckAlways
	m.SetSettings(settings)
	awaitProjectFact(t, m, path)
}

// Found live under a CPU load: the first sample of the computer has no
// interval, so it said nothing and the first file ran at once. An unmeasured
// computer is not an idle one.
func TestProjectCheckWaitsForAFirstMeasurement(t *testing.T) {
	m, _, root := probeManager(t)
	path := filepath.Join(root, "main.py")
	createFile(t, path, "x: int = 'text'\n")
	var mu sync.Mutex
	load := sysload.Sample{PowerKnown: true, Warming: true, CPUPressure: -1, MemoryPressure: -1, IOPressure: -1,
		IdleCores: -1, MemoryKnown: true, AvailableMemory: 8 << 30}
	m.mu.Lock()
	m.loadProbe = func() sysload.Sample { mu.Lock(); defer mu.Unlock(); return load }
	generation := m.assemblyRequested
	m.mu.Unlock()
	m.publishAssembly(t.Context(), &assemblyDiscovery{root: root, languages: map[string]*discoveredLanguage{
		"python": {id: "python", name: "Python", files: 1, sample: path, paths: []string{path}},
	}}, insight.AssemblyPlan{State: insight.AssemblyReady, Generation: generation, Languages: []insight.AssemblyLanguage{{ID: "python", Status: insight.ToolReady}}})
	awaitLSP(t, func() bool { m.mu.Lock(); defer m.mu.Unlock(); return m.checkRunning })
	time.Sleep(1200 * time.Millisecond)
	if _, ok := m.FileDiagnostics(path); ok {
		t.Fatal("the check ran before it measured the computer")
	}
	mu.Lock()
	load.Warming, load.CPUPressure, load.MemoryPressure, load.IOPressure = false, 0, 0, 0
	mu.Unlock()
	awaitProjectFact(t, m, path)
}

// The reported cycle: with more servers than the limit, the project check
// started one server, which evicted another, and the eviction marked the
// evicted server's results for closed files out of date. The next pass
// checked those files again and evicted the first server, without end.
// Crude's results for closed files describe the files on disk, so a stopped
// server leaves them current and the check ends after one pass.
func TestProjectCheckEndsWhenServersTakeTurns(t *testing.T) {
	m, r, root := probeManager(t)
	settings := m.Settings()
	settings.MaxServers = 1
	m.SetSettings(settings)
	python := []string{filepath.Join(root, "a.py"), filepath.Join(root, "b.py")}
	c := []string{filepath.Join(root, "a.c"), filepath.Join(root, "b.c")}
	for _, path := range append(slices.Clone(python), c...) {
		createFile(t, path, "x\n")
	}
	startProjectCheck(t, m, root, map[string][]string{"python": python, "c": c})

	all := append(slices.Clone(python), c...)
	for _, path := range all {
		awaitProjectFact(t, m, path)
	}
	awaitLSP(t, func() bool { return len(m.ProjectInsights().Analysis) == 0 })
	started := len(r.Snapshot())
	// Retire the final process and wait on its actual removal, not elapsed time.
	m.mu.Lock()
	for _, state := range m.states {
		m.retireLocked(state)
	}
	m.signalLocked()
	m.mu.Unlock()
	awaitLSP(t, func() bool { return len(m.ServerHealthSnapshots()) == 0 })
	m.mu.Lock()
	queue := uncheckedQueue(m)
	m.mu.Unlock()
	if len(queue) != 0 {
		t.Fatalf("retiring servers queued already checked files: %+v", queue)
	}
	if now := len(r.Snapshot()); now != started {
		t.Fatalf("the project check kept starting servers after it had checked every file: %d, then %d", started, now)
	}
	for _, path := range all {
		if batch, ok := m.FileDiagnostics(path); !ok || batch.State == insight.Stale || !batch.FromProjectCheck() {
			t.Fatalf("%s lost its result when its server stopped: %+v, present=%v", filepath.Base(path), batch, ok)
		}
	}
	if summary := m.ProjectInsights(); summary.FilesAffected != len(all) || summary.DiagnosticsStale != 0 {
		t.Fatalf("Problems does not show every closed file as current: %+v", summary)
	}
}

// Restart is an explicit request to refresh this server's closed files, unlike
// an idle stop or eviction. Exercise the same entry point as Settings and agents.
func TestRestartServerRechecksClosedFiles(t *testing.T) {
	m, r, root := probeManager(t)
	path := filepath.Join(root, "main.py")
	createFile(t, path, "x = 1\n")
	startProjectCheck(t, m, root, map[string][]string{"python": {path}})
	awaitProjectFact(t, m, path)
	awaitProjectCheckEnd(t, m)
	before, _ := m.FileDiagnostics(path)
	health := m.ServerHealthSnapshots()
	if len(health) != 1 || !m.RestartServer(health[0].ID) {
		t.Fatal("could not restart checked server")
	}
	awaitLSP(t, func() bool {
		after, ok := m.FileDiagnostics(path)
		return ok && after.ID != before.ID && after.State != insight.Stale && len(r.Snapshot()) == 2
	})
}

func uncheckedQueue(m *Manager) []string {
	var out []string
	for path, key := range m.inventory.owners {
		if m.checkNeededLocked(path, key) {
			out = append(out, path)
		}
	}
	return out
}

func startProjectCheck(t *testing.T, m *Manager, root string, files map[string][]string) {
	t.Helper()
	d := &assemblyDiscovery{root: root, languages: map[string]*discoveredLanguage{}}
	for id, paths := range files {
		d.languages[id] = &discoveredLanguage{id: id, paths: paths}
	}
	m.mu.Lock()
	m.lastEdit = time.Time{}
	gen := m.assemblyRequested
	m.mu.Unlock()
	plan := insight.AssemblyPlan{Generation: gen}
	for id := range files {
		plan.Languages = append(plan.Languages, insight.AssemblyLanguage{ID: id, Status: insight.ToolReady})
	}
	m.publishAssembly(t.Context(), d, plan)
}

func awaitProjectCheckEnd(t *testing.T, m *Manager) {
	t.Helper()
	awaitLSP(t, func() bool { m.mu.Lock(); defer m.mu.Unlock(); return !m.checkRunning && !m.checkPending })
}

// A launch started by the project sweep must use the same watch contract as
// one started from an editor. Forwarding its own output can make it rebuild
// and repeatedly clear the same diagnostics without any source change.
func TestProjectCheckDoesNotNotifyAServerOfItsOwnOutput(t *testing.T) {
	m, r, root := probeManager(t)
	source := filepath.Join(root, "lib.rs")
	createFile(t, filepath.Join(root, "Cargo.toml"), "[package]\nname=\"fixture\"\nversion=\"0.1.0\"\n")
	createFile(t, source, "fn test() { unknown(); }\n")
	startProjectCheck(t, m, root, map[string][]string{"rust": {source}})
	awaitProjectFact(t, m, source)
	awaitProjectCheckEnd(t, m)
	client := r.Snapshot()[0]
	before := m.ProjectInsights()
	m.NotifyWatchedFilesChanged(t.Context(), filepath.Join(root, "target", "cargo-output"), lspFileChanged)
	if calls := client.Snapshot(); slices.Contains(calls, "watch:cargo-output:2") {
		t.Fatalf("the server received its own output: %v", calls)
	}
	if after := m.ProjectInsights(); after.Errors != before.Errors || after.DiagnosticsStale != before.DiagnosticsStale {
		t.Fatalf("an output event changed the findings: before=%+v after=%+v", before, after)
	}
	m.NotifyWatchedFilesChanged(t.Context(), filepath.Join(root, "Cargo.toml"), lspFileChanged)
	if calls := client.Snapshot(); !slices.Contains(calls, "watch:Cargo.toml:2") {
		t.Fatalf("the check dropped a source input event: %v", calls)
	}
}

type silentCheckRuntime struct{ *lspclienttest.Runtime }
type silentCheckClient struct{ *lspclienttest.Client }

func (r silentCheckRuntime) NewClient(spec setting.LSPServerSpec, root string, admit func() error) lspclient.Client {
	return &silentCheckClient{r.Runtime.NewClient(spec, root, admit).(*lspclienttest.Client)}
}
func (c *silentCheckClient) AwaitDiagnostics(context.Context, string) (insight.DiagnosticPublication, bool) {
	return insight.DiagnosticPublication{}, false
}

func TestProjectCheckDoesNotRestartAServerThatGivesNoResult(t *testing.T) {
	m, r, root := probeManager(t)
	m.SetRuntime(silentCheckRuntime{r})
	settings := m.Settings()
	settings.MaxServers = 1
	m.SetSettings(settings)
	paths := []string{filepath.Join(root, "main.py"), filepath.Join(root, "main.c")}
	for _, path := range paths {
		createFile(t, path, "x\n")
	}
	startProjectCheck(t, m, root, map[string][]string{"python": {paths[0]}, "c": {paths[1]}})
	awaitLSP(t, func() bool { return len(r.Snapshot()) >= 2 })
	awaitProjectCheckEnd(t, m)
	// Unrelated watch events must not retry silent files or start another pass.
	m.NotifyWatchedFilesChanged(t.Context(), filepath.Join(root, "notes.txt"), 2)
	m.mu.Lock()
	for _, state := range m.states {
		m.retireLocked(state)
	}
	queue := uncheckedQueue(m)
	pending := m.checkPending
	m.signalLocked()
	m.mu.Unlock()
	if len(queue) != 0 || pending {
		t.Fatalf("silent files queued again: queue=%+v pending=%v", queue, pending)
	}
	awaitLSP(t, func() bool { return len(m.ServerHealthSnapshots()) == 0 })
	if len(r.Snapshot()) != 2 {
		t.Fatalf("silent check kept starting servers: %d", len(r.Snapshot()))
	}
}

func TestWatchEventWithoutCheckedResultStartsNoPass(t *testing.T) {
	m, _, root := probeManager(t)
	m.mu.Lock()
	m.checkPending = false
	m.mu.Unlock()
	m.NotifyWatchedFilesChanged(t.Context(), filepath.Join(root, "notes.txt"), 2)
	m.mu.Lock()
	pending := m.checkPending
	m.mu.Unlock()
	if pending {
		t.Fatal("unrelated watch event scheduled a closed-file check")
	}
}

func TestFullFactStoreDoesNotFailTheServer(t *testing.T) {
	m, r, root := probeManager(t)
	store, err := facts.New(1, 10)
	if err != nil {
		t.Fatal(err)
	}
	b := insight.Boundary{
		Source:  insight.Source{WorkspaceGeneration: "w", DocumentID: "occupied", Path: filepath.Join(root, "old.py"), Lifetime: "s", Revision: 1, Kind: insight.SourceDisk},
		Context: insight.Context{ID: "k", Root: root, Generation: 1}, Producer: insight.Producer{InstanceID: "s", Provider: "checker", ToolIdentity: "tool"},
	}
	if err := store.Observe(b); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	m.sources.(*testSources).store = store
	m.mu.Unlock()
	path := filepath.Join(root, "main.py")
	source := editorSource(t, m, path, "x\n")
	awaitLSP(t, func() bool {
		h := m.ServerHealthSnapshots()
		if len(h) == 1 && h[0].Status == "Failed" {
			t.Fatalf("capacity exhaustion failed a healthy server: %+v", h[0])
		}
		return len(r.Snapshot()) == 1 && len(r.Snapshot()[0].Snapshot()) != 0
	})
	waitDiagnosticSend(t, m, r.Snapshot()[0], source)
	if got := m.ProjectInsights(); got.DiagnosticsLimited == 0 {
		t.Fatalf("capacity limit was not reported: %+v", got)
	}
}

func TestProjectCheckUsesResolvedProviderIdentity(t *testing.T) {
	m, _, root := probeManager(t)
	path := filepath.Join(root, "main.py")
	createFile(t, path, "x\n")
	if _, settled, _, err := m.ProbeDiagnostics(t.Context(), path); err != nil || !settled {
		t.Fatalf("probe: %v", err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	spec, _ := m.resolveServerLocked(path)
	m.toolPaths = map[assemblyToolKey]string{{spec.ServerID, spec.Command}: filepath.Join(root, "new-checker")}
	next, _ := m.resolveServerLocked(path)
	if !m.checkNeededLocked(path, lspServerKey(fileuri.FromPath(root), next)) {
		t.Fatal("old launch result suppressed the new provider")
	}
}

func TestProjectWatchRecoveryRechecksCheckedFiles(t *testing.T) {
	m, _, root := probeManager(t)
	path := filepath.Join(root, "main.py")
	createFile(t, path, "x\n")
	if _, settled, _, err := m.ProbeDiagnostics(t.Context(), path); err != nil || !settled {
		t.Fatalf("probe: %v", err)
	}
	m.mu.Lock()
	m.checkPending = false
	m.rememberProjectCheckLocked(filepath.Join(root, "silent.py"), "pyright-langserver", "", "No result")
	m.mu.Unlock()
	m.SetProjectWatchReliable(false)
	m.SetProjectWatchReliable(true)
	m.mu.Lock()
	pending, attempts := m.checkPending, len(m.checkResults)
	m.mu.Unlock()
	batch, _ := m.FileDiagnostics(path)
	if !pending || attempts != 0 || batch.State != insight.Stale {
		t.Fatalf("watch recovery retained trusted checks: pending=%v attempts=%d fact=%+v", pending, attempts, batch)
	}
}

func TestProjectCheckReservesFactCapacityForOpenDocuments(t *testing.T) {
	m, r, root := probeManager(t)
	store, err := facts.New(3, 20)
	if err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	m.sources.(*testSources).store = store
	m.mu.Unlock()
	paths := []string{filepath.Join(root, "a.py"), filepath.Join(root, "b.py"), filepath.Join(root, "c.py")}
	for _, path := range paths {
		createFile(t, path, "x\n")
	}
	startProjectCheck(t, m, root, map[string][]string{"python": paths})
	awaitProjectFact(t, m, paths[0])
	awaitProjectFact(t, m, paths[1])
	awaitProjectCheckEnd(t, m)
	if summary := m.ProjectInsights(); summary.ProjectCheckUnchecked != 1 {
		t.Fatalf("limited closed-file coverage not reported: %+v", summary)
	}
	if usage := store.Usage(); usage.Documents != 2 {
		t.Fatalf("background check spent editor reserve: %+v", usage)
	}
	open := filepath.Join(root, "open.py")
	source := editorSource(t, m, open, "x\n")
	waitDiagnosticSend(t, m, r.Snapshot()[0], source)
	r.Snapshot()[0].Emit(r.Snapshot()[0].Publication(open, []insight.LSPDiagnostic{{Severity: insight.DiagError, Message: "editor problem"}}))
	if batch, ok := m.FileDiagnostics(open); !ok || !batch.HasExactSource() || len(batch.Diagnostics) != 1 {
		t.Fatalf("editor could not use reserve: %+v", batch)
	}
}

// The user's concern: a file that gets no answer while the computer, or the
// language server itself, is busy says nothing about the file. Crude must not
// remember it as unanswerable and give up on the server's other files; it
// tries again later. Without contention, the same silence is remembered, so
// the check still ends instead of asking again and again.
func TestProjectCheckDoesNotBlameAFileForABusyComputer(t *testing.T) {
	m, r, root := probeManager(t)
	m.SetRuntime(silentCheckRuntime{r})
	var mu sync.Mutex
	contended := true
	m.mu.Lock()
	m.contention = func() bool { mu.Lock(); defer mu.Unlock(); return contended }
	m.mu.Unlock()
	paths := []string{filepath.Join(root, "a.py"), filepath.Join(root, "b.py"), filepath.Join(root, "c.py")}
	for _, path := range paths {
		createFile(t, path, "x\n")
	}
	startProjectCheck(t, m, root, map[string][]string{"python": paths})
	awaitLSP(t, func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return !m.checkRunning && m.checkPending && !m.checkRetryAt.IsZero()
	})
	m.mu.Lock()
	remembered, queued := len(m.checkResults), len(uncheckedQueue(m))
	m.mu.Unlock()
	if remembered != 0 || queued != len(paths) || m.ProjectInsights().ProjectCheckUnchecked != 0 {
		t.Fatalf("a busy computer was blamed on the files: remembered=%d queued=%d", remembered, queued)
	}
	if attempts := len(r.Snapshot()); attempts != 1 {
		t.Fatalf("the busy pass started %d servers", attempts)
	}

	// The computer is free again and the retry time has come: now silence
	// is the server's answer, and the pass ends with the files remembered.
	mu.Lock()
	contended = false
	mu.Unlock()
	m.mu.Lock()
	m.checkRetryAt = time.Now()
	m.mu.Unlock()
	awaitProjectCheckEnd(t, m)
	if unchecked := m.ProjectInsights().ProjectCheckUnchecked; unchecked != len(paths) {
		t.Fatalf("unchecked after a quiet pass = %d", unchecked)
	}
}

type busyCheckRuntime struct {
	*lspclienttest.Runtime
	busy *atomic.Bool
}
type busyCheckClient struct {
	*lspclienttest.Client
	busy *atomic.Bool
}

func (r busyCheckRuntime) NewClient(spec setting.LSPServerSpec, root string, admit func() error) lspclient.Client {
	return &busyCheckClient{r.Runtime.NewClient(spec, root, admit).(*lspclienttest.Client), r.busy}
}
func (c *busyCheckClient) Busy() bool { return c.busy.Load() }

// A server that reports its own work in progress (for example indexing)
// loads the computer because Crude started it. That is not the user's load,
// and the check says so: it waits for the server, not "while the computer is
// busy", and goes on when the server is done.
func TestProjectCheckWaitsForItsOwnServerNotForTheComputer(t *testing.T) {
	m, r, root := probeManager(t)
	busy := &atomic.Bool{}
	m.SetRuntime(busyCheckRuntime{r, busy})
	first, second := filepath.Join(root, "a.py"), filepath.Join(root, "b.py")
	createFile(t, first, "x: int = 'text'\n")
	createFile(t, second, "x: int = 'text'\n")
	startProjectCheck(t, m, root, map[string][]string{"python": {first}})
	awaitProjectFact(t, m, first)
	awaitProjectCheckEnd(t, m)
	busy.Store(true)
	startProjectCheck(t, m, root, map[string][]string{"python": {first, second}})
	// Waiting for the server is part of checking, not a pause.
	awaitLSP(t, func() bool {
		ins := m.ProjectInsights()
		for _, row := range ins.Analysis {
			if row.Status == "Waiting "+waitServerPrepares {
				return ins.ProjectCheckWait == "" && ins.ProjectCheckActive
			}
		}
		return false
	})
	if _, ok := m.FileDiagnostics(second); ok {
		t.Fatal("the check sent a file while its server was busy")
	}
	busy.Store(false)
	awaitProjectFact(t, m, second)
}

// Found live: a Dockerfile with problems was deleted (rm -rf of its folder),
// and its problems stayed in Problems as out of date for good, because
// nothing checks a file that no longer exists. A deleted file, or every file
// below a deleted directory, leaves Problems; a file elsewhere keeps its
// result.
func TestDeletedFilesLeaveProblems(t *testing.T) {
	m, _, root := probeManager(t)
	gone := filepath.Join(root, "docker", "Dockerfile")
	kept := filepath.Join(root, "main.py")
	if err := os.MkdirAll(filepath.Dir(gone), 0o755); err != nil {
		t.Fatal(err)
	}
	createFile(t, gone, "x: int = 'text'\n")
	createFile(t, kept, "x: int = 'text'\n")
	containerLanguage, _, ok := m.Settings().LanguageForPath(gone)
	if !ok || containerLanguage == "python" {
		t.Fatal("fixture did not identify Dockerfile and Python as different languages")
	}
	startProjectCheck(t, m, root, map[string][]string{containerLanguage: {gone}, "python": {kept}})
	awaitProjectFact(t, m, gone)
	awaitProjectFact(t, m, kept)
	awaitProjectCheckEnd(t, m)
	if err := os.RemoveAll(filepath.Dir(gone)); err != nil {
		t.Fatal(err)
	}
	m.NotifyWatchedFilesChanged(t.Context(), filepath.Dir(gone), lspFileDeleted)
	if _, ok := m.FileDiagnostics(gone); ok {
		t.Fatal("a file below a deleted directory kept its problems")
	}
	if batch, ok := m.FileDiagnostics(kept); !ok || batch.State == insight.Stale {
		t.Fatalf("a file elsewhere lost its current result: %+v %v", batch, ok)
	}
}

// Found after a real core restart: pyright stopped when it was idle, and its
// issue resolved within seconds although its errors stayed in Problems, so
// Errand never heard about them. Results that Crude keeps for a stopped server
// keep raising the issue until the files change.
func TestLSPIssueOutlivesAnIdleServerStop(t *testing.T) {
	m, _, root := probeManager(t)
	path := filepath.Join(root, "main.py")
	createFile(t, path, "x: int = 'text'\n")
	startProjectCheck(t, m, root, map[string][]string{"python": {path}})
	awaitProjectFact(t, m, path)
	awaitProjectCheckEnd(t, m)
	before := m.ServerHealthSnapshots()
	if len(before) != 1 || before[0].FilesAffected != 1 {
		t.Fatalf("errors in the only checked file produced health %+v", before)
	}
	// An idle stop or an eviction retires the process the same way.
	m.mu.Lock()
	for _, state := range m.states {
		m.retireLocked(state)
	}
	m.mu.Unlock()
	awaitLSP(t, func() bool { m.mu.Lock(); defer m.mu.Unlock(); return len(m.states) == 0 })
	retained := m.RetainedResultHealth()
	if len(retained) != 1 || retained[0].ID != before[0].ID || retained[0].FilesAffected != before[0].FilesAffected ||
		retained[0].FilesTracked != before[0].FilesTracked || retained[0].Scope != before[0].Scope {
		t.Fatalf("a stopped server dropped the results that keep its issue raised: before %+v, retained %+v", before, retained)
	}
	if batch, ok := m.FileDiagnostics(path); !ok || batch.State == insight.Stale {
		t.Fatalf("the stop changed the checked result: %+v %v", batch, ok)
	}
}

// interruptingCheckClient models a project where something writes files while
// Crude checks: each first wait for a file ends early, because a watch event
// made Crude send the file again (live: rust-analyzer's build output under
// target/ while clangd and pyright were checked).
type interruptingCheckRuntime struct {
	*lspclienttest.Runtime
	manager *Manager
	root    string
}
type interruptingCheckClient struct {
	*lspclienttest.Client
	manager     *Manager
	root        string
	interrupted map[string]bool
}

func (r interruptingCheckRuntime) NewClient(spec setting.LSPServerSpec, root string, admit func() error) lspclient.Client {
	return &interruptingCheckClient{Client: r.Runtime.NewClient(spec, root, admit).(*lspclienttest.Client),
		manager: r.manager, root: r.root, interrupted: map[string]bool{}}
}
func (c *interruptingCheckClient) AwaitDiagnostics(ctx context.Context, path string) (insight.DiagnosticPublication, bool) {
	c.Mu.Lock()
	first := !c.interrupted[path]
	c.interrupted[path] = true
	c.Mu.Unlock()
	if first {
		c.manager.NotifyWatchedFilesChanged(ctx, filepath.Join(c.root, "target", "build.log"), 2)
		return insight.DiagnosticPublication{}, false
	}
	return c.Client.AwaitDiagnostics(ctx, path)
}

// Found live: a build that wrote files while Crude checked closed files made
// the first waits end early. Crude counted that as a silent server, gave up
// on it after two files and marked the rest "did not answer", so the
// project's C header never reached Problems or Errand.
func TestProjectCheckWaitsAgainWhenAnOutsideChangeInterruptsIt(t *testing.T) {
	m, r, root := probeManager(t)
	m.SetRuntime(interruptingCheckRuntime{Runtime: r, manager: m, root: root})
	paths := []string{filepath.Join(root, "a.py"), filepath.Join(root, "b.py"), filepath.Join(root, "c.py")}
	for _, path := range paths {
		createFile(t, path, "x\n")
	}
	startProjectCheck(t, m, root, map[string][]string{"python": paths})
	for _, path := range paths {
		awaitProjectFact(t, m, path)
	}
	awaitProjectCheckEnd(t, m)
	if unchecked := m.UncheckedFiles(); len(unchecked) != 0 || m.ProjectInsights().ProjectCheckUnchecked != 0 {
		t.Fatalf("an outside change was blamed on the server: %+v", unchecked)
	}
}

// Refresh is the user's request to check now. A busy computer or battery
// power made the project check wait without end while Problems said it was
// checking again; Refresh now checks the files at once, as Always does, and
// the next passes wait again.
func TestRefreshChecksClosedFilesOnABusyComputer(t *testing.T) {
	m, _, root := probeManager(t)
	path := filepath.Join(root, "main.py")
	createFile(t, path, "x: int = 'text'\n")
	var mu sync.Mutex
	load := sysload.Sample{PowerKnown: true, OnBattery: true, CPUPressure: 0, MemoryPressure: 0.9, IOPressure: 0,
		IdleCores: -1, MemoryKnown: true, AvailableMemory: 8 << 30}
	m.mu.Lock()
	m.loadProbe = func() sysload.Sample { mu.Lock(); defer mu.Unlock(); return load }
	generation := m.assemblyRequested
	m.mu.Unlock()
	m.publishAssembly(t.Context(), &assemblyDiscovery{root: root, languages: map[string]*discoveredLanguage{
		"python": {id: "python", name: "Python", files: 1, sample: path, paths: []string{path}},
	}}, insight.AssemblyPlan{State: insight.AssemblyReady, Generation: generation, Languages: []insight.AssemblyLanguage{{ID: "python", Status: insight.ToolReady}}})
	awaitLSP(t, func() bool { return m.ProjectInsights().ProjectCheckWait == "on battery power" })
	if _, ok := m.FileDiagnostics(path); ok {
		t.Fatal("the check ran on battery power before the user asked")
	}
	m.Recheck()
	awaitProjectFact(t, m, path)
	awaitLSP(t, func() bool { m.mu.Lock(); defer m.mu.Unlock(); return !m.checkRunning && !m.checkNow })
	if m.Settings().ProjectCheckMode() == setting.ProjectCheckAlways {
		t.Fatal("Refresh changed the user's setting")
	}
}

// A lock file is written by its package manager. The closed-file check
// reported Bun's trailing commas as five warnings in a clean project.
func TestProjectCheckSkipsGeneratedLockFiles(t *testing.T) {
	for _, rel := range []string{"bun.lock", "services/edge/bun.lock", "package-lock.json", "a/pnpm-lock.yaml", "Cargo.lock", "uv.lock", "poetry.lock", "composer.lock", "Pipfile.lock", "deno.lock", "flake.lock", ".terraform.lock.hcl"} {
		if !vendoredPath(rel) {
			t.Errorf("%s is checked", rel)
		}
	}
	for _, rel := range []string{"package.json", "src/lock.json", "bun.locked.ts", "my-bun.lock.md", "config/lockfile.yaml"} {
		if vendoredPath(rel) {
			t.Errorf("%s is skipped", rel)
		}
	}
}

type slowCheckRuntime struct{ *lspclienttest.Runtime }
type slowCheckClient struct{ *lspclienttest.Client }

func (r slowCheckRuntime) NewClient(spec setting.LSPServerSpec, root string, admit func() error) lspclient.Client {
	return &slowCheckClient{r.Runtime.NewClient(spec, root, admit).(*lspclienttest.Client)}
}

func (c *slowCheckClient) AwaitDiagnostics(ctx context.Context, path string) (insight.DiagnosticPublication, bool) {
	if filepath.Ext(path) == ".py" {
		select {
		case <-ctx.Done():
			return insight.DiagnosticPublication{}, false
		case <-time.After(150 * time.Millisecond):
		}
	}
	return c.Client.AwaitDiagnostics(ctx, path)
}

// The audit's lurking error: an agent wrote an error into a closed Rust file
// while the check went slowly through another language's files, and the
// error did not show for more than a minute. A changed closed file now comes
// before the rest of the sweep, whichever server it belongs to.
func TestChangedClosedFileIsCheckedBeforeTheRestOfTheSweep(t *testing.T) {
	m, r, root := probeManager(t)
	m.SetRuntime(slowCheckRuntime{r})
	var python []string
	for i := range 16 {
		path := filepath.Join(root, "pkg", "m"+string(rune('a'+i))+".py")
		mkdir(t, filepath.Dir(path))
		createFile(t, path, "x = 1\n")
		python = append(python, path)
	}
	rust := filepath.Join(root, "lib.rs")
	createFile(t, rust, "fn main() {}\n")
	startProjectCheck(t, m, root, map[string][]string{"python": python, "rust": {rust}})
	for _, path := range append(slices.Clone(python), rust) {
		awaitProjectFact(t, m, path)
	}
	awaitProjectCheckEnd(t, m)

	needed := func(paths ...string) int {
		m.mu.Lock()
		defer m.mu.Unlock()
		n := 0
		for _, path := range paths {
			if m.checkNeededLocked(path, m.inventory.owners[path]) {
				n++
			}
		}
		return n
	}
	// The Python files need a new check, as after a configuration change.
	m.mu.Lock()
	m.invalidateCheckedResultsLocked(func(path, _, _ string) bool { return filepath.Ext(path) == ".py" }, "test")
	m.requestProjectCheckLocked()
	m.mu.Unlock()
	awaitLSP(t, func() bool { return needed(python...) < len(python) })
	m.mu.Lock()
	m.invalidateCheckedFactsLocked(rust)
	m.mu.Unlock()
	awaitLSP(t, func() bool { return needed(rust) == 0 })
	if left := needed(python...); left < 4 {
		t.Fatalf("the changed Rust file waited for the Python sweep: %d Python files were left", left)
	}
	awaitLSP(t, func() bool { return needed(python...) == 0 })
}

// A branch switch cancelled the pass while it checked a grey row first; the
// next pass found that file only in its sweep, minutes later, and the row
// stayed grey. Changed files that a pass took and did not check go back to
// the front of the queue.
func TestCancelledPassKeepsChangedFilesFirst(t *testing.T) {
	m, r, root := probeManager(t)
	m.SetRuntime(slowCheckRuntime{r})
	var python []string
	for i := range 16 {
		path := filepath.Join(root, "pkg", "m"+string(rune('a'+i))+".py")
		mkdir(t, filepath.Dir(path))
		createFile(t, path, "x = 1\n")
		python = append(python, path)
	}
	startProjectCheck(t, m, root, map[string][]string{"python": python})
	for _, path := range python {
		awaitProjectFact(t, m, path)
	}
	awaitProjectCheckEnd(t, m)
	needed := func(paths ...string) int {
		m.mu.Lock()
		defer m.mu.Unlock()
		n := 0
		for _, path := range paths {
			// A file in a check has its view open; it is not checked yet.
			if m.documents[path] != nil || m.checkNeededLocked(path, m.inventory.owners[path]) {
				n++
			}
		}
		return n
	}
	// Other files have no retained answers, but only the last one in the
	// sweep has a result on screen that needs to be replaced.
	changed := python[len(python)-1]
	m.mu.Lock()
	m.facts().RemoveMatching(func(b insight.Boundary) bool { return isCheckedFact(b) && b.Source.Path != changed })
	m.invalidateCheckedFactsLocked(changed)
	m.mu.Unlock()
	awaitLSP(t, func() bool { m.mu.Lock(); defer m.mu.Unlock(); return m.checkPaths[changed] })
	m.mu.Lock()
	m.cancelProjectCheckLocked()
	m.mu.Unlock()
	awaitLSP(t, func() bool { return needed(changed) == 0 })
	if left := needed(python...); left < len(python)/2 {
		t.Fatalf("the changed file waited for the sweep after a cancelled pass: %d files were left", left)
	}
	awaitLSP(t, func() bool { return needed(python...) == 0 })
}

// The audit's clean Quarry project listed Cython's generated C files with
// "Python.h not found": a tool writes them, and only the build knows their
// flags. The background check leaves generated files alone.
func TestProjectCheckSkipsGeneratedFiles(t *testing.T) {
	m, r, root := probeManager(t)
	written := filepath.Join(root, "kernels.py")
	// The markers are catalog data: Go's, a failed Cython build's stub
	// (the audit's counted "#error" in stats.c) and .NET's obj/ files.
	generated := map[string]string{
		"kernels_gen.py": "# Code generated by tool; DO NOT EDIT.\nx = 1\n",
		"stats_stub.py":  "#error Do not use this file, it is the result of a failed Cython compilation.\n",
		"assembly.py":    "# <auto-generated/>\nx = 1\n",
	}
	paths := []string{written}
	createFile(t, written, "x = 1\n")
	for name, text := range generated {
		createFile(t, filepath.Join(root, name), text)
		paths = append(paths, filepath.Join(root, name))
	}
	startProjectCheck(t, m, root, map[string][]string{"python": paths})
	awaitProjectFact(t, m, written)
	awaitProjectCheckEnd(t, m)
	for name := range generated {
		if _, ok := m.FileDiagnostics(filepath.Join(root, name)); ok {
			t.Fatalf("the project check reported the generated file %s", name)
		}
		for _, client := range r.Snapshot() {
			for _, call := range client.Snapshot() {
				if strings.HasPrefix(call, "open:"+name) {
					t.Fatalf("the project check opened a generated file: %v", client.Snapshot())
				}
			}
		}
	}
	if unchecked := m.UncheckedFiles(); len(unchecked) != 0 {
		t.Fatalf("a generated file was reported as a failed check: %+v", unchecked)
	}
	if got := m.ProjectInsights().DiagnosticsObserved; got != 1 {
		t.Fatalf("expected a report from the one source file, got %d observed results", got)
	}
}

// The audit renamed a field in a closed C header; the never-opened C file
// that used it kept its clean result. A change now checks again the closed
// files of the same server that name the changed file, and only those.
func TestChangedFileRechecksTheClosedFilesThatUseIt(t *testing.T) {
	m, r, root := probeManager(t)
	helper := filepath.Join(root, "helper.py")
	user := filepath.Join(root, "user.py")
	other := filepath.Join(root, "other.py")
	createFile(t, helper, "def f():\n    return 1\n")
	createFile(t, user, "from helper import f\nx = f()\n")
	createFile(t, other, "y = 2\n")
	startProjectCheck(t, m, root, map[string][]string{"python": {helper, user, other}})
	for _, path := range []string{helper, user, other} {
		awaitProjectFact(t, m, path)
	}
	awaitProjectCheckEnd(t, m)
	opens := func(name string) int {
		n := 0
		for _, client := range r.Snapshot() {
			n += countCalls(client.Snapshot(), "open:"+name+":")
		}
		return n
	}
	before := map[string]int{"user.py": opens("user.py"), "other.py": opens("other.py")}
	createFile(t, helper, "def g():\n    return 1\n")
	m.NotifyWatchedFilesChanged(t.Context(), helper, 2)
	awaitLSP(t, func() bool { return opens("user.py") > before["user.py"] })
	awaitProjectCheckEnd(t, m)
	if opens("other.py") != before["other.py"] {
		t.Fatal("a file that does not use the changed file was checked again")
	}
}

// A file that another program just wrote is checked even while the computer
// is busy: it is one file and the likeliest place of a new problem, and a
// build running beside an agent keeps the computer busy for minutes. So are
// its first users: that is where the error of a changed declaration shows.
func TestWrittenClosedFileIsCheckedWhileTheComputerIsBusy(t *testing.T) {
	m, r, root := probeManager(t)
	helper := filepath.Join(root, "helper.py")
	user := filepath.Join(root, "user.py")
	createFile(t, helper, "def f():\n    return 1\n")
	createFile(t, user, "from helper import f\nx = f()\n")
	startProjectCheck(t, m, root, map[string][]string{"python": {helper, user}})
	for _, path := range []string{helper, user} {
		awaitProjectFact(t, m, path)
	}
	awaitProjectCheckEnd(t, m)
	busy := sysload.Sample{PowerKnown: true, IOPressure: 0.5, IdleCores: -1, MemoryKnown: true, AvailableMemory: 8 << 30}
	m.mu.Lock()
	m.loadProbe = func() sysload.Sample { return busy }
	m.mu.Unlock()
	opens := func(name string) int {
		n := 0
		for _, client := range r.Snapshot() {
			n += countCalls(client.Snapshot(), "open:"+name+":")
		}
		return n
	}
	before := map[string]int{"helper.py": opens("helper.py"), "user.py": opens("user.py")}
	createFile(t, helper, "def g():\n    return 1\n")
	m.NotifyWatchedFilesChanged(t.Context(), helper, 2)
	awaitLSP(t, func() bool { return opens("helper.py") > before["helper.py"] })
	// Its first users go with it (projectCheckUrgentUsers); a branch switch
	// with more users than that leaves the rest for an idle computer.
	awaitLSP(t, func() bool { return opens("user.py") > before["user.py"] })
}
