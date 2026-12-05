package langserver

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"crude/lsp/lspclient/lspclienttest"
	"crude/types/insight"
	"crude/types/setting"
)

func writeTree(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	createFile(t, path, text)
}

func awaitAssembly(t *testing.T, m *Manager, ready func(insight.AssemblyPlan) bool) insight.AssemblyPlan {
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

// A server that is not installed is never launched. The plan and the status
// name the missing program, and editing the file stays usable.
func TestMissingServerIsNamedAndNotLaunched(t *testing.T) {
	lspclienttest.UseFixturePack(t)
	m, r, root := lifecycleManager(t)
	path := filepath.Join(root, "notes.fxm")
	createFile(t, path, "text\n")
	m.RefreshAssembly()
	plan := awaitAssembly(t, m, func(p insight.AssemblyPlan) bool {
		_, ok := assemblyLanguage(p, "fixturemissing")
		return p.State == insight.AssemblyReady && ok
	})
	language, _ := assemblyLanguage(plan, "fixturemissing")
	if language.Status != insight.ToolMissing || !strings.Contains(language.Reason, "crude-fixture-server-that-is-not-installed") {
		t.Fatalf("missing server plan = %+v", language)
	}
	if !strings.Contains(plan.Message, "Install the missing servers") {
		t.Fatalf("plan message = %q", plan.Message)
	}
	editorSource(t, m, path, "text\nmore text\n")
	if got := m.ProjectInsights().Language; got.State != insight.LanguageNoServer || !strings.Contains(got.Message, "not installed") {
		t.Fatalf("status = %+v", got)
	}
	time.Sleep(100 * time.Millisecond)
	if len(r.Snapshot()) != 0 {
		t.Fatal("a missing server was launched")
	}
}

// Discovery reads names only, skips hidden folders, and picks the file
// closest to the root as the language's sample.
func TestDiscoveryCountsLanguagesAndPicksShallowSample(t *testing.T) {
	lspclienttest.UseFixturePack(t)
	root := t.TempDir()
	writeTree(t, filepath.Join(root, "deep", "er", "a.fxl"), "")
	writeTree(t, filepath.Join(root, "top.fxl"), "")
	writeTree(t, filepath.Join(root, ".hidden", "b.fxl"), "")
	writeTree(t, filepath.Join(root, "readme.unknownext"), "")
	found := discoverProjectLanguages(context.Background(), root, setting.DefaultLSP())
	language := found.languages["fixturelang"]
	if language == nil || language.files != 2 || language.sample != filepath.Join(root, "top.fxl") {
		t.Fatalf("discovery = %+v", language)
	}
	if found.seen != 3 || found.limited {
		t.Fatalf("seen=%d limited=%v", found.seen, found.limited)
	}
}

// One server for two languages at one root is one process: per-language
// root markers choose the root, they are not part of the server identity.
func TestOneServerForTwoLanguagesSharesOneProcess(t *testing.T) {
	a := setting.LSPServerSpec{LanguageID: "first", Command: "shared-ls", RootMarkers: []string{"a.mod", "a.work"}, WorkspaceRootMarkers: []string{"a.work"}}
	b := setting.LSPServerSpec{LanguageID: "second", Command: "shared-ls"}
	if lspServerKey("file:///p", a) != lspServerKey("file:///p", b) {
		t.Fatal("root markers split one server into two processes")
	}
	if lspServerKey("file:///p", a) == lspServerKey("file:///q", a) {
		t.Fatal("different roots share a process")
	}
}
