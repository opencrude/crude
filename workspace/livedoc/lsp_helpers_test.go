package livedoc

import (
	"os"
	"testing"
	"time"

	"crude/insight/governor"
	"crude/lsp/lspclient/lspclienttest"
	"crude/types/setting"
	"crude/workspace/fileio"
	"crude/workspace/langserver"
)

// The workspace package keeps its own copies of the helpers that its
// connected tests use.

func createFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func awaitLSP(t *testing.T, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !check() {
		if time.Now().After(deadline) {
			t.Fatal("LSP lifecycle did not settle")
		}
		time.Sleep(time.Millisecond)
	}
}

// trustAnalysis is explicit test-fixture admission, never called by negative
// trust tests or production constructors.
func trustAnalysis(t *testing.T, manager *langserver.Manager, root string) {
	t.Helper()
	g, err := governor.New(governor.Limits{MaxProcesses: 16, MaxWaiting: 64})
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.SetAnalysisGovernor(g, "test-workspace", "test-generation"); err != nil {
		t.Fatal(err)
	}
	identity, err := fileio.DirectoryIdentity(root)
	if err != nil {
		t.Fatal(err)
	}
	manager.SetWorkspaceRoot(root)
	manager.SetAnalysisPolicy(setting.WorkspaceAnalysis{Trust: setting.AnalysisTrusted}, identity)
}

// lifecycleManager returns a trusted manager over the fake transport.
func lifecycleManager(t *testing.T) (*langserver.Manager, *lspclienttest.Runtime, string) {
	t.Helper()
	r := &lspclienttest.Runtime{}
	m := langserver.New(nil, r)
	root := t.TempDir()
	m.SetWorkspaceRoot(root)
	trustAnalysis(t, m, root)
	t.Cleanup(m.Close)
	return m, r, root
}

// probeSources binds a real document service to manager, as the workspace does.
func probeSources(t *testing.T, manager *langserver.Manager, root string) *Service {
	t.Helper()
	sources := New(root, nil, manager)
	t.Cleanup(sources.Close)
	return sources
}

func editorDisabledSettings() setting.LSP {
	settings := setting.DefaultLSP()
	settings.Enabled = false
	return settings
}
