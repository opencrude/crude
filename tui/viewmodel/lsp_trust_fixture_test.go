package viewmodel

import (
	"os"
	"path/filepath"
	goruntime "runtime"
	"testing"

	"crude/insight/governor"
	"crude/types/setting"
	"crude/workspace"
	"crude/workspace/fileio"
	"crude/workspace/langserver"
)

// injectGoServerProgram makes Go's language server command an absolute path
// to a placeholder, so assembly finds a program without a real gopls on PATH.
// The injected runtime answers every request; nothing runs this file.
func injectGoServerProgram(t testing.TB, w *workspace.Workspace) {
	t.Helper()
	program := "gopls"
	if goruntime.GOOS == "windows" {
		program += ".exe"
	}
	executable := filepath.Join(t.TempDir(), program)
	if err := os.WriteFile(executable, []byte("test provider is injected\n"), 0700); err != nil {
		t.Fatal(err)
	}
	s := w.AppDefaults()
	language := s.LSP.Languages["go"]
	language.Enabled, language.Command = true, executable
	languages := make(map[string]setting.LSPLanguage, len(s.LSP.Languages)+1)
	for id, l := range s.LSP.Languages {
		languages[id] = l
	}
	languages["go"] = language
	s.LSP.Languages = languages
	w.SetAppDefaults(s)
}

// grantSemanticFixture is an explicit human-owned, durable workspace grant.
// Only fixtures whose assertions require live semantic providers call it; shared
// shell/workspace constructors and static-only journeys deliberately do not.
func grantSemanticFixture(t *testing.T, w *workspace.Workspace) {
	t.Helper()
	result := w.PreparePreferencesSave(setting.ScopeWorkspace, []setting.Edit{{
		Path: []string{"analysis", "trust"}, After: []byte(`"trusted"`),
	}})()
	if result.Err != nil {
		t.Fatal(result.Err)
	}
	w.ApplyPreferencesSave(result)
	if w.LoadWorkspaceOverrides().AnalysisRootIdentity == "" ||
		w.LoadAppSettings().Analysis.Trust != setting.AnalysisTrusted {
		t.Fatal("semantic fixture did not persist its explicit native-root Trust grant")
	}
}

func restrictFixture(t testing.TB, w *workspace.Workspace) {
	t.Helper()
	result := w.PreparePreferencesSave(setting.ScopeWorkspace, []setting.Edit{{
		Path: []string{"analysis", "trust"}, After: []byte(`"restricted"`),
	}})()
	if result.Err != nil {
		t.Fatal(result.Err)
	}
	w.ApplyPreferencesSave(result)
	if w.LoadAppSettings().Analysis.DecisionNeeded() {
		t.Fatal("restricted fixture did not retain its trust decision")
	}
}

func restrictSyntheticFixture(t testing.TB, app *App, root string) {
	t.Helper()
	w := wsOf(app)
	w.RootPath = root
	db, err := workspace.OpenWorkspaceDB(root)
	if err != nil {
		t.Fatal(err)
	}
	w.WorkspaceDB = db
	restrictFixture(t, w)
}

// Standalone manager fixtures have no retained core to supply process capacity.
func admitSemanticManager(t *testing.T, m *langserver.Manager, root string) {
	t.Helper()
	g, err := governor.New(governor.Limits{MaxProcesses: 2, MaxWaiting: 8})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.SetAnalysisGovernor(g, "viewmodel-semantic-fixture", "test-generation"); err != nil {
		t.Fatal(err)
	}
	identity, err := fileio.DirectoryIdentity(root)
	if err != nil {
		t.Fatal(err)
	}
	m.SetAnalysisPolicy(setting.WorkspaceAnalysis{Trust: setting.AnalysisTrusted}, identity)
}
