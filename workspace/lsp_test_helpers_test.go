package workspace

import (
	"context"
	"os"
	"testing"
	"time"

	"crude/insight/governor"
	"crude/types/setting"
	"crude/workspace/fileio"
	"crude/workspace/langserver"
	"crude/workspace/livedoc"
)

type testLogger struct{}

func (testLogger) Info(tag, msg string, pairs ...any)  {}
func (testLogger) Warn(tag, msg string, pairs ...any)  {}
func (testLogger) Error(tag, msg string, pairs ...any) {}
func (testLogger) Debug(tag, msg string, pairs ...any) {}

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

// probeSources binds a real document service to manager, as the workspace does.
func probeSources(t *testing.T, manager *langserver.Manager, root string) *livedoc.Service {
	t.Helper()
	sources := livedoc.New(root, nil, manager)
	t.Cleanup(sources.Close)
	return sources
}

var _ = context.Background

func analysisGovernor(t *testing.T, processes int) *governor.Governor {
	t.Helper()
	g, err := governor.New(governor.Limits{MaxProcesses: processes, MaxWaiting: 16})
	if err != nil {
		t.Fatal(err)
	}
	return g
}
