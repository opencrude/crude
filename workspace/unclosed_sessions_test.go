package workspace

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"crude/agent/provider"
	"crude/agent/sessiondb"
	"crude/types/setting"
	"crude/workspace/projectstore"
)

// A power cut or a crash stops the core before it closes its sessions. The
// registry then still said that they had no prompts, so Previous agents left
// the agents out, although every message was on disk.
func TestAgentsOfAStoppedCoreStayListed(t *testing.T) {
	setTestHome(t)
	project := t.TempDir()
	db, err := OpenWorkspaceDB(project)
	if err != nil {
		t.Fatal(err)
	}
	dir, err := projectstore.Dir(project)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "sessions"), 0o700); err != nil {
		t.Fatal(err)
	}
	register := func(id string) {
		t.Helper()
		if err := db.RegisterSession(id, project, "project", "model", "provider"); err != nil {
			t.Fatal(err)
		}
	}
	session := func(id string) *sql.DB {
		t.Helper()
		register(id)
		store, err := sessiondb.OpenAndMigrate(filepath.Join(dir, "sessions", id+".db"))
		if err != nil {
			t.Fatal(err)
		}
		if err := sessiondb.Create(store, sessiondb.SessionMeta{ID: id, ProjectPath: project, Model: "model", Provider: "provider", CreatedAt: 1000}); err != nil {
			t.Fatal(err)
		}
		return store
	}
	prompts := func(store *sql.DB, id string, count int) {
		t.Helper()
		var messages []provider.ChatMessage
		var turns []int
		for turn := range count {
			messages = append(messages, provider.ChatMessage{Role: "user", Content: provider.TextContent("prompt")})
			turns = append(turns, turn+1)
		}
		if _, err := sessiondb.ReplaceMessages(store, id, messages, turns); err != nil {
			t.Fatal(err)
		}
		if err := sessiondb.UpdateFirstPrompt(store, id, "first prompt of "+id); err != nil {
			t.Fatal(err)
		}
	}
	stopped := session("stopped")
	prompts(stopped, "stopped", 2)
	// This one closed normally once. The core stopped after it was reopened.
	reopened := session("reopened")
	prompts(reopened, "reopened", 1)
	if err := db.SyncSessionMeta(project, "reopened"); err != nil {
		t.Fatal(err)
	}
	if err := db.CloseSession("reopened"); err != nil {
		t.Fatal(err)
	}
	register("reopened")
	prompts(reopened, "reopened", 3)
	private := session("private")
	prompts(private, "private", 1)
	if err := db.SetSetting(incognitoPrefix+"private", "private"); err != nil {
		t.Fatal(err)
	}
	register("without-file")
	for _, store := range []*sql.DB{stopped, reopened, private, db.DB, db.reader} {
		if err := store.Close(); err != nil {
			t.Fatal(err)
		}
	}

	w := NewWorkspace(project, "model", "tester", setting.Settings{}, testLogger{})
	t.Cleanup(w.Close)
	metas, err := w.SessionRegistryReader()(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]sessiondb.SessionMeta{}
	for _, meta := range metas {
		got[meta.ID] = meta
	}
	for id, turns := range map[string]int{"stopped": 2, "reopened": 3} {
		if meta := got[id]; meta.TurnCount != turns || meta.FirstPrompt.String != "first prompt of "+id || meta.ClosedAt.Int64 == 0 {
			t.Errorf("%s: %d prompts, first %q, closed at %d; want %d prompts of a closed session", id, meta.TurnCount, meta.FirstPrompt.String, meta.ClosedAt.Int64, turns)
		}
	}
	// A private session's prompt never reaches the workspace registry.
	var prompt sql.NullString
	if err := w.WorkspaceDB.DB.QueryRow(`SELECT first_prompt FROM workspace_sessions WHERE session_id='private'`).Scan(&prompt); err != nil || prompt.String != "" {
		t.Errorf("the registry holds the private prompt %q (%v)", prompt.String, err)
	}
}
