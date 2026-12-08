package langserver

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"crude/internal/fileuri"
	"crude/types/insight"
)

// Go to Definition opens library files outside the workspace. Each one used to
// start a server rooted at the library's folder: one more process per folder,
// checking library code as if it were the user's project.
func TestFileOutsideWorkspaceUsesTheWorkspaceServer(t *testing.T) {
	m, r, root := lifecycleManager(t)
	editorSource(t, m, filepath.Join(root, "main.go"), "data")
	awaitLSP(t, func() bool { cs := r.Snapshot(); return len(cs) == 1 && len(cs[0].Snapshot()) == 1 })
	library := filepath.Join(t.TempDir(), "lib")
	for _, name := range []string{"dep.go", "other.go"} {
		path := filepath.Join(library, name)
		mkdir(t, filepath.Dir(path))
		createFile(t, path, "package dep")
		editorSource(t, m, path, "package dep")
	}
	awaitLSP(t, func() bool { cs := r.Snapshot(); return len(cs) >= 1 && len(cs[0].Snapshot()) == 3 })
	if cs := r.Snapshot(); len(cs) != 1 {
		t.Fatalf("library files started %d servers, want the workspace server only", len(cs))
	}
	calls := strings.Join(r.Snapshot()[0].Snapshot(), " ")
	if !strings.Contains(calls, "open:dep.go") || !strings.Contains(calls, "open:other.go") {
		t.Fatalf("the workspace server did not open the library files: %s", calls)
	}
	if servers := m.ServerHealthSnapshots(); len(servers) != 1 {
		t.Fatalf("status lists %d servers, want 1", len(servers))
	}
}

// A problem in a library file is not a problem of the project. Its editor
// shows it while it is open; Problems, the counts and agents leave it out, as
// Zed's project diagnostics, IntelliJ's project errors and rust-analyzer do.
func TestProblemsInFileOutsideWorkspaceStayInItsEditor(t *testing.T) {
	m, r, root := lifecycleManager(t)
	inside := filepath.Join(root, "main.go")
	outside := filepath.Join(t.TempDir(), "lib", "dep.go")
	mkdir(t, filepath.Dir(outside))
	insideSnapshot := editorSource(t, m, inside, "package main\nvar a = 1\n")
	outsideSnapshot := editorSource(t, m, outside, "package dep\nvar b = 2\n")
	awaitLSP(t, func() bool { return len(r.Snapshot()) == 1 })
	c := r.Snapshot()[0]
	waitDiagnosticSend(t, m, c, insideSnapshot)
	waitDiagnosticSend(t, m, c, outsideSnapshot)
	problem := []insight.LSPDiagnostic{{Line: 1, Col: 4, EndLine: 1, EndCol: 5, Severity: insight.DiagError, Message: "broken"}}
	c.Emit(c.Publication(outside, problem))
	c.Emit(c.Publication(inside, problem))
	awaitFreshness(t, m, outside, insight.FreshCurrent)
	awaitFreshness(t, m, inside, insight.FreshCurrent)

	library, _ := m.FileDiagnostics(outside)
	if len(library.Diagnostics) != 1 || !library.Outside || library.Counted() {
		t.Fatalf("library result = %+v; want it shown in its editor, outside the project and not counted", library)
	}
	if project, _ := m.FileDiagnostics(inside); project.Outside || !project.Counted() {
		t.Fatalf("project result = %+v; want it counted", project)
	}
	if insights := m.ProjectInsights(); insights.Errors != 1 || insights.FilesAffected != 1 || insights.FilesTracked != 1 {
		t.Fatalf("project counts %d errors in %d affected and %d tracked files; want only the project file", insights.Errors, insights.FilesAffected, insights.FilesTracked)
	}
	if health := m.ServerHealthSnapshots(); len(health) != 1 || health[0].Errors != 1 || health[0].FilesAffected != 1 {
		t.Fatalf("server health includes library errors: %+v", health)
	}
	if all := m.AllDiagnostics(); !all[outside].Outside || all[inside].Outside {
		t.Fatalf("workspace readers cannot tell the library file apart: %+v", all)
	}

	// The result lasts only while the file is open. Pylance kept library
	// problems after close until a restart (pylance-release#7440).
	m.CloseFile(context.Background(), outside, true)
	if batch, ok := m.FileDiagnostics(outside); ok {
		t.Fatalf("the closed library file keeps its result: %+v", batch)
	}
	if _, ok := m.facts().SnapshotPath(outside); ok {
		t.Fatal("the closed library file still occupies the fact store")
	}
	all := m.AllDiagnostics()
	if _, ok := all[outside]; ok || len(all[inside].Diagnostics) != 1 {
		t.Fatalf("after closing the library file, results = %+v; want only the project file's", all)
	}
}

// A workspace whose only server is rooted in a nested project lends that
// server to an outside file instead of starting one at the workspace root.
func TestFileOutsideWorkspaceUsesANestedProjectServer(t *testing.T) {
	m, r, root := lifecycleManager(t)
	nested := filepath.Join(root, "service")
	mkdir(t, nested)
	createFile(t, filepath.Join(nested, "go.mod"), "module service")
	editorSource(t, m, filepath.Join(nested, "main.go"), "data")
	awaitLSP(t, func() bool { cs := r.Snapshot(); return len(cs) == 1 && len(cs[0].Snapshot()) == 1 })
	servers := m.ServerHealthSnapshots()
	if len(servers) != 1 || servers[0].RootURI != fileuri.FromPath(nested) {
		t.Fatalf("fixture did not root its server in the nested project: %+v", servers)
	}
	outside := filepath.Join(t.TempDir(), "dep.go")
	createFile(t, outside, "package dep")
	editorSource(t, m, outside, "package dep")
	awaitLSP(t, func() bool { cs := r.Snapshot(); return len(cs) >= 1 && len(cs[0].Snapshot()) == 2 })
	if cs := r.Snapshot(); len(cs) != 1 {
		t.Fatalf("an outside file started %d servers, want the nested project's server only", len(cs))
	}
}
