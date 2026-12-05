package workspace

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"crude/lsp/lspclient/lspclienttest"
	"crude/workspace/langserver"

	"crude/types/insight"
	"crude/workspace/document"
)

// editorSource exercises the canonical owner, including its send-intent path.
// It is not a raw manager API adapter and never invents source identities.
func editorSource(t *testing.T, m *langserver.Manager, path, text string) document.Snapshot {
	t.Helper()
	if documentsOf(m) == nil {
		probeSources(t, m, filepath.Dir(path))
	}
	if _, err := os.Stat(path); os.IsNotExist(err) {
		createFile(t, path, text)
	}
	owner := document.Owner{ClientID: "fixture-editor", Epoch: 1}
	snapshot, err := documentsOf(m).Open(owner, path)
	if err != nil {
		t.Fatal(err)
	}
	if string(snapshot.Text) != text {
		documentEdit(t, documentsOf(m), owner, snapshot.ID, "replace-"+text, snapshot.Revision, 0, len(snapshot.Text), text)
		snapshot, err = documentsOf(m).Snapshot(snapshot.ID)
		if err != nil {
			t.Fatal(err)
		}
	}
	return snapshot
}

func waitDiagnosticSend(t *testing.T, m *langserver.Manager, c *lspclienttest.Client, snapshot document.Snapshot) {
	t.Helper()
	awaitLSP(t, func() bool {
		c.Mu.Lock()
		b := c.Boundaries[snapshot.Path]
		c.Mu.Unlock()
		caps := m.AssistanceCapabilities(snapshot.Path)
		return caps.SynchronizedSource.DocumentID == snapshot.ID && caps.SynchronizedSource.Revision == snapshot.Revision &&
			m.FileSynchronized(caps.SynchronizedSource, caps.SynchronizedContext) && b.Source == caps.SynchronizedSource
	})
}

func diagnosticFixture(t *testing.T) (*langserver.Manager, *lspclienttest.Client, document.Snapshot) {
	t.Helper()
	m, r, root := lifecycleManager(t)
	snapshot := editorSource(t, m, filepath.Join(root, "main.go"), "package main\r\nvar text = \"😀\"\r\n")
	awaitLSP(t, func() bool { return len(r.Snapshot()) == 1 })
	c := r.Snapshot()[0]
	waitDiagnosticSend(t, m, c, snapshot)
	return m, c, snapshot
}

func requireDiagnostic(t *testing.T, m *langserver.Manager, path, message string) insight.Diagnostics {
	t.Helper()
	batch, ok := m.FileDiagnostics(path)
	if !ok || batch.ID == "" || !batch.HasExactSource() || len(batch.Diagnostics) != 1 || batch.Diagnostics[0].Message != message {
		t.Fatalf("diagnostic fact = %+v, present=%v; want exact %q", batch, ok, message)
	}
	return batch
}

func TestInsightDiagnosticsShareCanonicalFactAcrossConsumers(t *testing.T) {
	m, c, initial := diagnosticFixture(t)
	unsaved := "package main\r\nvar text = \"😀未保存\"\r\n"
	current := editorSource(t, m, initial.Path, unsaved)
	second, err := documentsOf(m).Open(document.Owner{ClientID: "second-shell", Epoch: 3}, initial.Path)
	if err != nil {
		t.Fatal(err)
	}
	if second.ID != current.ID || second.Revision != current.Revision || string(second.Text) != unsaved {
		t.Fatalf("second shell did not borrow canonical source: %+v", second)
	}
	// Disk still contains the initial, deliberately different source.
	waitDiagnosticSend(t, m, c, current)
	p := c.Publication(current.Path, []insight.LSPDiagnostic{{Line: 1, Col: 12, EndLine: 1, EndCol: 14, Message: "unsaved emoji finding"}})
	c.Emit(p)
	editor := requireDiagnostic(t, m, current.Path, "unsaved emoji finding")
	want := []insight.LSPDiagnostic{{Line: 1, Col: 12, EndLine: 1, EndCol: 14, Severity: insight.DiagError, Message: "unsaved emoji finding"}}
	if !reflect.DeepEqual(editor.Diagnostics, want) || editor.State != insight.Provisional || len(editor.Boundary.Context.UnknownInputs) == 0 {
		t.Fatalf("normalization or missing-context qualification = %+v", editor)
	}
	source := editor.Boundary.Source
	if source.DocumentID != current.ID || source.Revision != current.Revision || source.WorkspaceGeneration != current.AnalysisGeneration ||
		source.Lifetime != current.AnalysisLifetime || source.Kind != "canonical" || source.Path != current.Path {
		t.Fatalf("publication invented a source owner: %+v canonical=%+v", source, current)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	diags, quiet, view, err := m.ProbeDiagnostics(ctx, current.Path)
	if err != nil || !quiet || !view.BufferDiffers || view.SourceText != unsaved || view.Source != source ||
		diags.ID != editor.ID || !reflect.DeepEqual(diags.Diagnostics, want) {
		t.Fatalf("agent did not consume the editor's exact fact: diags=%+v quiet=%v view=%+v err=%v", diags, quiet, view, err)
	}
	global := m.AllDiagnostics()[current.Path]
	if global.ID != editor.ID || !reflect.DeepEqual(global.Diagnostics, want) {
		t.Fatal("global projection created a second answer")
	}
	if errors, warnings, hints := m.ProjectDiagnosticCounts(); errors != 1 || warnings != 0 || hints != 0 {
		t.Fatalf("omitted severity not counted once: %d %d %d", errors, warnings, hints)
	}
}

func TestInsightDiagnosticsEditAndEqualTextUndoFenceCallbacks(t *testing.T) {
	m, c, initial := diagnosticFixture(t)
	old := c.Publication(initial.Path, []insight.LSPDiagnostic{{Severity: 1, Message: "old source"}})
	c.Emit(old)
	before := requireDiagnostic(t, m, initial.Path, "old source")
	owner := document.Owner{ClientID: "fixture-editor", Epoch: 1}
	changed := documentEdit(t, documentsOf(m), owner, initial.ID, "temporary", initial.Revision, 0, 7, "changed")
	delayed := old
	delayed.Sequence += 50
	delayed.Diagnostics = nil
	c.Emit(delayed)
	if batch, _ := m.FileDiagnostics(initial.Path); batch.ID != before.ID || batch.State != insight.Stale || batch.HasExactSource() {
		t.Fatalf("canonical edit allowed a delayed old-source clear: %+v", batch)
	}
	if _, err := documentsOf(m).Undo(owner, initial.ID, "equal-text-undo", changed.Revision); err != nil {
		t.Fatal(err)
	}
	current, err := documentsOf(m).Snapshot(initial.ID)
	if err != nil || string(current.Text) != "package main\r\nvar text = \"😀\"\r\n" || current.Revision <= initial.Revision {
		t.Fatalf("undo did not restore bytes under a newer revision: %+v %v", current, err)
	}
	old.Sequence += 100 // A newer callback sequence cannot revive an old source.
	old.Diagnostics = nil
	c.Emit(old)
	stale, _ := m.FileDiagnostics(initial.Path)
	if stale.ID != before.ID || stale.State != insight.Stale || stale.HasExactSource() || stale.Diagnostics[0].Message != "old source" {
		t.Fatalf("equal-text undo revived old clean publication: %+v", stale)
	}
	waitDiagnosticSend(t, m, c, current)
	next := c.Publication(initial.Path, []insight.LSPDiagnostic{{Severity: 2, Message: "new source"}})
	if next.WireVersion == before.WireVersion || next.Boundary.Source.Revision != current.Revision {
		t.Fatal("canonical revision did not receive a new wire association")
	}
	c.Emit(next)
	after := requireDiagnostic(t, m, initial.Path, "new source")
	if after.ID == before.ID {
		t.Fatal("new publication reused old fact identity")
	}
}
