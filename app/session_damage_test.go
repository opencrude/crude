package app

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"crude/agent/provider"
	"crude/agent/session"
	"crude/agent/sessiondb"
	"crude/app/internal/dataupdate"
	"crude/core"
	"crude/core/coreclient"
	"crude/core/coreprotocol"
	"crude/core/shellport/remote"
	"crude/types/usertext"
)

func TestDamagedSessionIsolatedAtStartup(t *testing.T) {
	home := coreTestHome(t)
	root := t.TempDir()
	agents := session.DefaultAgentsConfig()
	profile := agents.Profiles[agents.ActiveProfile]
	profile.Categories["default"] = session.CategoryConfig{AccountID: "fixture", Model: "test-model"}
	agents.Profiles[agents.ActiveProfile] = profile
	account := provider.Account{ID: "fixture", Label: "Fixture", ProviderID: "openai", Connection: provider.Template{
		Name: "Fixture", ProviderURL: "http://127.0.0.1:1/v1", APIStandard: "openai", AuthType: provider.AuthNone,
	}}
	if err := SaveFileConfig(FileConfig{Agents: &agents, Accounts: map[string]provider.Account{"fixture": account}}); err != nil {
		t.Fatal(err)
	}
	createCLISessionFixture(t, root, "healthy", 1, true)
	bad := createCLISessionFixture(t, root, "broken", 2, true)
	parent := createCLISessionFixture(t, root, "parent", 3, true)
	child := filepath.Join(filepath.Dir(parent), "parent", "subagents", "child.db")
	if err := os.MkdirAll(filepath.Dir(child), 0700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{bad, child} {
		source := path
		if path == child {
			source = parent
		}
		b, err := os.ReadFile(source)
		if err != nil {
			t.Fatal(err)
		}
		b = b[:len(b)/2]
		if err := os.WriteFile(path, b, 0600); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, b) {
				t.Errorf("damaged database changed: %s: %v", path, err)
			}
		})
	}
	// Exercise the same admission check first so a regression does not leave a
	// detached core waiting for the user to close its update page.
	r := &dataupdate.Runner{DataDir: DataDir(home), Stores: dataStores(), Progress: core.NewDataUpdateServer("test"), Log: (&recordedLog{}).log}
	if _, err := r.Run(t.Context()); err != nil {
		t.Fatalf("one damaged session stopped startup: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	c, err := ConnectCore(ctx, home, "isolated")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var a coreprotocol.AttachResult
	if err := c.Call(ctx, "", coreprotocol.Attach, &coreprotocol.AttachRequest{Root: root, Entry: coreprotocol.EntryIntent{Explicit: true}}, &a); err != nil {
		t.Fatal(err)
	}
	var list coreprotocol.SessionRegistry
	if err := c.Call(ctx, a.WorkspaceID, coreprotocol.ListSessions, &coreprotocol.Empty{}, &list); err != nil {
		t.Fatal(err)
	}
	if len(list) != 3 {
		t.Fatalf("registry dropped a session: %+v", list)
	}
	port, err := remote.Attach(ctx, remote.Options{Root: root, Entry: coreprotocol.EntryIntent{Explicit: true}, Dial: func(ctx context.Context, id string) (*coreclient.Client, error) { return ConnectCore(ctx, home, id) }})
	if err != nil {
		t.Fatal(err)
	}
	defer port.Close()
	for _, m := range list {
		if m.Damaged != (m.ID != "healthy") {
			t.Errorf("wrong damage flag for %s", m.ID)
		}
		result := port.OpenAgentSession(m.ID)
		if m.ID == "healthy" {
			if result.Error != "" || result.SessionID != m.ID {
				t.Fatalf("healthy session did not resume: %+v", result)
			}
			continue
		}
		if !result.Damaged || result.Missing || !strings.Contains(result.Error, "damaged") {
			t.Errorf("opening %s: %+v", m.ID, result)
		}
		if _, err := port.PreviewSessionClear(ctx, m.ID); !strings.Contains(usertext.Reason(err), "damaged") {
			t.Errorf("clear %s: %v", m.ID, err)
		}
		if err := port.RenameAgent(ctx, coreprotocol.AgentRenameRequest{SessionID: m.ID, Name: "New name"}); !strings.Contains(usertext.Reason(err), "damaged") {
			t.Errorf("rename %s: %v", m.ID, err)
		}
	}
}

func TestDamagedWorkspaceStillBlocksStartup(t *testing.T) {
	data := DataDir(startupOwnerHome(t))
	dir := filepath.Join(data, "workspaces", "ws")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "workspace.db")
	db, err := sessiondb.OpenAndMigrate(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := sessiondb.Close(db); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, 300); err != nil {
		t.Fatal(err)
	}
	r := &dataupdate.Runner{DataDir: data, Stores: dataStores(), Progress: core.NewDataUpdateServer("test"), Log: (&recordedLog{}).log}
	status, err := r.Run(t.Context())
	if err == nil || status.Phase != coreprotocol.DataUpdateBlocked || len(status.Problems) != 1 || !strings.HasSuffix(status.Problems[0].Path, "workspace.db") {
		t.Fatalf("damaged workspace not blocked: %v %v", status, err)
	}
}

func TestDamagedChildPreventsParentMigration(t *testing.T) {
	data := DataDir(startupOwnerHome(t))
	dir := filepath.Join(data, "workspaces", "ws", "sessions")
	parent := filepath.Join(dir, "parent.db")
	child := filepath.Join(dir, "parent", "subagents", "empty.db")
	if err := os.MkdirAll(filepath.Dir(child), 0700); err != nil {
		t.Fatal(err)
	}
	writeDatabase(t, parent, fixtureSQL(t, filepath.Join("..", "agent", "sessiondb", "testdata", "format-1.sql")))
	if err := os.WriteFile(child, nil, 0600); err != nil {
		t.Fatal(err)
	}
	r := &dataupdate.Runner{DataDir: data, Stores: dataStores(), Progress: core.NewDataUpdateServer("test"), Log: (&recordedLog{}).log}
	if _, err := r.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !r.Damage.Contains(parent) || databaseVersion(t, parent) != 0 {
		t.Fatal("migrated the parent of an empty child")
	}
	if info, err := os.Stat(child); err != nil || info.Size() != 0 {
		t.Fatal("empty child was replaced")
	}
	// An unrecognized layout is not evidence of physical damage, even in a family that is already isolated.
	writeDatabase(t, filepath.Join(filepath.Dir(child), "unknown.db"), `CREATE TABLE unexpected(id)`)
	if status, err := r.Run(t.Context()); err == nil || status.Phase != coreprotocol.DataUpdateBlocked {
		t.Fatalf("unknown schema was ignored: %v %v", status.Phase, err)
	}
}
