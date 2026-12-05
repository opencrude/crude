package workspace

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"crude/agent/toolstore"
	"crude/insight/catalog"
	"crude/lsp/lspclient/lspclienttest"
	"crude/types/insight"
	"crude/workspace/document"
	"crude/workspace/langserver"
)

// TestFixtureLanguageServerHelper is the fixture language server when a test
// of this package starts the program named by lspclienttest.FixturePack.
func TestFixtureLanguageServerHelper(t *testing.T) {
	if os.Getenv("CRUDE_FIXTURE_LS") == "" {
		return
	}
	lspclienttest.ServeFixture()
}

func writeTree(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	createFile(t, path, text)
}

func awaitAssembly(t *testing.T, m *langserver.Manager, ready func(insight.AssemblyPlan) bool) insight.AssemblyPlan {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if plan := m.Assembly(); ready(plan) {
			return plan
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("assembly did not settle: %+v", m.Assembly())
	return insight.AssemblyPlan{}
}

func assemblyLanguage(plan insight.AssemblyPlan, id string) (insight.AssemblyLanguage, bool) {
	for _, language := range plan.Languages {
		if language.ID == id {
			return language, true
		}
	}
	return insight.AssemblyLanguage{}, false
}

// A language that exists only in a catalog pack runs through every stage
// with no Go change: discovery finds its files, native setup approves catalog
// acquisition, independent evaluation initializes the staged executable, then
// activation starts a whole-project check, and Problems gets an
// error for a file nobody opened. Fixing the file clears the error.
func TestFixtureLanguageRunsThroughEveryStage(t *testing.T) {
	var doc catalog.Document
	if err := json.Unmarshal([]byte(lspclienttest.FixturePack), &doc); err != nil {
		t.Fatal(err)
	}
	doc.Servers[0].Package = "fixture-acquired"
	trace := filepath.Join(t.TempDir(), "roots.txt")
	doc.Servers[0].Environment["CRUDE_FIXTURE_TRACE"] = trace
	doc.Packages = append(doc.Packages, catalog.PackageRecord{Name: "fixture-acquired", Licenses: []string{"MIT"},
		Source: catalog.PackageSourceRecord{ID: "pkg:github/fixture/fixture-acquired@v1",
			Assets: []catalog.AssetRecord{{Targets: catalog.CurrentTargets(), File: "server.zip", Bin: setupFixtureBin()}}},
		Bin: map[string]string{"fixture-ls": "{{source.asset.bin}}"}})
	pack := t.TempDir()
	if err := os.WriteFile(filepath.Join(pack, "fixture.json"), mustJSON(t, doc), 0600); err != nil {
		t.Fatal(err)
	}
	if problems := catalog.UsePacks(pack); len(problems) != 0 {
		t.Fatal(problems)
	}
	t.Cleanup(func() { catalog.UsePacks(filepath.Join(pack, "none")) })
	serveCatalogArtifact(t, fixtureExecutableArchive(t, setupFixtureBin()), "/fixture/fixture-acquired/releases/download/v1/server.zip")
	store, err := toolstore.Open(temporaryToolStore(t))
	if err != nil {
		t.Fatal(err)
	}
	w, _ := decisionFixture(t)
	root, m := w.RootPath, w.LSPMgr
	writeTree(t, filepath.Join(root, "fixture.project"), "")
	broken := filepath.Join(root, "src", "broken.fxl")
	writeTree(t, broken, "fine\nan ERROR here\n")
	writeTree(t, filepath.Join(root, "src", "clean.fxl"), "fine\n")
	writeTree(t, filepath.Join(root, "unsupported.fxm"), "still editable\n")

	m.SetToolStore(store)
	probeSources(t, m, root)
	trustAnalysis(t, m, root)
	m.RefreshAssembly()

	awaitAssembly(t, m, func(p insight.AssemblyPlan) bool {
		language, ok := assemblyLanguage(p, "fixturelang")
		return p.State == insight.AssemblyReady && ok && language.Status == insight.ToolMissing
	})
	setup := NewProjectToolSetupOwner(w, store)
	defer setup.Close()
	owner := document.Owner{ClientID: "native-fixture-shell", Epoch: 1}
	review := setupReview(t, setup, owner)
	var selected []string
	for _, item := range review.Review.Items {
		if item.Package == "fixture-acquired" {
			selected = append(selected, item.ID)
		}
	}
	if len(selected) != 1 || !review.NeedsDecision {
		t.Fatalf("native setup needs: %+v", review)
	}
	result, err := setup.Decide(t.Context(), owner, "native-fixture-install", review.ID, selected)
	if err != nil || len(result.Items) != 1 || !result.Items[0].Installed || result.Items[0].Evaluation != toolEvaluationPassed {
		t.Fatalf("acquire/evaluate: %+v %v", result, err)
	}
	plan := awaitAssembly(t, m, func(p insight.AssemblyPlan) bool {
		language, ok := assemblyLanguage(p, "fixturelang")
		return p.State == insight.AssemblyReady && ok && language.Status == insight.ToolReady
	})
	language, ok := assemblyLanguage(plan, "fixturelang")
	if !ok || language.Status != insight.ToolReady || language.Scope != insight.CoverageProject ||
		language.Files != 2 || language.Root != root || language.Source != insight.ToolSourceStore {
		t.Fatalf("fixture language plan = %+v (found %v)", language, ok)
	}

	deadline := time.Now().Add(20 * time.Second)
	for {
		batch, ok := m.FileDiagnostics(broken)
		if ok && batch.FromProjectCheck() && len(batch.Diagnostics) == 1 && batch.Diagnostics[0].Line == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no project error for the unopened file: %+v %v; health %+v", batch, ok, m.ServerHealthSnapshots())
		}
		time.Sleep(20 * time.Millisecond)
	}
	if summary := m.ProjectInsights(); summary.Errors != 1 || summary.FilesAffected != 1 {
		t.Fatalf("status summary = %+v", summary)
	}
	if openedDocuments := m.OpenDocuments(); openedDocuments != 0 {
		t.Fatalf("project diagnostic required opening %d documents", openedDocuments)
	}
	missing, ok := assemblyLanguage(plan, "fixturemissing")
	if !ok || missing.Status != insight.ToolMissing || !strings.Contains(plan.Message, "Install the missing servers") {
		t.Fatalf("partial project support was hidden: %+v", plan)
	}
	roots, err := os.ReadFile(trace)
	if err != nil {
		t.Fatal(err)
	}
	checkedRoots := strings.Split(strings.TrimSpace(string(roots)), "\n")
	if len(checkedRoots) != 2 || checkedRoots[0] == root || checkedRoots[1] != root {
		t.Fatalf("independent check must precede project activation: %q", checkedRoots)
	}
	if _, err := os.Stat(checkedRoots[0]); !os.IsNotExist(err) {
		t.Fatalf("joined check retained its scratch root: %v", err)
	}
	var project bool
	for _, health := range m.ServerHealthSnapshots() {
		project = project || health.Scope == insight.CoverageProject && strings.Contains(health.Coverage, "whole project")
	}
	if !project {
		t.Fatalf("coverage does not state the whole-project check: %+v", m.ServerHealthSnapshots())
	}

	// The fix clears the error: the server checks again when files change.
	createFile(t, broken, "fine\nnow fixed\n")
	m.NotifyWatchedFilesChanged(context.Background(), broken, 2)
	deadline = time.Now().Add(20 * time.Second)
	for {
		if batch, _ := m.FileDiagnostics(broken); len(batch.Diagnostics) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the fixed file still shows the error")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
