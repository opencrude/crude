package langserver

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"crude/lsp/lspclient/lspclienttest"
	"crude/types/insight"
	"crude/types/setting"
)

func projectFixture(t *testing.T) (*Manager, *lspclienttest.Runtime, string, insight.LSPProjectProducer) {
	t.Helper()
	m, r, root := lifecycleManager(t)
	probeSources(t, m, root)
	for _, name := range []string{"main.go", "util.go"} {
		createFile(t, filepath.Join(root, name), "package main\n")
	}
	producer := insight.LSPProjectProducer{Root: root, Spec: setting.LSPServerSpec{Command: "project-check", Args: []string{"--stdio"}}}
	return m, r, root, producer
}

func startedProject(t *testing.T, m *Manager, r *lspclienttest.Runtime) *lspclienttest.Client {
	t.Helper()
	awaitLSP(t, func() bool {
		clients := r.Snapshot()
		if len(clients) != 1 {
			return false
		}
		clients[0].Mu.Lock()
		defer clients[0].Mu.Unlock()
		return clients[0].Started && clients[0].Unopened != nil
	})
	awaitLSP(t, func() bool { _, status, _ := m.Status(); return status != insight.LSPStarting })
	return r.Snapshot()[0]
}

// A project producer is the path to problems in files nobody opened: it
// starts without a document, sends no didOpen, and its reports reach the
// shared facts that Problems and the status summary read.
func TestProjectProducerReportsUnopenedFilesWithoutOpeningThem(t *testing.T) {
	m, r, root, producer := projectFixture(t)
	m.SetProjectProducers([]insight.LSPProjectProducer{producer})
	client := startedProject(t, m, r)
	if calls := client.Snapshot(); len(calls) != 0 {
		t.Fatalf("a project producer sent document traffic: %v", calls)
	}
	if got := r.Specs[0]; got.Command != "project-check" || r.Roots[0] == "" {
		t.Fatalf("launch = %+v at %q", got, r.Roots[0])
	}

	util := filepath.Join(root, "util.go")
	client.EmitUnopened(util, insight.LSPDiagnostic{Line: 0, Col: 8, EndLine: 0, EndCol: 12, Message: "undefined: x", Severity: insight.DiagError})
	batch, ok := m.FileDiagnostics(util)
	if !ok || !batch.FromProjectCheck() || batch.HasExactSource() || len(batch.Diagnostics) != 1 {
		t.Fatalf("project fact = %+v present=%v", batch, ok)
	}
	if summary := m.ProjectInsights(); summary.Errors != 1 || summary.FilesAffected != 1 {
		t.Fatalf("summary does not count the unopened file: %+v", summary)
	}

	// An editor edit elsewhere changes editor context, not the project's
	// report. The server republishes what the edit affects.
	editorSource(t, m, filepath.Join(root, "main.go"), "package main\nfunc main() {}\n")
	if batch, _ := m.FileDiagnostics(util); !batch.FromProjectCheck() {
		t.Fatalf("an unrelated editor change made the project fact stale: %+v", batch)
	}

	// The fix clears the problem: the server reports an empty batch.
	client.EmitUnopened(util)
	if batch, _ := m.FileDiagnostics(util); !batch.FromProjectCheck() || len(batch.Diagnostics) != 0 {
		t.Fatalf("clearing batch = %+v", batch)
	}
	if summary := m.ProjectInsights(); summary.Errors != 0 {
		t.Fatalf("summary kept a fixed problem: %+v", summary)
	}

	// Reports outside the project root are ignored.
	client.EmitUnopened(filepath.Join(filepath.Dir(root), "elsewhere.go"), insight.LSPDiagnostic{Message: "outside"})
	if _, ok := m.FileDiagnostics(filepath.Join(filepath.Dir(root), "elsewhere.go")); ok {
		t.Fatal("a report outside the workspace was published")
	}
}

func TestOpenDocumentOwnsItsFileAndProducerRemovalClearsFacts(t *testing.T) {
	m, r, root, producer := projectFixture(t)
	m.SetProjectProducers([]insight.LSPProjectProducer{producer})
	client := startedProject(t, m, r)
	util := filepath.Join(root, "util.go")
	client.EmitUnopened(util, insight.LSPDiagnostic{Message: "from the project"})
	if batch, _ := m.FileDiagnostics(util); !batch.FromProjectCheck() {
		t.Fatalf("project fact missing: %+v", batch)
	}

	// Opening the file hands it to the document. The project view goes away
	// and later unopened reports for it are ignored while it stays open.
	editorSource(t, m, util, "package main\n")
	if batch, ok := m.FileDiagnostics(util); ok && batch.FromProjectCheck() {
		t.Fatalf("the project view survived an open document: %+v", batch)
	}
	client.EmitUnopened(util, insight.LSPDiagnostic{Message: "late project report"})
	if batch, ok := m.FileDiagnostics(util); ok && batch.FromProjectCheck() {
		t.Fatalf("an unopened report replaced an open document's facts: %+v", batch)
	}

	main := filepath.Join(root, "main.go")
	client.EmitUnopened(main, insight.LSPDiagnostic{Message: "main problem"})
	if batch, _ := m.FileDiagnostics(main); !batch.FromProjectCheck() {
		t.Fatalf("project fact missing for main.go: %+v", batch)
	}
	m.SetProjectProducers(nil)
	if _, ok := m.FileDiagnostics(main); ok {
		t.Fatal("facts of a removed producer are still visible")
	}
	awaitLSP(t, func() bool {
		client.Mu.Lock()
		defer client.Mu.Unlock()
		return client.Stopped
	})
}

func TestProjectProducerRespectsTrustPauseAndRoot(t *testing.T) {
	r := &lspclienttest.Runtime{}
	m := New(nil, r)
	t.Cleanup(m.Close)
	root := t.TempDir()
	m.SetWorkspaceRoot(root)
	m.SetProjectProducers([]insight.LSPProjectProducer{{Root: root, Spec: setting.LSPServerSpec{Command: "project-check"}}})
	time.Sleep(50 * time.Millisecond)
	if len(r.Snapshot()) != 0 {
		t.Fatal("a project producer started in an untrusted folder")
	}

	m2, r2, root2, producer := projectFixture(t)
	outside := producer
	outside.Root = filepath.Dir(root2)
	m2.SetProjectProducers([]insight.LSPProjectProducer{outside})
	if got := m2.ProjectProducers(); len(got) != 0 {
		t.Fatalf("a producer outside the workspace was accepted: %+v", got)
	}
	m2.Stop()
	m2.SetProjectProducers([]insight.LSPProjectProducer{producer})
	time.Sleep(50 * time.Millisecond)
	if len(r2.Snapshot()) != 0 {
		t.Fatal("a project producer started while language servers were stopped")
	}
	m2.StartForWorkspace(root2)
	startedProject(t, m2, r2)
}

// Refresh is how the user clears results a server got wrong, for example
// stale "missing metadata" errors after an import cycle was fixed on disk. The
// new server reports only the files that still have problems, so a result of
// the stopped server must not stay in Problems as an out-of-date error.
// Stop alone keeps the results visible as out of date.
func TestRefreshReplacesTheStoppedServersProjectResults(t *testing.T) {
	m, r, root, producer := projectFixture(t)
	m.SetProjectProducers([]insight.LSPProjectProducer{producer})
	first := startedProject(t, m, r)
	util, main := filepath.Join(root, "util.go"), filepath.Join(root, "main.go")
	first.EmitUnopened(util, insight.LSPDiagnostic{Message: "could not import crude/fileio", Severity: insight.DiagError})
	first.EmitUnopened(main, insight.LSPDiagnostic{Message: "still wrong", Severity: insight.DiagError})

	m.Stop()
	if batch, ok := m.FileDiagnostics(util); !ok || batch.State != insight.Stale {
		t.Fatalf("stopped server's result = %+v present=%v; want it kept as out of date", batch, ok)
	}
	m.StartForWorkspace(root)
	awaitLSP(t, func() bool { return len(r.Snapshot()) == 2 })

	m.RestartAll(root)
	if _, ok := m.FileDiagnostics(util); ok {
		t.Fatal("Refresh kept a result of the stopped server; the new server does not report clean files")
	}
	awaitLSP(t, func() bool {
		clients := r.Snapshot()
		if len(clients) != 3 {
			return false
		}
		clients[2].Mu.Lock()
		defer clients[2].Mu.Unlock()
		return clients[2].Started && clients[2].Unopened != nil
	})
	r.Snapshot()[2].EmitUnopened(main, insight.LSPDiagnostic{Message: "still wrong", Severity: insight.DiagError})
	if _, ok := m.FileDiagnostics(util); ok {
		t.Fatal("a result of the stopped server came back after Refresh")
	}
	if batch, ok := m.FileDiagnostics(main); !ok || batch.State == insight.Stale || len(batch.Diagnostics) != 1 {
		t.Fatalf("new server's result = %+v present=%v", batch, ok)
	}
	if summary := m.ProjectInsights(); summary.Errors != 1 || summary.FilesAffected != 1 {
		t.Fatalf("summary after Refresh = %+v; want only the current error", summary)
	}
}

func TestRefreshReplacesClosedDocumentAndReleasedProbeResults(t *testing.T) {
	for _, origin := range []string{"closed editor", "released disk probe"} {
		t.Run(origin, func(t *testing.T) {
			m, runtime, root := probeManager(t)
			path := filepath.Join(root, "closed.go")
			createFile(t, path, "package main\n")
			if origin == "closed editor" {
				editorSource(t, m, path, "package main\n")
			}
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			result, settled, _, err := m.ProbeDiagnostics(ctx, path)
			if err != nil || !settled || len(result.Diagnostics) != 1 {
				t.Fatalf("initial diagnostic: %+v, settled=%v, err=%v", result, settled, err)
			}
			if origin == "closed editor" {
				closeEditor(t, m, path)
			}
			first := runtime.Snapshot()[0]
			late := first.Publication(path, []insight.LSPDiagnostic{{Message: "late old error", Severity: insight.DiagError}})
			m.Stop()
			if batch, ok := m.FileDiagnostics(path); !ok || batch.State != insight.Stale {
				t.Fatalf("Stop lost out-of-date evidence: %+v, present=%v", batch, ok)
			}
			m.RestartAll(root)
			if batch, ok := m.FileDiagnostics(path); ok {
				t.Fatalf("Refresh kept a %s result: %+v", origin, batch)
			}
			first.Emit(late)
			if _, ok := m.FileDiagnostics(path); ok {
				t.Fatal("a retired callback revived a result after Refresh")
			}
			if summary := m.ProjectInsights(); summary.Errors != 0 || summary.FilesAffected != 0 {
				t.Fatalf("Problems still counts the closed view: %+v", summary)
			}
		})
	}
}

func TestRefreshKeepsLiveUnsavedDocumentUntilReplacementDiagnostics(t *testing.T) {
	m, runtime, root := probeManager(t)
	path := filepath.Join(root, "open.go")
	createFile(t, path, "package main\n")
	const unsaved = "package main\nvar unsaved = 1\n"
	source := editorSource(t, m, path, unsaved)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	before, settled, _, err := m.ProbeDiagnostics(ctx, path)
	if err != nil || !settled || len(before.Diagnostics) != 1 {
		t.Fatalf("initial diagnostic: %+v, settled=%v, err=%v", before, settled, err)
	}
	first := runtime.Snapshot()[0]
	late := first.Publication(path, []insight.LSPDiagnostic{{Message: "retired error", Severity: insight.DiagError}})
	m.RestartAll(root)
	if retained, ok := m.FileDiagnostics(path); !ok || retained.ID != before.ID || retained.State != insight.Stale {
		t.Fatalf("Refresh discarded the live document's evidence: %+v, present=%v", retained, ok)
	}
	after, err := sourcesOf(t, m, root).Snapshot(source.ID)
	if err != nil || after.Revision != source.Revision || string(after.Text) != unsaved {
		t.Fatalf("Refresh changed unsaved work: %+v, err=%v", after, err)
	}
	awaitLSP(t, func() bool { return len(runtime.Snapshot()) == 2 })
	second := runtime.Snapshot()[1]
	waitDiagnosticSend(t, m, second, source)
	second.Emit(second.Publication(path, nil))
	first.Emit(late)
	if summary := m.ProjectInsights(); summary.Errors != 0 {
		t.Fatalf("Problems kept an old error after replacement: %+v", summary)
	}
	second.Emit(second.Publication(path, []insight.LSPDiagnostic{{Message: "current error", Severity: insight.DiagError}}))
	if summary := m.ProjectInsights(); summary.Errors != 1 {
		t.Fatalf("Refresh suppressed a new error: %+v", summary)
	}
}
