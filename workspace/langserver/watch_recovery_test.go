package langserver

import (
	"context"
	"crude/lsp/lspclient"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"crude/types/insight"
	"crude/types/setting"
	"crude/workspace/fileio"
)

func TestProjectWatchLossAndRecovery(t *testing.T) {
	m, r, root, producer := projectFixture(t)
	m.SetProjectProducers([]insight.LSPProjectProducer{producer})
	old := startedProject(t, m, r)
	path := filepath.Join(root, "util.go")
	old.EmitUnopened(path, insight.LSPDiagnostic{Message: "old problem", Severity: insight.DiagError})
	m.SetProjectWatchReliable(false)
	m.SetProjectWatchReliable(false)
	batch, ok := m.FileDiagnostics(path)
	if !ok || batch.State != insight.Stale || len(batch.Diagnostics) != 1 {
		t.Fatalf("lost evidence after watch failure: %+v", batch)
	}
	if summary := m.ProjectInsights(); summary.DiagnosticsLimited == 0 || !strings.Contains(summary.CoverageDetail, "incomplete") {
		t.Fatalf("watch failure not visible: %+v", summary)
	}
	old.EmitUnopened(path)
	if batch, _ = m.FileDiagnostics(path); batch.State != insight.Stale || len(batch.Diagnostics) != 1 {
		t.Fatalf("old callback replaced stale evidence: %+v", batch)
	}
	m.SetProjectWatchReliable(true)
	m.SetProjectWatchReliable(true)
	awaitLSP(t, func() bool {
		clients := r.Snapshot()
		if len(clients) != 2 {
			return false
		}
		clients[1].Mu.Lock()
		defer clients[1].Mu.Unlock()
		return clients[1].Started && clients[1].Unopened != nil
	})
	old.EmitUnopened(path)
	if batch, _ = m.FileDiagnostics(path); batch.State != insight.Stale || len(batch.Diagnostics) != 1 {
		t.Fatalf("retired callback replaced evidence: %+v", batch)
	}
	r.Snapshot()[1].EmitUnopened(path, insight.LSPDiagnostic{Message: "new problem", Severity: insight.DiagError})
	if batch, _ = m.FileDiagnostics(path); !batch.FromProjectCheck() || len(batch.Diagnostics) != 1 || batch.Diagnostics[0].Message != "new problem" {
		t.Fatalf("replacement producer did not publish: %+v", batch)
	}
	m.Stop()
	m.SetProjectWatchReliable(false)
	m.SetProjectWatchReliable(true)
	m.mu.Lock()
	paused := m.paused
	m.mu.Unlock()
	if !paused {
		t.Fatal("recovery resumed paused language servers")
	}
	m.Close()
	if got := len(r.Snapshot()); got != 2 {
		t.Fatalf("recovery started a producer while paused: %d", got)
	}
	m.SetProjectWatchReliable(false)
}

func TestObservedDiskChangeRetiresFindingBeforeWatchDelivery(t *testing.T) {
	m, r, root, producer := projectFixture(t)
	m.SetProjectProducers([]insight.LSPProjectProducer{producer})
	client := startedProject(t, m, r)
	path := filepath.Join(root, "util.go")
	client.EmitUnopened(path, insight.LSPDiagnostic{Message: "old error", Severity: insight.DiagError})
	if batch, ok := m.FileDiagnostics(path); !ok || !batch.Counted() {
		t.Fatal("the initial error was not accepted")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	m.ObserveProjectFileChange(ctx, path)
	if batch, ok := m.FileDiagnostics(path); !ok || !batch.Freshness.Superseded() || batch.Counted() {
		t.Fatalf("the old result stayed current while the watch event was queued: %+v", batch)
	}
	client.EmitUnopened(path, insight.LSPDiagnostic{Message: "late old error", Severity: insight.DiagError})
	if batch, _ := m.FileDiagnostics(path); batch.Counted() {
		t.Fatalf("a report raced ahead of the watch event: %+v", batch)
	}
	m.NotifyWatchedFilesChanged(ctx, path, lspFileChanged)
	client.EmitUnopened(path)
	if batch, ok := m.FileDiagnostics(path); !ok || !batch.Counted() || len(batch.Diagnostics) != 0 {
		t.Fatalf("the delivered change's clean result did not replace the error: %+v", batch)
	}
}

func TestProjectWatchChangeDuringStartRestartsIndex(t *testing.T) {
	m, r, root, producer := projectFixture(t)
	gate := make(chan struct{})
	r.StartGate = gate
	m.SetProjectWatchReliable(false)
	m.SetProjectProducers([]insight.LSPProjectProducer{producer})
	if len(r.Snapshot()) != 0 {
		t.Fatal("producer started while initial observation was unavailable")
	}
	m.SetProjectWatchReliable(true)
	awaitLSP(t, func() bool { return len(r.Snapshot()) == 1 })
	path := filepath.Join(root, "util.go")
	m.NotifyWatchedFilesChanged(context.Background(), path, 2)
	close(gate)
	awaitLSP(t, func() bool {
		clients := r.Snapshot()
		if len(clients) < 2 {
			return false
		}
		clients[1].Mu.Lock()
		defer clients[1].Mu.Unlock()
		return clients[1].Started
	})
	first := r.Snapshot()[0]
	first.EmitUnopened(path, insight.LSPDiagnostic{Message: "obsolete"})
	if _, ok := m.FileDiagnostics(path); ok {
		t.Fatal("initializing producer published after its index was invalidated")
	}
}

// A build that writes thousands of files overflows the watch. Crude then
// compares the project files with what it last saw, at once: the changed
// file is reported to its server, the others keep their results, and no
// server restarts. Before, every row turned out of date and the project
// servers restarted (audit: a 70-file branch switch beside builds made
// Problems twitch while nothing else had changed).
func TestLostFileEventsAreReconciledFromTheFiles(t *testing.T) {
	m, r, root, producer := projectFixture(t)
	m.SetProjectWatchReliable(true)
	m.SetProjectProducers([]insight.LSPProjectProducer{producer})
	client := startedProject(t, m, r)
	util, main := filepath.Join(root, "util.go"), filepath.Join(root, "main.go")
	client.EmitUnopened(main, insight.LSPDiagnostic{Message: "kept", Severity: insight.DiagError})
	current, err := fileio.ReadFileStamp(main)
	if err != nil {
		t.Fatal(err)
	}
	oldUtil, err := fileio.ReadFileStamp(util)
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(util)
	if err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	m.stamps = map[string]fileio.FileStamp{util: oldUtil, main: current}
	m.mu.Unlock()

	// A tool rewrites the file without changing either size or write time.
	// The change is still observable from filesystem change time.
	if err := os.WriteFile(util, []byte("package util\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	switch runtime.GOOS {
	case "linux", "windows", "darwin":
		if err := os.Chtimes(util, before.ModTime(), before.ModTime()); err != nil {
			t.Fatal(err)
		}
		after, err := os.Stat(util)
		if err != nil || !fileio.SameFileStamp(before, after) {
			t.Fatalf("the rewrite did not preserve the old size, identity and write time: %v", err)
		}
	}
	m.ProjectWatchGap()
	awaitLSP(t, func() bool { return slices.Contains(client.Snapshot(), "watch:util.go:2") })
	if slices.Contains(client.Snapshot(), "watch:main.go:2") {
		t.Fatal("an unchanged file was reported as changed")
	}
	if batch, ok := m.FileDiagnostics(main); !ok || batch.State == insight.Stale || len(batch.Diagnostics) != 1 || batch.Diagnostics[0].Message != "kept" {
		t.Fatalf("lost events removed the unchanged file's finding: %+v", batch)
	}
	// A file that changes while events are still lost is found as well.
	if err := os.WriteFile(main, []byte("package main\n\nvar x = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m.SetProjectWatchReliable(true)
	awaitLSP(t, func() bool { return slices.Contains(client.Snapshot(), "watch:main.go:2") })
	if got := len(r.Snapshot()); got != 1 {
		t.Fatalf("lost file events restarted the project server: %d clients", got)
	}
}

// Metadata comparison of a prior inventory cannot discover a new path.
// Recovery must list the folder even if there is no later create event.
func TestWatchRecoveryDiscoversFilesCreatedDuringGap(t *testing.T) {
	m, _, root := probeManager(t)
	// Assembly requires a resolvable executable. The fixture runtime supplies
	// the client, so the test binary is enough; no installed server is needed.
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	settings := m.Settings()
	// This test needs discovery, not a closed-file check that can hold
	// the fixture open while Windows tries to remove it.
	settings.ProjectCheck = setting.ProjectCheckOff
	settings.Languages["watch-fixture"] = setting.LSPLanguage{
		Enabled: true, LanguageID: "watch-fixture", Extensions: []string{".watchfixture"}, Command: executable,
	}
	m.SetSettings(settings)

	first, added := filepath.Join(root, "first.watchfixture"), filepath.Join(root, "added.watchfixture")
	createFile(t, first, "first\n")
	m.SetProjectWatchReliable(true)
	m.RefreshAssembly()
	listed := func(path string) bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.inventory != nil && m.inventory.owners[path] != ""
	}
	awaitLSP(t, func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		_, stamped := m.stamps[first]
		return stamped && m.inventory != nil && m.inventory.owners[first] != ""
	})
	// The watcher missed a deletion before it reported the gap. A stamp
	// comparison finds it, and the listing must refresh after that worker exits.
	if err := os.Remove(first); err != nil {
		t.Fatal(err)
	}
	m.ProjectWatchGap()
	awaitLSP(t, func() bool { return !listed(first) })

	createFile(t, added, "added\n")
	m.SetProjectWatchReliable(true)
	awaitLSP(t, func() bool { return listed(added) })
}

// A batch of disk events reaches each server as one notification, in order.
// gopls took 19 seconds to report a 1,001-file agent edit that arrived as 873
// separate notifications: each one made it rebuild its view of the project.
func TestWatchedFileBatchIsOneNotificationPerServer(t *testing.T) {
	m, r, root, producer := projectFixture(t)
	m.SetProjectWatchReliable(true)
	m.SetProjectProducers([]insight.LSPProjectProducer{producer})
	client := startedProject(t, m, r)
	var files []lspclient.WatchedFile
	for i := range 300 {
		files = append(files, lspclient.WatchedFile{Path: filepath.Join(root, fmt.Sprintf("gen%03d.go", i)), Type: lspFileChanged})
	}
	files = append(files, lspclient.WatchedFile{Path: filepath.Join(root, "util.go"), Type: lspFileChanged})
	m.NotifyWatchedFiles(t.Context(), files)
	client.Mu.Lock()
	batches := slices.Clone(client.WatchBatches)
	calls := slices.Clone(client.Calls)
	client.Mu.Unlock()
	if len(batches) != 1 || batches[0] != len(files) {
		t.Fatalf("%d watched files reached the server as notifications of %v", len(files), batches)
	}
	first, last := slices.Index(calls, "watch:gen000.go:2"), slices.Index(calls, "watch:util.go:2")
	if first < 0 || last < first {
		t.Fatalf("the notification lost the order of the events: %v", calls)
	}
}

// Lost events in a row compare the project files with a rest between, not in
// a loop, and the last comparison comes after the last loss.
func TestLostEventsCompareFilesWithARest(t *testing.T) {
	m, _, root, _ := projectFixture(t)
	m.SetProjectWatchReliable(true)
	stamps := make(map[string]fileio.FileStamp)
	for i := range 1000 {
		path := filepath.Join(root, fmt.Sprintf("many%04d.go", i))
		createFile(t, path, "package main\n")
		stamp, err := fileio.ReadFileStamp(path)
		if err != nil {
			t.Fatal(err)
		}
		stamps[path] = stamp
	}
	quickest := time.Hour
	for range 3 {
		began := time.Now()
		for path, stamp := range stamps {
			_, _ = stamp.MatchesFile(path)
		}
		quickest = min(quickest, time.Since(began))
	}
	m.mu.Lock()
	m.stamps = stamps
	m.mu.Unlock()
	passes := make(map[time.Time]bool)
	began := time.Now()
	for time.Since(began) < time.Second {
		m.ProjectWatchGap()
		m.mu.Lock()
		passes[m.reconcileNext] = true
		m.mu.Unlock()
		time.Sleep(100 * time.Microsecond)
	}
	t.Logf("%d comparisons of %v in %v", len(passes), quickest, time.Since(began))
	if limit := int(time.Since(began)/(quickest*reconcileRest)) + 3; len(passes) > limit {
		t.Errorf("%d comparisons, at most %d expected", len(passes), limit)
	}
	awaitLSP(t, func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return !m.reconciling && !m.reconcileAgain
	})
}
