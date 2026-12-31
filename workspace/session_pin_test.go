package workspace

import (
	"path/filepath"
	"testing"
)

func TestSessionPinSurvivesRestartAndLeavesWithRegistration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "workspace.db")
	open := func() *Workspace {
		db, err := openWorkspaceDBAt(path)
		if err != nil {
			t.Fatal(err)
		}
		return &Workspace{WorkspaceDB: db}
	}
	w := open()
	defer func() { _ = w.WorkspaceDB.Close() }()
	register := func(id string) {
		t.Helper()
		if err := w.WorkspaceDB.RegisterSession(id, "", "", "", ""); err != nil {
			t.Fatal(err)
		}
	}
	pin := func(id string, on bool) error {
		write, err := w.PrepareSessionPin(id, on)
		if err != nil {
			return err
		}
		return write(t.Context())
	}
	want := func(on bool) {
		t.Helper()
		rows, err := w.SessionRegistryReader()(t.Context())
		if err != nil || len(rows) != 1 || rows[0].ID != "saved" || rows[0].Pinned != on {
			t.Fatalf("want pin %t, got %+v: %v", on, rows, err)
		}
	}
	for _, id := range []string{"saved", "private", "errand"} {
		register(id)
	}
	for k, v := range map[string]string{incognitoPrefix + "private": "private", workspaceErrandSessionKey: "errand"} {
		if err := w.WorkspaceDB.SetSetting(k, v); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"private", "errand", "missing", ""} {
		if err := pin(id, true); err == nil {
			t.Fatalf("pinned %q", id)
		}
	}
	want(false)
	for _, on := range []bool{true, true, false, true} {
		if err := pin("saved", on); err != nil {
			t.Fatal(err)
		}
		want(on)
	}
	if err := w.WorkspaceDB.Close(); err != nil {
		t.Fatal(err)
	}
	w = open()
	register("saved")
	want(true)
	if err := w.WorkspaceDB.ForgetSession("saved"); err != nil {
		t.Fatal(err)
	}
	if err := pin("saved", true); err == nil {
		t.Fatal("recreated deleted session")
	}
	register("saved")
	want(false)
}
