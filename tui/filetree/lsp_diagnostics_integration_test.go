package filetree

import (
	"maps"
	"path/filepath"
	"testing"

	"crude/types/insight"
)

// The tree owns counters only. Canonical source qualification belongs to the
// viewmodel adapter, exercised by the connected multi-shell diagnostic journey.
// This projection test uses detached facts, not a second raw manager callback.
func TestSharedDiagnosticProjectionRetainsTreePathsAndExpansion(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "sub")
	mkdirForTest(t, sub)
	a, b, deep := filepath.Join(root, "a.go"), filepath.Join(root, "b.go"), filepath.Join(sub, "deep.go")
	for _, path := range []string{a, b, deep} {
		createFileForTest(t, path, "package main\n")
	}
	tree := NewFileTreeModel(root)
	v := 7
	makeFact := func(id, path string, severities ...int) insight.Diagnostics {
		ds := make([]insight.LSPDiagnostic, 0, len(severities))
		for _, severity := range severities {
			ds = append(ds, insight.LSPDiagnostic{Severity: severity})
		}
		return insight.Diagnostics{ID: id, Binding: "exact-version", WireVersion: 7, ReportedVersion: &v, State: insight.Provisional,
			Boundary: insight.Boundary{Source: insight.Source{Path: path}, Context: insight.Context{UnknownInputs: []string{"Build graph unknown"}}}, Diagnostics: ds}
	}
	snapshot := map[string]insight.Diagnostics{
		a: makeFact("fact-a", a, insight.DiagError), b: makeFact("fact-b", b, insight.DiagWarning, insight.DiagHint), deep: makeFact("fact-deep", deep, insight.DiagError),
	}
	// The shell receives only the files whose results changed.
	previous := map[string]insight.Diagnostics{}
	project := func(snapshot map[string]insight.Diagnostics) {
		changed := map[string]insight.Diagnostics{}
		for path, fact := range snapshot {
			if old, ok := previous[path]; !ok || old.ID != fact.ID || old.State != fact.State {
				changed[path] = fact
			}
		}
		for path := range previous {
			if _, ok := snapshot[path]; !ok {
				changed[path] = insight.Diagnostics{}
			}
		}
		previous = maps.Clone(snapshot)
		for path, fact := range changed {
			errs, warns, hints := 0, 0, 0
			if fact.HasExactSource() {
				for _, d := range fact.Diagnostics {
					switch d.Severity {
					case insight.DiagError:
						errs++
					case insight.DiagWarning:
						warns++
					default:
						hints++
					}
				}
			}
			tree.SetDiagnostics(path, errs, warns, hints)
		}
	}
	project(snapshot)
	if node := tree.NodeByPath(a); node == nil || node.DiagErrors != 1 || node.DiagnosticCount != 1 {
		t.Fatal("observed error lost in tree")
	}
	if node := tree.NodeByPath(b); node == nil || node.DiagWarnings != 1 || node.DiagHints != 1 {
		t.Fatal("second source counters lost")
	}
	tree.Expand(sub)
	if node := tree.NodeByPath(deep); node == nil || node.DiagErrors != 1 {
		t.Fatal("pre-expansion projection lost")
	}
	if tree.Root.DiagnosticCount != 4 {
		t.Fatalf("root counter=%d", tree.Root.DiagnosticCount)
	}
	// Tree path normalization remains independent of producer/source identity.
	tree.SetDiagnostics(a+"/./.", 2, 0, 0)
	if tree.NodeByPath(a).DiagErrors != 2 {
		t.Fatal("tree counter key was not normalized")
	}
	// Stop keeps stale evidence in Problems, but a stale source is not a current
	// file-tree badge. The fact itself is never cleared or rewritten by the tree.
	stale := snapshot[a]
	stale.State = insight.Stale
	snapshot[a] = stale
	project(snapshot)
	if tree.NodeByPath(a).DiagnosticCount != 0 || snapshot[a].ID != "fact-a" || len(snapshot[a].Diagnostics) != 1 {
		t.Fatal("stale projection lost provenance or painted current")
	}
}
