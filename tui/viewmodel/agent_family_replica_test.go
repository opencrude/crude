package viewmodel

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"crude/agent/sessiondb"
	"crude/workspace"
	"crude/workspace/projectstore"
)

func TestColdAgentFamilyReachesAlreadyConnectedShells(t *testing.T) {
	const rootSession = "saved-family"
	children := []string{"saved-critic", "saved-reviewer"}
	root := t.TempDir()
	runtime := remoteJourneyRuntime(t, "http://127.0.0.1:1", func(ws *workspace.Workspace) {
		if err := ws.WorkspaceDB.RegisterSession(rootSession, root, "Test project", "test-model", "openai"); err != nil {
			t.Error(err)
		}
	})
	path, err := projectstore.SessionDBPath(root, rootSession)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sessiondb.OpenAndMigrate(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := sessiondb.Create(db, sessiondb.SessionMeta{
		ID: rootSession, ProjectPath: root, ProjectName: "Test project", Provider: "openai",
		AccountID: "test", Model: "test-model", CreatedAt: time.Now().UnixNano(), TurnCount: 1,
		FirstPrompt: sql.NullString{String: "Saved task", Valid: true},
	}); err != nil {
		t.Fatal(err)
	}
	for _, id := range children {
		if err := sessiondb.InsertSubAgentResult(db, sessiondb.SubAgentResultRow{
			ParentSessionID: rootSession, ChildSessionID: id, AgentID: id, AgentName: id,
			AgentCategory: "crafter", Status: "completed", SummaryGist: "Retained child result",
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	first := newRemoteJourneyShell(t, runtime, root)
	second := newRemoteJourneyShell(t, runtime, root)
	runAppCommand(t, first.app, first.app.launcherResumeSession(rootSession, nil))
	rootID := ""
	complete := func(app *App) bool {
		if opened := app.ws.SessionsByID()[rootSession]; opened != nil {
			rootID = opened.AgentID
		}
		for _, id := range children {
			node := app.ws.AgentMgr().Node(id)
			if node == nil || node.Parent == nil || node.Parent.ID != rootID || !node.IsCompleted() {
				return false
			}
		}
		return true
	}
	remoteJourneyUntil(t, []remoteJourneyShell{first, second}, func() bool {
		return complete(first.app) && complete(second.app)
	})
	late := newRemoteJourneyShell(t, runtime, root)
	remoteJourneyUntil(t, []remoteJourneyShell{late}, func() bool { return complete(late.app) })

	for _, shell := range []remoteJourneyShell{first, second, late} {
		row := findSidebarAgent(t, shell.app, rootID)
		if !row.Foldable || !row.Folded {
			t.Fatalf("a quiet restored family is not disclosed consistently: %+v", row)
		}
		shell.app.toggleAgentFold(row.ID)
		for _, id := range children {
			findSidebarAgent(t, shell.app, id)
		}
	}
}
