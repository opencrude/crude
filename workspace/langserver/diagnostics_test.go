package langserver

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"crude/lsp/lspclient"
	"crude/lsp/lspclient/lspclienttest"
	"crude/types/insight"
	"crude/types/setting"
	"crude/workspace/docsave"
)

func TestInsightDiagnosticsCloseReopenAndSameProviderReplacement(t *testing.T) {
	m, c, initial := diagnosticFixture(t)
	old := c.Publication(initial.Path, []insight.LSPDiagnostic{{Severity: 1, Message: "before close"}})
	c.Emit(old)
	before := requireDiagnostic(t, m, initial.Path, "before close")
	closeEditor(t, m, initial.Path)
	awaitLSP(t, func() bool { return slices.Contains(c.Snapshot(), "close:main.go") })
	editorSource(t, m, initial.Path, string(initial.Text))
	waitDiagnosticSend(t, m, c, initial)
	reopened := c.Publication(initial.Path, []insight.LSPDiagnostic{{Severity: 2, Message: "after reopen"}})
	if reopened.WireVersion <= old.WireVersion {
		t.Fatal("reopen reused an old wire version")
	}
	c.Emit(old)
	if batch, _ := m.FileDiagnostics(initial.Path); batch.HasExactSource() {
		t.Fatal("closed transport version became current")
	}
	c.Emit(reopened)
	requireDiagnostic(t, m, initial.Path, "after reopen")
	r := &lspclienttest.Runtime{}
	m.SetRuntime(r)
	awaitLSP(t, func() bool { return len(r.Snapshot()) == 1 })
	next := r.Snapshot()[0]
	waitDiagnosticSend(t, m, next, initial)
	replacement := next.Publication(initial.Path, []insight.LSPDiagnostic{{Severity: 1, Message: "replacement"}})
	if replacement.Boundary.Producer.Provider != before.Boundary.Producer.Provider ||
		replacement.Boundary.Producer.InstanceID == before.Boundary.Producer.InstanceID {
		t.Fatal("same-provider replacement did not receive a fresh instance")
	}
	c.Emit(reopened)
	if batch, _ := m.FileDiagnostics(initial.Path); batch.HasExactSource() {
		t.Fatal("old instance became current in replacement")
	}
	next.Emit(replacement)
	requireDiagnostic(t, m, initial.Path, "replacement")
}

func TestInsightDiagnosticsContextChangesRetainStaleEvidence(t *testing.T) {
	for _, change := range []string{"settings", "watched-input", "other-source"} {
		t.Run(change, func(t *testing.T) {
			m, c, initial := diagnosticFixture(t)
			p := c.Publication(initial.Path, []insight.LSPDiagnostic{{Severity: 1, Message: "context finding"}})
			c.Emit(p)
			before := requireDiagnostic(t, m, initial.Path, "context finding")
			switch change {
			case "settings":
				settings := m.Settings()
				settings.ServerThreads++
				m.SetSettings(settings)
			case "watched-input":
				m.NotifyWatchedFilesChanged(t.Context(), filepath.Join(filepath.Dir(initial.Path), "go.mod"), 2)
			case "other-source":
				editorSource(t, m, filepath.Join(filepath.Dir(initial.Path), "other.go"), "package main\n")
			}
			p.Sequence += 100
			p.Diagnostics = nil
			c.Emit(p)
			after, ok := m.FileDiagnostics(initial.Path)
			if !ok || after.ID != before.ID || after.State != insight.Stale || after.HasExactSource() ||
				len(after.Diagnostics) != 1 || after.Diagnostics[0].Message != "context finding" {
				t.Fatalf("context change manufactured clean/current output: %+v", after)
			}
		})
	}
}

func TestInsightDiagnosticsDistinguishEmptyMissingUnversionedAndLimited(t *testing.T) {
	m, c, initial := diagnosticFixture(t)
	pending, ok := m.FileDiagnostics(initial.Path)
	if !ok || pending.ID != "" || pending.State != insight.Pending || pending.HasExactSource() {
		t.Fatalf("no publication presented as an analyzed empty batch: %+v %v", pending, ok)
	}
	c.Emit(c.Publication(initial.Path, nil))
	empty, _ := m.FileDiagnostics(initial.Path)
	if empty.ID == "" || !empty.HasExactSource() || len(empty.Diagnostics) != 0 || empty.State != insight.Provisional {
		t.Fatalf("versioned empty missing explicit observed/context qualification: %+v", empty)
	}
	unversioned := c.Publication(initial.Path, nil)
	unversioned.ReportedVersion = nil
	c.Emit(unversioned)
	uncertain, _ := m.FileDiagnostics(initial.Path)
	if uncertain.ID == empty.ID || uncertain.ID == "" || uncertain.Binding != "unversioned" || uncertain.HasExactSource() {
		t.Fatalf("unversioned empty inherited exact clean status: %+v", uncertain)
	}
	limited := c.Publication(initial.Path, nil)
	limited.Limited, limited.Detail = true, "producer omitted results"
	c.Emit(limited)
	bounded, _ := m.FileDiagnostics(initial.Path)
	if bounded.ID == "" || bounded.State != insight.Limited || bounded.HasExactSource() || !bounded.Limited {
		t.Fatalf("limited empty became a clean answer: %+v", bounded)
	}
	if view := m.ProjectInsights(); view.DiagnosticsLimited != 1 || !strings.Contains(view.CoverageDetail, "unknown") {
		t.Fatalf("limited/missing context was hidden: %+v", view)
	}
}

func TestInsightDiagnosticsRejectMalformedAndMismatchedPublications(t *testing.T) {
	for _, bad := range []string{"source", "wire", "reported-version", "negative-range", "reversed-range", "severity", "invalid-output", "out-of-source-line", "out-of-source-column", "split-surrogate"} {
		t.Run(bad, func(t *testing.T) {
			m, c, initial := diagnosticFixture(t)
			c.Emit(c.Publication(initial.Path, []insight.LSPDiagnostic{{Severity: 1, Message: "retained warning"}}))
			before := requireDiagnostic(t, m, initial.Path, "retained warning")
			p := c.Publication(initial.Path, nil)
			switch bad {
			case "source":
				p.Boundary.Source.Revision++
			case "wire":
				p.WireVersion++
			case "reported-version":
				v := p.WireVersion + 1
				p.ReportedVersion = &v
			case "negative-range":
				p.Diagnostics = []insight.LSPDiagnostic{{Line: -1, Severity: 1}}
			case "reversed-range":
				p.Diagnostics = []insight.LSPDiagnostic{{Line: 2, EndLine: 1, Severity: 1}}
			case "severity":
				p.Diagnostics = []insight.LSPDiagnostic{{Severity: 5}}
			case "invalid-output":
				p.Detail = string([]byte{0xff})
			case "out-of-source-line":
				p.Diagnostics = []insight.LSPDiagnostic{{Line: 99, EndLine: 99, Severity: 1, Message: "invalid line"}}
			case "out-of-source-column":
				p.Diagnostics = []insight.LSPDiagnostic{{Line: 1, Col: 1000, EndLine: 1, EndCol: 1001, Severity: 1, Message: "invalid column"}}
			case "split-surrogate":
				p.Diagnostics = []insight.LSPDiagnostic{{Line: 1, Col: 12, EndLine: 1, EndCol: 13, Severity: 1, Message: "half of emoji"}}
			}
			c.Emit(p)
			after, _ := m.FileDiagnostics(initial.Path)
			if after.ID != before.ID || len(after.Diagnostics) != 1 || after.Diagnostics[0].Message != "retained warning" {
				t.Fatalf("rejected input replaced evidence with a clean answer: %+v", after)
			}
			if bad == "out-of-source-line" || bad == "out-of-source-column" || bad == "split-surrogate" {
				if after.State != insight.Stale || after.HasExactSource() || after.Boundary.Source != before.Boundary.Source {
					t.Fatalf("malformed source range retained an exact current answer: %+v", after)
				}
			}
		})
	}
}

type earlyPublicationClient struct {
	lspclienttest.Client
	entered chan struct{}
	release chan struct{}
}

func (c *earlyPublicationClient) OpenFile(ctx context.Context, path, language, text string, b insight.Boundary) (int, error) {
	v, err := c.Client.OpenFile(ctx, path, language, text, b)
	c.Emit(c.Publication(path, []insight.LSPDiagnostic{{Line: 0, Col: 0, EndLine: 0, EndCol: 7, Severity: 1, Message: "callback before receipt"}}))
	close(c.entered)
	select {
	case <-c.release:
		return v, err
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

type earlyPublicationRuntime struct{ client *earlyPublicationClient }

func (r earlyPublicationRuntime) NewClient(setting.LSPServerSpec, string, func() error) lspclient.Client {
	return r.client
}

func TestInsightDiagnosticsStageCallbackBeforeSendReceiptExactlyOnce(t *testing.T) {
	c := &earlyPublicationClient{Owner: &lspclienttest.Runtime{},
		entered: make(chan struct{}), release: make(chan struct{})}
	root := t.TempDir()
	m := New(nil, earlyPublicationRuntime{c})
	t.Cleanup(m.Close)
	m.SetWorkspaceRoot(root)
	trustAnalysis(t, m, root)
	initial := editorSource(t, m, filepath.Join(root, "main.go"), "package main\n")
	select {
	case <-c.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("early callback never reached manager")
	}
	m.mu.Lock()
	doc := m.documents[initial.Path]
	staged := doc.syncPending && doc.pendingPublication != nil
	m.mu.Unlock()
	pending, _ := m.FileDiagnostics(initial.Path)
	if !staged || pending.ID != "" {
		close(c.release)
		t.Fatalf("callback was lost or published before actual send receipt: staged=%v batch=%+v", staged, pending)
	}
	close(c.release)
	awaitLSP(t, func() bool { b, _ := m.FileDiagnostics(initial.Path); return b.ID != "" })
	first := requireDiagnostic(t, m, initial.Path, "callback before receipt")
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	answer, quiet, view, err := m.ProbeDiagnostics(ctx, initial.Path)
	if err != nil || !quiet || answer.ID != first.ID || answer.Sequence != first.Sequence {
		t.Fatalf("callback/await created competing facts: view=%+v quiet=%v err=%v", view, quiet, err)
	}
}

func TestNotifyFileSaveFlushesLatestChangeBeforeSaveBoundary(t *testing.T) {
	m, c, initial := diagnosticFixture(t)
	editorSource(t, m, initial.Path, "old")
	editorSource(t, m, initial.Path, "latest")
	m.NotifyFileSave(t.Context(), initial.Path, "superseded", docsave.AfterDelay, false)
	m.NotifyFileSave(t.Context(), initial.Path, "latest", docsave.AfterDelay, true)
	m.NotifyFileSave(t.Context(), initial.Path, "latest", docsave.AfterDelay, false)
	awaitLSP(t, func() bool { return slices.Contains(c.Snapshot(), "didSave:latest") })
	calls := c.Snapshot()
	want := []string{"change:main.go:latest", "willSave:latest", "didSave:latest"}
	if len(calls) < 4 || !slices.Equal(calls[len(calls)-3:], want) {
		t.Fatalf("save overtook canonical send intent: calls=%v want suffix=%v", calls, want)
	}
	if slices.Contains(calls, "didSave:superseded") {
		t.Fatal("an older revision reported a save")
	}
}

func TestInsightDiagnosticsReplaceAndAggregateOnlyCurrentObservedFacts(t *testing.T) {
	m, c, initial := diagnosticFixture(t)
	other := editorSource(t, m, filepath.Join(filepath.Dir(initial.Path), "other.go"), "package main\n")
	waitDiagnosticSend(t, m, c, initial)
	waitDiagnosticSend(t, m, c, other)
	c.Emit(c.Publication(initial.Path, []insight.LSPDiagnostic{
		{Severity: insight.DiagError, Message: "first error"},
		{Severity: insight.DiagError, Message: "second error"},
		{Severity: insight.DiagWarning, Message: "first warning"},
	}))
	c.Emit(c.Publication(other.Path, []insight.LSPDiagnostic{
		{Severity: insight.DiagWarning, Message: "second warning"},
		{Severity: insight.DiagInfo, Message: "information"},
		{Severity: insight.DiagHint, Message: "hint"},
	}))
	if errors, warnings, hints := m.ProjectDiagnosticCounts(); errors != 2 || warnings != 2 || hints != 2 {
		t.Fatalf("observed totals=%d %d %d", errors, warnings, hints)
	}
	c.Emit(c.Publication(initial.Path, nil))
	if empty, _ := m.FileDiagnostics(initial.Path); empty.ID == "" || len(empty.Diagnostics) != 0 || !empty.HasExactSource() {
		t.Fatalf("replacement empty was silently removed: %+v", empty)
	}
	if errors, warnings, hints := m.ProjectDiagnosticCounts(); errors != 0 || warnings != 1 || hints != 2 {
		t.Fatalf("empty publication did not replace observed totals=%d %d %d", errors, warnings, hints)
	}
	// A stopped server cannot replace its results, so they are out of date.
	m.StopServer(m.ServerHealthSnapshots()[0].ID)
	if errors, warnings, hints := m.ProjectDiagnosticCounts(); errors != 0 || warnings != 0 || hints != 0 {
		t.Fatalf("stale facts still count as current errors=%d warnings=%d hints=%d", errors, warnings, hints)
	}
}

func TestInsightDiagnosticsSeverityPolicyDoesNotRewriteSharedFact(t *testing.T) {
	m, c, initial := diagnosticFixture(t)
	c.Emit(c.Publication(initial.Path, []insight.LSPDiagnostic{{Severity: insight.DiagWarning, Message: "retained below filter"}}))
	before := requireDiagnostic(t, m, initial.Path, "retained below filter")
	settings := m.Settings()
	settings.MinSeverity = "error"
	settings.DiagInEditor, settings.DiagInTree = false, false
	m.SetSettings(settings)
	batch := requireDiagnostic(t, m, initial.Path, "retained below filter")
	if batch.Diagnostics[0].Severity != insight.DiagWarning || batch.ID != before.ID ||
		batch.State != before.State || batch.Boundary.Producer != before.Boundary.Producer || len(c.Owner.Snapshot()) != 1 {
		t.Fatal("view policy restarted a producer or changed its authoritative fact")
	}
	if errors, warnings, hints := m.ProjectDiagnosticCounts(); errors != 0 || warnings != 0 || hints != 0 {
		t.Fatalf("policy did not filter projection: %d %d %d", errors, warnings, hints)
	}
}

// The audit's clean Quarry project counted a cgo C file's "file not found"
// as an error: clangd lacks the include path that the Go build passes. A
// result whose only errors are the server's catalog setup codes, in a file
// that Crude never saw clean or changed, is setup; an edit makes it code.
func TestMissingHeaderInAnUntouchedFileIsSetup(t *testing.T) {
	m, r, root := lifecycleManager(t)
	s := sourcesOf(t, m, root)
	path := filepath.Join(root, "codec.c")
	createFile(t, path, "#include \"codec.h\"\nint f(void) { return 1; }\n")
	snapshot := s.Open(path)
	awaitLSP(t, func() bool { return len(r.Snapshot()) == 1 })
	c := r.Snapshot()[0]
	waitDiagnosticSend(t, m, c, snapshot)
	missing := []insight.LSPDiagnostic{{Severity: insight.DiagError, Message: "'codec.h' file not found", Code: "pp_file_not_found", Source: "clang"}}
	c.Emit(c.Publication(path, missing))
	if batch, _ := m.FileDiagnostics(path); !batch.Setup || batch.Counted() {
		t.Fatalf("a missing header in an untouched file was not setup: %+v", batch)
	}
	if ins := m.ProjectInsights(); ins.Errors != 0 {
		t.Fatalf("a setup result was counted: %d errors", ins.Errors)
	}
	// Another kind of error is the code's.
	c.Emit(c.Publication(path, append(slices.Clone(missing), insight.LSPDiagnostic{Severity: insight.DiagError, Message: "use of undeclared identifier", Code: "undeclared_var_use"})))
	if batch, _ := m.FileDiagnostics(path); batch.Setup {
		t.Fatal("a result with a code error was setup")
	}
	// After the user's edit the same error is the code's: they may have typed it.
	edited := s.Edit(snapshot.ID, "#include \"codec2.h\"\nint f(void) { return 1; }\n")
	waitDiagnosticSend(t, m, c, edited)
	c.Emit(c.Publication(path, missing))
	if batch, _ := m.FileDiagnostics(path); batch.Setup || !batch.Counted() {
		t.Fatalf("an edited file's missing header was setup: %+v", batch)
	}
}
