package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"crude/core/coreprotocol"
	"crude/types/insight"
	"crude/types/setting"
	"crude/workspace"
	"crude/workspace/document"
	"crude/workspace/langserver"
)

// Keep the private profile and receipts on the normal test disk. Only the
// project belongs on the volume whose folder identity we want to exercise.
func analysisTestProject(t *testing.T) string {
	t.Helper()
	base := os.Getenv("CRUDE_TEST_PROJECT_VOLUME")
	if base == "" {
		base = t.TempDir()
	} else if !filepath.IsAbs(base) {
		t.Fatal("CRUDE_TEST_PROJECT_VOLUME must be an absolute directory")
	}
	parent, err := filepath.EvalSymlinks(base)
	if err != nil {
		t.Fatal(err)
	}
	parent, err = os.MkdirTemp(parent, "crude-trust-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(parent); err != nil {
			t.Error(err)
		}
	})
	root := filepath.Join(parent, "project")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestAnalysisCoreReopensTrustedFolder(t *testing.T) {
	setCoreTestHome(t, t.TempDir())
	root := analysisTestProject(t)
	path := filepath.Join(root, "main.go")
	if err := os.WriteFile(path, []byte("package project\n"), 0600); err != nil {
		t.Fatal(err)
	}

	// Record a real human choice before the next core attaches.
	original := workspace.NewWorkspace(root, "", "tester", setting.Settings{}, coreTestLogger{})
	t.Cleanup(original.Close)
	grant := original.PreparePreferencesSave(setting.ScopeWorkspace, []setting.Edit{
		{Path: []string{"analysis", "trust"}, After: json.RawMessage(`"trusted"`)},
	})()
	if grant.Err != nil || !grant.Effective.Analysis.Trusted() || grant.Overrides.AnalysisRootIdentity == "" {
		t.Fatalf("could not save the original trust choice: %v", grant.Err)
	}
	original.ApplyPreferencesSave(grant)
	original.Close()

	engine := &countedAnalysisRuntime{engine: &semanticLSPClient{}}
	fixtureLSP := semanticLSPFixtureSettings(t)
	var manager *langserver.Manager
	r, err := New(func(root string) (*workspace.Workspace, error) {
		ws := workspace.NewWorkspace(root, "", "tester", setting.Settings{}, coreTestLogger{})
		// The production factory applies defaults before the core checks the
		// folder. This is not a failed check or permission to launch tools yet.
		ws.SetAppDefaults(setting.App{LSP: fixtureLSP})
		manager = ws.LSPMgr
		manager.SetRuntime(engine)
		return ws, nil
	}, filepath.Join(t.TempDir(), "receipts.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	})
	wire := newResourceWire(t, r, "trusted-reopen")
	var attached coreprotocol.AttachResult
	wire.call(t, "", coreprotocol.Attach, coreprotocol.AttachRequest{Root: root}, &attached)
	var status coreprotocol.LSPSnapshot
	wire.call(t, attached.WorkspaceID, coreprotocol.LSPSnapshotMethod, coreprotocol.LSPRequest{}, &status)
	var prefs coreprotocol.SettingsFetchResult
	wire.call(t, attached.WorkspaceID, coreprotocol.SettingsFetch, coreprotocol.Empty{}, &prefs)
	if !prefs.Effective.Analysis.Trusted() || prefs.Overrides.AnalysisRootIdentity != grant.Overrides.AnalysisRootIdentity ||
		status.Insights.Language.State != insight.LanguageIdle {
		t.Fatalf("readable trusted folder opened with a false Problems error: trust=%s, Problems=%+v",
			prefs.Effective.Analysis.Trust, status.Insights.Language)
	}

	var source document.Snapshot
	wire.call(t, attached.WorkspaceID, coreprotocol.DocumentOpen, coreprotocol.DocumentOpenRequest{Path: path}, &source)
	wire.call(t, attached.WorkspaceID, coreprotocol.LSPSetActiveFile, coreprotocol.LSPRequest{Path: path}, nil)
	awaitCoreAnalysis(t, manager, manager, func() bool {
		language := manager.ProjectInsights().Language.State
		return language == insight.LanguageReady || language == insight.LanguageFailed
	})
	wire.call(t, attached.WorkspaceID, coreprotocol.LSPSnapshotMethod, coreprotocol.LSPRequest{}, &status)
	if status.Insights.Language.State != insight.LanguageReady || !status.Ready || engine.constructions.Load() != 1 {
		t.Fatalf("trusted file did not start analysis: Problems=%+v, servers=%d",
			status.Insights.Language, engine.constructions.Load())
	}
}
