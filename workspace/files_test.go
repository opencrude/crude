package workspace

import (
	"os"
	"path/filepath"
	"testing"

	"crude/workspace/eventbus"
	"crude/workspace/fileops"
)

// The workspace forwards file commands to its file service and returns the
// result to the caller without echoing it through the event bus.

func TestWorkspaceCreateFile(t *testing.T) {
	dir := t.TempDir()
	ws := testWorkspace(t, dir)
	bus := eventbus.New()
	ws.SetEventBus(bus)

	path := filepath.Join(dir, "ws-file.txt")
	msg := ws.CreateFile(path)
	if !msg.Succeeded() {
		t.Fatalf("Workspace.CreateFile failed: %v", msg.Err)
	}

	// Verify file exists.
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("file does not exist: %v", err)
	}
}

func TestWorkspaceCreateFolder(t *testing.T) {
	dir := t.TempDir()
	ws := testWorkspace(t, dir)
	bus := eventbus.New()
	ws.SetEventBus(bus)

	path := filepath.Join(dir, "ws-folder")
	msg := ws.CreateFolder(path)
	if !msg.Succeeded() {
		t.Fatalf("Workspace.CreateFolder failed: %v", msg.Err)
	}

	// Verify folder exists.
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("folder does not exist: %v", err)
	}
	if !info.IsDir() {
		t.Fatal("created path is not a directory")
	}
}

func TestWorkspaceRenamePath(t *testing.T) {
	dir := t.TempDir()
	ws := testWorkspace(t, dir)
	bus := eventbus.New()
	ws.SetEventBus(bus)

	oldPath := filepath.Join(dir, "old.txt")
	newPath := filepath.Join(dir, "new.txt")
	if err := os.WriteFile(oldPath, []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}

	msg := ws.RenamePath(oldPath, newPath)
	if !msg.Succeeded() {
		t.Fatalf("Workspace.RenamePath failed: %v", msg.Err)
	}

	// Verify rename.
	if _, err := os.Stat(oldPath); !os.IsNotExist(err) {
		t.Fatal("old path still exists")
	}
	if _, err := os.Stat(newPath); err != nil {
		t.Fatalf("new path does not exist: %v", err)
	}
}

func TestWorkspaceDeletePath(t *testing.T) {
	dir := t.TempDir()
	ws := testWorkspace(t, dir)
	bus := eventbus.New()
	ws.SetEventBus(bus)

	path := filepath.Join(dir, "delete.txt")
	if err := os.WriteFile(path, []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}

	msg := ws.DeletePath(path)
	if !msg.Succeeded() {
		t.Fatalf("Workspace.DeletePath failed: %v", msg.Err)
	}

	// Verify deletion.
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("file still exists after deletion")
	}
}

func TestWorkspaceApplyWorkspaceEdit(t *testing.T) {
	dir := t.TempDir()
	ws := testWorkspace(t, dir)
	bus := eventbus.New()
	ws.SetEventBus(bus)

	path := filepath.Join(dir, "edit.txt")
	if err := os.WriteFile(path, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}

	edits := []fileops.Edit{
		{Path: path, OldContent: "old", NewContent: "new"},
	}
	msg := ws.ApplyWorkspaceEdit(edits)
	if !msg.Succeeded() {
		t.Fatalf("Workspace.ApplyWorkspaceEdit failed: %v", msg.Err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "new" {
		t.Fatalf("content mismatch: got %q", string(data))
	}
}

func TestWorkspaceFileOpsReturnsResultWithoutEventBusEcho(t *testing.T) {
	dir := t.TempDir()
	ws := testWorkspace(t, dir)
	bus := eventbus.New()
	ws.SetEventBus(bus)

	path := filepath.Join(dir, "event-test.txt")
	msg := ws.CreateFile(path)
	if !msg.Succeeded() {
		t.Fatalf("CreateFile failed: %v", msg.Err)
	}

	if events := bus.RecentEvents(1); len(events) != 0 {
		t.Fatalf("workspace echoed a returned file result through the event bus: %v", events)
	}
}

func testWorkspace(t *testing.T, dir string) *Workspace {
	t.Helper()
	ws := &Workspace{
		RootPath: dir,
		FileOps:  fileops.New(dir, testLogger{}),
		Logger:   testLogger{},
	}
	return ws
}
