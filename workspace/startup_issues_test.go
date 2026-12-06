package workspace

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"crude/workspace/projectstore"

	"crude/agent/collaboration"
	"crude/types/setting"
)

func TestWorkspaceStorageFailureStillConstructsShellWithIssue(t *testing.T) {
	setTestHome(t)
	root := t.TempDir()
	path, err := projectstore.DBPath(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("not a sqlite database"), 0600); err != nil {
		t.Fatal(err)
	}
	w := NewWorkspace(root, "model", "tester", setting.Settings{}, nopLogger{})
	t.Cleanup(w.Close)
	issues := w.TakeStartupIssues()
	if w.AgentMgr == nil || w.Documents == nil || len(issues) == 0 {
		t.Fatal("storage failure did not produce a usable shell with repair context")
	}
	if issues[0].Title != "Could not open the saved workspace data" || issues[0].Detail == "" || issues[0].Target != "" {
		t.Fatal("storage failure has no meaningful recovery context")
	}
	if len(w.TakeStartupIssues()) != 0 {
		t.Fatal("startup issue replayed")
	}
}

func TestLauncherMissingTransportDoesNotCreateInvisibleSession(t *testing.T) {
	setTestHome(t)
	w := NewWorkspace(t.TempDir(), "model", "tester", setting.Settings{}, nopLogger{})
	t.Cleanup(w.Close)
	w.SetBackendConfig(workspaceToolRootConfig(), t.TempDir())
	result := w.NewAgentSession()
	if !strings.Contains(result.Error, "transport") || len(w.Sessions) != 0 {
		t.Fatal("failed transport created a hidden session")
	}
	files, err := filepath.Glob(filepath.Join(w.WorkspaceDir, "sessions", "*.db"))
	if err != nil || len(files) != 0 {
		t.Fatal("transport failure wrote session data")
	}
}

func TestLauncherRegistrationFailureCleansFailedSession(t *testing.T) {
	setTestHome(t)
	w := NewWorkspace(t.TempDir(), "model", "tester", setting.Settings{}, nopLogger{})
	t.Cleanup(w.Close)
	w.SetBackendConfig(workspaceToolRootConfig(), t.TempDir())
	w.SetEventSender(&historyE2ESender{events: make(chan historyE2EEvent, 1024)})
	_, err := w.WorkspaceDB.DB.Exec(`CREATE TRIGGER reject_test_agent BEFORE INSERT ON collaboration_agents BEGIN SELECT RAISE(ABORT,'registration blocked'); END;`)
	if err != nil {
		t.Fatal(err)
	}
	result := w.NewAgentSession()
	if !strings.Contains(result.Error, "registration blocked") {
		t.Fatalf("did not reproduce real agent-registration failure: %+v", result)
	}
	if len(w.Sessions) != 0 || len(w.SessionsByID) != 0 {
		t.Fatal("startup failure retained an invisible backend")
	}
	if agents, err := w.Collaboration.ListAgents(t.Context(), collaboration.AgentQuery{}); err != nil || len(agents) != 0 {
		t.Fatal("failed registration retained live agent ownership")
	}
}

func TestStartupStorageIssuesNameTheUnavailableWork(t *testing.T) {
	dir := t.TempDir()
	w := &Workspace{
		WorkspaceDir:    dir,
		workspaceDBErr:  &fs.PathError{Op: "open", Path: dir, Err: fs.ErrPermission},
		localHistoryErr: errors.New("unavailable history fixture"),
	}
	w.queuePersistenceStartupIssues()
	issues := w.TakeStartupIssues()
	if len(issues) != 2 || len(w.TakeStartupIssues()) != 0 {
		t.Fatalf("want two startup issues transferred once: %+v", issues)
	}
	if issues[0].Target != "" || !strings.Contains(issues[0].Summary, "Saved sessions and settings are unavailable") ||
		!strings.Contains(issues[0].Guidance, "does not have permission") || issues[0].Path != dir {
		t.Fatalf("workspace issue did not name the real restriction: %+v", issues[0])
	}
	if issues[1].Target != "" || issues[1].Guidance != "" || issues[1].Detail != "unavailable history fixture" ||
		!strings.Contains(issues[1].Summary, "cannot record file changes") {
		t.Fatalf("history issue guessed a cause or offered an unrelated action: %+v", issues[1])
	}
}
