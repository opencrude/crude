package langserver

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"crude/insight/facts"
	"crude/lsp/lspclient/lspclienttest"
	"crude/types/insight"
)

// freshnessFixture opens two connected files under one server: a.go, which
// the user edits, and b.go, which stays open beside it.
func freshnessFixture(t *testing.T, delay int) (*Manager, *testSources, *lspclienttest.Client, string, string) {
	t.Helper()
	m, r, root := lifecycleManager(t)
	settings := m.Settings()
	settings.UpdateDebounceMS = delay
	m.SetSettings(settings)
	a, b := filepath.Join(root, "a.go"), filepath.Join(root, "b.go")
	src := sourcesOf(t, m, root)
	snapshotA, snapshotB := editorSource(t, m, a, "package main\nvar a = 1\n"), editorSource(t, m, b, "package main\nvar b = 2\n")
	m.SetActiveFile(a)
	awaitLSP(t, func() bool { return len(r.Snapshot()) == 1 })
	c := r.Snapshot()[0]
	waitDiagnosticSend(t, m, c, snapshotA)
	waitDiagnosticSend(t, m, c, snapshotB)
	return m, src, c, a, b
}

func freshness(m *Manager, path string) insight.Freshness {
	batch, _ := m.FileDiagnostics(path)
	return batch.Freshness
}

func awaitFreshness(t *testing.T, m *Manager, path string, want insight.Freshness) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for freshness(m, path) != want {
		if time.Now().After(deadline) {
			batch, _ := m.FileDiagnostics(path)
			t.Fatalf("%s freshness = %q, want %q (%+v)", filepath.Base(path), batch.Freshness, want, batch)
		}
		time.Sleep(time.Millisecond)
	}
}

func sentChange(c *lspclienttest.Client, file, text string) bool {
	return slices.Contains(c.Snapshot(), "change:"+file+":"+text)
}

func documentID(t *testing.T, src *testSources, path string) string {
	t.Helper()
	src.mu.Lock()
	defer src.mu.Unlock()
	return src.paths[path].id
}

// The file the user edits reaches its server after a short pause, not after
// the Update delay that paces changes made elsewhere.
func TestEditedFileGoesToItsServerBeforeOtherChanges(t *testing.T) {
	m, src, c, a, b := freshnessFixture(t, 2000)
	src.Edit(documentID(t, src, a), "package main\nvar a = 10\n")
	edited := time.Now()
	awaitLSP(t, func() bool { return sentChange(c, "a.go", "package main\nvar a = 10\n") })
	if waited := time.Since(edited); waited > 10*activeUpdateDelay {
		t.Fatalf("the edited file waited %v for its server", waited)
	}
	src.Edit(documentID(t, src, b), "package main\nvar b = 20\n")
	time.Sleep(4 * activeUpdateDelay)
	if sentChange(c, "b.go", "package main\nvar b = 20\n") {
		t.Fatal("a change outside the edited file skipped the Update delay")
	}
	if got := freshness(m, b); got == insight.FreshCurrent {
		t.Fatal("a changed file kept a current result before its server saw the change")
	}
}

// Typing in one file changes the context of the other open files. They are
// sent again once typing pauses, not after every key.
func TestTypingSendsOtherOpenFilesOnceItPauses(t *testing.T) {
	m, src, c, a, b := freshnessFixture(t, 600)
	// The server has answered both files, so neither is asked again.
	c.Emit(c.Publication(a, nil))
	c.Emit(c.Publication(b, nil))
	awaitFreshness(t, m, b, insight.FreshCurrent)
	before := strings.Count(strings.Join(c.Snapshot(), "\n"), "change:b.go")
	for i := range 5 {
		src.Edit(documentID(t, src, a), "package main\nvar a = "+strings.Repeat("1", i+2)+"\n")
		time.Sleep(2 * activeUpdateDelay)
	}
	if after := strings.Count(strings.Join(c.Snapshot(), "\n"), "change:b.go"); after != before {
		t.Fatalf("the other open file was sent %d times while the user typed", after-before)
	}
	awaitLSP(t, func() bool { return strings.Count(strings.Join(c.Snapshot(), "\n"), "change:b.go") == before+1 })
}

// A result is current for the text it describes, rechecking after an edit
// until the server answers, and out of date when its server stops.
func TestFreshnessFollowsEditsAnswersAndStops(t *testing.T) {
	m, src, c, a, _ := freshnessFixture(t, 300)
	c.Emit(c.Publication(a, []insight.LSPDiagnostic{{Line: 1, Col: 4, EndLine: 1, EndCol: 5, Severity: insight.DiagError, Message: "unused"}}))
	awaitFreshness(t, m, a, insight.FreshCurrent)
	edited := src.Edit(documentID(t, src, a), "package main\nvar a = 3\n")
	if got := freshness(m, a); got != insight.FreshRechecking {
		t.Fatalf("an edited file's old result is %q, want rechecking at once", got)
	}
	waitDiagnosticSend(t, m, c, edited)
	c.Emit(c.Publication(a, nil))
	awaitFreshness(t, m, a, insight.FreshCurrent)
	if batch, _ := m.FileDiagnostics(a); len(batch.Diagnostics) != 0 {
		t.Fatal("an empty answer did not clear the old error")
	}
	m.StopServer(m.ServerHealthSnapshots()[0].ID)
	awaitFreshness(t, m, a, insight.FreshOutOfDate)
}

// A late answer for an older edit never brings back a cleared error.
func TestLateAnswerForOlderTextCannotReviveAnError(t *testing.T) {
	m, src, c, a, _ := freshnessFixture(t, 300)
	old := c.Publication(a, []insight.LSPDiagnostic{{Line: 1, Col: 4, EndLine: 1, EndCol: 5, Severity: insight.DiagError, Message: "old error"}})
	edited := src.Edit(documentID(t, src, a), "package main\nvar a = 4\n")
	waitDiagnosticSend(t, m, c, edited)
	c.Emit(c.Publication(a, nil))
	awaitFreshness(t, m, a, insight.FreshCurrent)
	c.Emit(old)
	if batch, _ := m.FileDiagnostics(a); len(batch.Diagnostics) != 0 || batch.Freshness != insight.FreshCurrent {
		t.Fatalf("a late answer for older text changed the result: %+v", batch)
	}
}

// Arrival gives the editor a candidate source for an unversioned report,
// not evidence that the server verified that version.
func TestUnversionedAnswerRemainsUnverified(t *testing.T) {
	m, _, c, a, _ := freshnessFixture(t, 300)
	p := c.Publication(a, []insight.LSPDiagnostic{{Line: 1, Col: 4, EndLine: 1, EndCol: 5, Severity: insight.DiagError, Message: "no version"}})
	p.ReportedVersion, p.Arrival = nil, true
	c.Emit(p)
	awaitFreshness(t, m, a, insight.FreshUnverified)
	if got := m.ProjectInsights(); got.Errors != 0 || got.FilesAffected != 0 {
		t.Fatalf("unverified findings contributed to severity totals: %d errors, %d files", got.Errors, got.FilesAffected)
	}
	if batch, _ := m.FileDiagnostics(a); !batch.HasExactSource() || batch.Binding != "arrival" {
		t.Fatalf("an answer without a version was not tied to the sent text: %+v", batch)
	}
	bad := c.Publication(a, []insight.LSPDiagnostic{{Line: 9, Col: 0, EndLine: 9, EndCol: 1, Severity: insight.DiagError, Message: "outside"}})
	bad.ReportedVersion, bad.Arrival = nil, true
	c.Emit(bad)
	if batch, _ := m.FileDiagnostics(a); len(batch.Diagnostics) == 1 && batch.Diagnostics[0].Message == "outside" {
		t.Fatal("ranges outside the sent text were published")
	}
}

// A versioned answer is exact for its own context. The same bytes do not
// prove that an edit in another file left the answer valid.
func TestSilentServerDoesNotCertifyAnOlderContext(t *testing.T) {
	m, src, c, a, b := freshnessFixture(t, 50)
	c.Emit(c.Publication(b, []insight.LSPDiagnostic{{Line: 1, Col: 4, EndLine: 1, EndCol: 5, Severity: insight.DiagError, Message: "older answer"}}))
	awaitFreshness(t, m, b, insight.FreshCurrent)
	src.Edit(documentID(t, src, a), "package main\nvar a = 5\n")
	awaitFreshness(t, m, b, insight.FreshRechecking)
	// Let the previous one-second fallback elapse. Only a new report may
	// put the answer back among current findings.
	timer := time.NewTimer(1500 * time.Millisecond)
	defer timer.Stop()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-timer.C:
			return
		case <-tick.C:
			if got := freshness(m, b); got == insight.FreshCurrent {
				t.Fatal("server silence made the previous answer current")
			}
		}
	}
}

// Closing a saved file keeps its result: it describes the file on disk.
func TestClosingASavedFileKeepsItsResultCurrent(t *testing.T) {
	m, _, c, a, _ := freshnessFixture(t, 300)
	c.Emit(c.Publication(a, []insight.LSPDiagnostic{{Line: 1, Col: 4, EndLine: 1, EndCol: 5, Severity: insight.DiagError, Message: "on disk"}}))
	awaitFreshness(t, m, a, insight.FreshCurrent)
	closeEditor(t, m, a)
	batch, ok := m.FileDiagnostics(a)
	if !ok || batch.Freshness != insight.FreshCurrent || !batch.FromProjectCheck() || len(batch.Diagnostics) != 1 {
		t.Fatalf("a saved file's result did not stay current after close: %+v", batch)
	}
}

// Refresh asks the running server again: no restart, open files are sent
// again and their results read as rechecking until the answer.
func TestRefreshRechecksWithoutRestartingAWorkingServer(t *testing.T) {
	m, _, c, a, _ := freshnessFixture(t, 300)
	c.Emit(c.Publication(a, nil))
	awaitFreshness(t, m, a, insight.FreshCurrent)
	before := len(c.Snapshot())
	instance := m.ServerHealthSnapshots()[0].InstanceID
	m.Recheck()
	if got := freshness(m, a); got != insight.FreshRechecking {
		t.Fatalf("Refresh left the result %q, want rechecking", got)
	}
	awaitLSP(t, func() bool { return len(c.Snapshot()) > before })
	if health := m.ServerHealthSnapshots(); len(health) != 1 || health[0].InstanceID != instance || !health[0].Connected {
		t.Fatalf("Refresh restarted a working server: %+v", health)
	}
	awaitLSP(t, func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		doc := m.documents[a]
		return doc.syncedContext == m.producerContextLocked(doc.key) && !doc.syncPending
	})
	c.Emit(c.Publication(a, nil))
	awaitFreshness(t, m, a, insight.FreshCurrent)
}

// Refresh restarts a server that failed, as Retry does.
func TestRefreshRestartsAFailedServer(t *testing.T) {
	m, r, root := lifecycleManager(t)
	r.StartErrs = []error{errors.New("start failed")}
	path := filepath.Join(root, "a.go")
	editorSource(t, m, path, "package main\n")
	awaitLSP(t, func() bool {
		health := m.ServerHealthSnapshots()
		return len(health) == 1 && health[0].Error != ""
	})
	m.Recheck()
	awaitLSP(t, func() bool {
		health := m.ServerHealthSnapshots()
		return len(health) == 1 && health[0].Connected
	})
	if len(r.Snapshot()) != 2 {
		t.Fatalf("Refresh started %d clients, want one retry", len(r.Snapshot())-1)
	}
}

// The project summary counts what Problems counts. An edit takes the old
// finding out of the totals immediately, but the result remains in coverage
// until analysis can replace it.
func TestProjectSummaryCountsWhatProblemsCounts(t *testing.T) {
	m, src, c, a, _ := freshnessFixture(t, 300)
	c.Emit(c.Publication(a, []insight.LSPDiagnostic{{Line: 1, Col: 4, EndLine: 1, EndCol: 5, Severity: insight.DiagError, Message: "unused"}}))
	awaitFreshness(t, m, a, insight.FreshCurrent)
	if got := m.ProjectInsights(); got.Errors != 1 || got.FilesAffected != 1 {
		t.Fatalf("a current error was not counted: errors=%d files=%d", got.Errors, got.FilesAffected)
	}
	src.Edit(documentID(t, src, a), "package main\nvar a = 3\n")
	awaitFreshness(t, m, a, insight.FreshRechecking)
	if got := m.ProjectInsights(); got.Errors != 0 || got.FilesAffected != 0 || got.DiagnosticsStale == 0 || got.DiagnosticsRechecking != 1 {
		t.Fatalf("rechecking must invalidate the count but stay in coverage: errors=%d files=%d stale=%d rechecking=%d", got.Errors, got.FilesAffected, got.DiagnosticsStale, got.DiagnosticsRechecking)
	}
	m.StopServer(m.ServerHealthSnapshots()[0].ID)
	awaitFreshness(t, m, a, insight.FreshOutOfDate)
	if got := m.ProjectInsights(); got.Errors != 0 || got.FilesAffected != 0 || got.DiagnosticsStale == 0 || got.DiagnosticsRechecking != 0 {
		t.Fatalf("an out-of-date error was counted or still awaits a check: errors=%d files=%d stale=%d rechecking=%d", got.Errors, got.FilesAffected, got.DiagnosticsStale, got.DiagnosticsRechecking)
	}
}

// A report without a version stays unverified after its editor closes.
// Closing the editor is not confirmation from the server: Marksman's
// unversioned warning once became a current, counted project result.
func TestUnversionedAnswerStaysUnverifiedAfterClose(t *testing.T) {
	m, _, c, a, _ := freshnessFixture(t, 300)
	p := c.Publication(a, []insight.LSPDiagnostic{{Line: 1, Col: 4, EndLine: 1, EndCol: 5, Severity: insight.DiagError, Message: "no version"}})
	p.ReportedVersion, p.Arrival = nil, true
	c.Emit(p)
	awaitFreshness(t, m, a, insight.FreshUnverified)
	closeEditor(t, m, a)
	awaitLSP(t, func() bool { m.mu.Lock(); defer m.mu.Unlock(); return m.documents[a] == nil })
	batch, ok := m.FileDiagnostics(a)
	if !ok || batch.Freshness != insight.FreshUnverified || batch.Binding != "arrival" || batch.FromProjectCheck() || batch.Counted() {
		t.Fatalf("closing the editor confirmed an unversioned report: %+v", batch)
	}
	if got := m.ProjectInsights(); got.Errors != 0 || got.FilesAffected != 0 {
		t.Fatalf("an unverified closed result was counted: %d errors, %d files", got.Errors, got.FilesAffected)
	}
}

// An empty report without a version cannot clear a file when its editor
// closes: it leaves no result and no clean check receipt.
func TestUnversionedEmptyAnswerDoesNotCertifyAClosedFileClean(t *testing.T) {
	m, _, c, a, _ := freshnessFixture(t, 300)
	p := c.Publication(a, nil)
	p.ReportedVersion, p.Arrival = nil, true
	c.Emit(p)
	awaitFreshness(t, m, a, insight.FreshUnverified)
	closeEditor(t, m, a)
	awaitLSP(t, func() bool { m.mu.Lock(); defer m.mu.Unlock(); return m.documents[a] == nil })
	if batch, ok := m.FileDiagnostics(a); ok && (batch.Freshness == insight.FreshCurrent || batch.FromProjectCheck()) {
		t.Fatalf("an unconfirmed empty report made the closed file clean: %+v", batch)
	}
	m.mu.Lock()
	result, receipt := m.checkResults[a]
	m.mu.Unlock()
	if receipt && result.outcome == "" {
		t.Fatal("an unconfirmed empty report left a clean check receipt")
	}
}

// A closed file whose check ended without a result is out of date, not
// rechecking: nothing will replace its old result without user action.
// Only a check that is still to run reads as rechecking.
func TestFailedCheckMakesAClosedResultOutOfDate(t *testing.T) {
	m, _, root := probeManager(t)
	path := filepath.Join(root, "broken.py")
	createFile(t, path, "broken\n")
	startProjectCheck(t, m, root, map[string][]string{"python": {path}})
	awaitProjectFact(t, m, path)
	awaitProjectCheckEnd(t, m)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.invalidateCheckedFactsLocked(path)
	var header facts.Header
	for _, h := range m.facts().Headers(nil) {
		if h.Path == path {
			header = h
		}
	}
	if header.Path == "" || header.State != insight.Stale {
		t.Fatalf("the changed file kept a current result: %+v", header)
	}
	if got := m.freshnessLocked(path, header); got != insight.FreshRechecking {
		t.Fatalf("a closed file waiting for its check is %q, want rechecking", got)
	}
	m.rememberProjectCheckLocked(path, "fixture", m.projectOwnerLocked(path), errProjectCheckUnsettled.Error())
	if got := m.freshnessLocked(path, header); got != insight.FreshOutOfDate {
		t.Fatalf("a closed file whose check failed is %q, want out of date", got)
	}
}
