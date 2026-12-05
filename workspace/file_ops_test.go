package workspace

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"crude/workspace/fileio"
)

func TestFileOpsFailFastWhileMutationLeaseIsOwned(t *testing.T) {
	dir := t.TempDir()
	svc := NewFileOpsService(dir, NewEventBus(), testLogger{})
	unlock := fileio.LockTreeMutation()
	defer unlock()
	result := svc.CreateFile(filepath.Join(dir, "blocked.txt"))
	if result.Err == nil || !strings.Contains(result.Err.Error(), "mutation is in progress") {
		t.Fatalf("error=%v", result.Err)
	}
}

// ── FileOpsService tests ──

func TestFileOpsService_CreateFile(t *testing.T) {
	dir := t.TempDir()
	bus := NewEventBus()
	svc := NewFileOpsService(dir, bus, testLogger{})

	// Create a file.
	path := filepath.Join(dir, "new.txt")
	msg := svc.CreateFile(path)
	if !msg.Succeeded() {
		t.Fatalf("CreateFile failed: %v", msg.Err)
	}
	if msg.Op != FileOpCreate {
		t.Fatalf("expected FileOpCreate, got %v", msg.Op)
	}

	// Verify file exists.
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("file does not exist after CreateFile: %v", err)
	}
}

func TestFileOpsService_CreateFile_AlreadyExists(t *testing.T) {
	dir := t.TempDir()
	bus := NewEventBus()
	svc := NewFileOpsService(dir, bus, testLogger{})

	// Create a file first.
	path := filepath.Join(dir, "existing.txt")
	if err := os.WriteFile(path, []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Try to create again.
	msg := svc.CreateFile(path)
	if msg.Succeeded() {
		t.Fatal("expected failure for already-existing file")
	}
	if msg.Detail != "already exists" {
		t.Fatalf("expected detail 'already exists', got %q", msg.Detail)
	}
}

func TestFileOpsService_CreateFile_OutsideRoot(t *testing.T) {
	dir := t.TempDir()
	bus := NewEventBus()
	svc := NewFileOpsService(dir, bus, testLogger{})

	// Try to create a file outside workspace root.
	msg := svc.CreateFile("/tmp/outside-workspace.txt")
	if msg.Succeeded() {
		t.Fatal("expected failure for path outside workspace root")
	}
}

func TestFileOpsService_CreateFile_RelativePath(t *testing.T) {
	dir := t.TempDir()
	bus := NewEventBus()
	svc := NewFileOpsService(dir, bus, testLogger{})

	// Try to create with relative path.
	msg := svc.CreateFile("relative/path.txt")
	if msg.Succeeded() {
		t.Fatal("expected failure for relative path")
	}
}

func TestFileOpsService_CreateFile_EmptyPath(t *testing.T) {
	dir := t.TempDir()
	bus := NewEventBus()
	svc := NewFileOpsService(dir, bus, testLogger{})

	msg := svc.CreateFile("")
	if msg.Succeeded() {
		t.Fatal("expected failure for empty path")
	}
}

func TestFileOpsService_ReturnsResultsWithoutPublishing(t *testing.T) {
	tests := []struct {
		name        string
		wantSuccess bool
		run         func(t *testing.T, svc *FileOpsService, dir string) FileOperationResultMsg
	}{
		{
			name:        "create file",
			wantSuccess: true,
			run: func(t *testing.T, svc *FileOpsService, dir string) FileOperationResultMsg {
				return svc.CreateFile(filepath.Join(dir, "created.txt"))
			},
		},
		{
			name:        "create folder",
			wantSuccess: true,
			run: func(t *testing.T, svc *FileOpsService, dir string) FileOperationResultMsg {
				return svc.CreateFolder(filepath.Join(dir, "created"))
			},
		},
		{
			name:        "rename",
			wantSuccess: true,
			run: func(t *testing.T, svc *FileOpsService, dir string) FileOperationResultMsg {
				t.Helper()
				oldPath := filepath.Join(dir, "old.txt")
				if err := os.WriteFile(oldPath, []byte("old"), 0o644); err != nil {
					t.Fatal(err)
				}
				return svc.RenamePath(oldPath, filepath.Join(dir, "new.txt"))
			},
		},
		{
			name:        "delete",
			wantSuccess: true,
			run: func(t *testing.T, svc *FileOpsService, dir string) FileOperationResultMsg {
				t.Helper()
				path := filepath.Join(dir, "delete.txt")
				if err := os.WriteFile(path, []byte("delete"), 0o644); err != nil {
					t.Fatal(err)
				}
				return svc.DeletePath(path)
			},
		},
		{
			name:        "workspace edit",
			wantSuccess: true,
			run: func(t *testing.T, svc *FileOpsService, dir string) FileOperationResultMsg {
				t.Helper()
				path := filepath.Join(dir, "edit.txt")
				if err := os.WriteFile(path, []byte("old"), 0o644); err != nil {
					t.Fatal(err)
				}
				return svc.ApplyWorkspaceEdit([]FileEdit{{
					Path:       path,
					OldContent: "old",
					NewContent: "new",
				}})
			},
		},
		{
			name:        "validation failure",
			wantSuccess: false,
			run: func(t *testing.T, svc *FileOpsService, _ string) FileOperationResultMsg {
				return svc.CreateFile("relative.txt")
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			bus := NewEventBus()
			svc := NewFileOpsService(dir, bus, testLogger{})

			msg := tc.run(t, svc, dir)
			if msg.Succeeded() != tc.wantSuccess {
				t.Fatalf("Succeeded()=%v, want %v (error=%v)", msg.Succeeded(), tc.wantSuccess, msg.Err)
			}
			if events := bus.RecentEvents(1); len(events) != 0 {
				t.Fatalf("file operation echoed a returned result through EventBus: %v", events)
			}
		})
	}
}

func TestFileOpsService_CreateFolder(t *testing.T) {
	dir := t.TempDir()
	bus := NewEventBus()
	svc := NewFileOpsService(dir, bus, testLogger{})

	// Create a folder.
	path := filepath.Join(dir, "subdir")
	msg := svc.CreateFolder(path)
	if !msg.Succeeded() {
		t.Fatalf("CreateFolder failed: %v", msg.Err)
	}
	if msg.Op != FileOpCreateFolder {
		t.Fatalf("expected FileOpCreateFolder, got %v", msg.Op)
	}
	if !msg.IsDir {
		t.Fatal("expected IsDir=true for folder creation")
	}

	// Verify folder exists.
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("folder does not exist after CreateFolder: %v", err)
	}
	if !info.IsDir() {
		t.Fatal("created path is not a directory")
	}
}

func TestFileOpsService_CreateFolder_Nested(t *testing.T) {
	dir := t.TempDir()
	bus := NewEventBus()
	svc := NewFileOpsService(dir, bus, testLogger{})

	// Create nested folders.
	path := filepath.Join(dir, "a", "b", "c")
	msg := svc.CreateFolder(path)
	if !msg.Succeeded() {
		t.Fatalf("CreateFolder nested failed: %v", msg.Err)
	}

	// Verify nested folder exists.
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("nested folder does not exist: %v", err)
	}
}

func TestFileOpsService_CreateFolder_AlreadyExists(t *testing.T) {
	dir := t.TempDir()
	bus := NewEventBus()
	svc := NewFileOpsService(dir, bus, testLogger{})

	path := filepath.Join(dir, "existing")
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}

	msg := svc.CreateFolder(path)
	if msg.Succeeded() {
		t.Fatal("expected failure for already-existing folder")
	}
}

func TestFileOpsService_RenamePath(t *testing.T) {
	dir := t.TempDir()
	bus := NewEventBus()
	svc := NewFileOpsService(dir, bus, testLogger{})

	// Create a file to rename.
	oldPath := filepath.Join(dir, "old.txt")
	if err := os.WriteFile(oldPath, []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}

	newPath := filepath.Join(dir, "new.txt")
	msg := svc.RenamePath(oldPath, newPath)
	if !msg.Succeeded() {
		t.Fatalf("RenamePath failed: %v", msg.Err)
	}
	if msg.Op != FileOpRename {
		t.Fatalf("expected FileOpRename, got %v", msg.Op)
	}
	if msg.OldPath != oldPath {
		t.Fatalf("OldPath mismatch: got %q", msg.OldPath)
	}
	if msg.NewPath != newPath {
		t.Fatalf("NewPath mismatch: got %q", msg.NewPath)
	}

	// Verify old path no longer exists.
	if _, err := os.Stat(oldPath); !os.IsNotExist(err) {
		t.Fatal("old path still exists after rename")
	}
	// Verify new path exists.
	if _, err := os.Stat(newPath); err != nil {
		t.Fatalf("new path does not exist after rename: %v", err)
	}
}

func TestFileOpsService_RenamePath_SourceNotFound(t *testing.T) {
	dir := t.TempDir()
	bus := NewEventBus()
	svc := NewFileOpsService(dir, bus, testLogger{})

	msg := svc.RenamePath(filepath.Join(dir, "nonexistent"), filepath.Join(dir, "new"))
	if msg.Succeeded() {
		t.Fatal("expected failure for nonexistent source")
	}
}

func TestFileOpsService_RenamePath_TargetExists(t *testing.T) {
	dir := t.TempDir()
	bus := NewEventBus()
	svc := NewFileOpsService(dir, bus, testLogger{})

	oldPath := filepath.Join(dir, "old.txt")
	newPath := filepath.Join(dir, "new.txt")
	if err := os.WriteFile(oldPath, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newPath, []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}

	msg := svc.RenamePath(oldPath, newPath)
	if msg.Succeeded() {
		t.Fatal("expected failure when target already exists")
	}
}

func TestFileOpsService_RenamePath_Directory(t *testing.T) {
	dir := t.TempDir()
	bus := NewEventBus()
	svc := NewFileOpsService(dir, bus, testLogger{})

	oldDir := filepath.Join(dir, "olddir")
	newDir := filepath.Join(dir, "newdir")
	if err := os.Mkdir(oldDir, 0o755); err != nil {
		t.Fatal(err)
	}

	msg := svc.RenamePath(oldDir, newDir)
	if !msg.Succeeded() {
		t.Fatalf("RenamePath for directory failed: %v", msg.Err)
	}
	if !msg.IsDir {
		t.Fatal("expected IsDir=true for directory rename")
	}
}

func TestFileOpsService_DeletePath_File(t *testing.T) {
	dir := t.TempDir()
	bus := NewEventBus()
	svc := NewFileOpsService(dir, bus, testLogger{})

	path := filepath.Join(dir, "delete-me.txt")
	if err := os.WriteFile(path, []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}

	msg := svc.DeletePath(path)
	if !msg.Succeeded() {
		t.Fatalf("DeletePath failed: %v", msg.Err)
	}
	if msg.Op != FileOpDelete {
		t.Fatalf("expected FileOpDelete, got %v", msg.Op)
	}
	if msg.IsDir {
		t.Fatal("expected IsDir=false for file deletion")
	}

	// Verify file no longer exists.
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("file still exists after deletion")
	}
}

func TestFileOpsService_DeletePath_Directory(t *testing.T) {
	dir := t.TempDir()
	bus := NewEventBus()
	svc := NewFileOpsService(dir, bus, testLogger{})

	// Create a directory with files.
	dirPath := filepath.Join(dir, "delete-dir")
	if err := os.Mkdir(dirPath, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirPath, "file.txt"), []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}

	msg := svc.DeletePath(dirPath)
	if !msg.Succeeded() {
		t.Fatalf("DeletePath for directory failed: %v", msg.Err)
	}
	if !msg.IsDir {
		t.Fatal("expected IsDir=true for directory deletion")
	}

	// Verify directory no longer exists.
	if _, err := os.Stat(dirPath); !os.IsNotExist(err) {
		t.Fatal("directory still exists after deletion")
	}
}

func TestFileOpsService_DeletePath_NotFound(t *testing.T) {
	dir := t.TempDir()
	bus := NewEventBus()
	svc := NewFileOpsService(dir, bus, testLogger{})

	msg := svc.DeletePath(filepath.Join(dir, "nonexistent"))
	if msg.Succeeded() {
		t.Fatal("expected failure for nonexistent path")
	}
}

func TestFileOpsService_ApplyWorkspaceEdit(t *testing.T) {
	dir := t.TempDir()
	bus := NewEventBus()
	svc := NewFileOpsService(dir, bus, testLogger{})

	// Create a file to edit.
	path := filepath.Join(dir, "edit.txt")
	if err := os.WriteFile(path, []byte("old content"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Apply edit.
	edits := []FileEdit{
		{Path: path, OldContent: "old content", NewContent: "new content"},
	}
	msg := svc.ApplyWorkspaceEdit(edits)
	if !msg.Succeeded() {
		t.Fatalf("ApplyWorkspaceEdit failed: %v", msg.Err)
	}
	if msg.Op != FileOpApplyEdit {
		t.Fatalf("expected FileOpApplyEdit, got %v", msg.Op)
	}

	// Verify content was updated.
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "new content" {
		t.Fatalf("content mismatch: got %q", string(data))
	}
}

func TestFileOpsService_ApplyWorkspaceEdit_ContentMismatch(t *testing.T) {
	dir := t.TempDir()
	bus := NewEventBus()
	svc := NewFileOpsService(dir, bus, testLogger{})

	path := filepath.Join(dir, "mismatch.txt")
	if err := os.WriteFile(path, []byte("actual content"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Apply edit with wrong old content.
	edits := []FileEdit{
		{Path: path, OldContent: "expected content", NewContent: "new content"},
	}
	msg := svc.ApplyWorkspaceEdit(edits)
	if msg.Succeeded() {
		t.Fatal("expected failure for content mismatch")
	}
	if msg.Err == nil || !strings.Contains(msg.Err.Error(), "content mismatch") {
		t.Fatalf("expected 'content mismatch' error, got: %v", msg.Err)
	}
}

func TestFileOpsService_ApplyWorkspaceEdit_MultipleFiles(t *testing.T) {
	dir := t.TempDir()
	bus := NewEventBus()
	svc := NewFileOpsService(dir, bus, testLogger{})

	// Create multiple files.
	for _, name := range []string{"a.txt", "b.txt", "c.txt"} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("old"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Apply edits to all files.
	edits := []FileEdit{
		{Path: filepath.Join(dir, "a.txt"), OldContent: "old", NewContent: "new-a"},
		{Path: filepath.Join(dir, "b.txt"), OldContent: "old", NewContent: "new-b"},
		{Path: filepath.Join(dir, "c.txt"), OldContent: "old", NewContent: "new-c"},
	}
	msg := svc.ApplyWorkspaceEdit(edits)
	if !msg.Succeeded() {
		t.Fatalf("ApplyWorkspaceEdit failed: %v", msg.Err)
	}

	// Verify all files were updated.
	for _, tc := range []struct {
		name    string
		content string
	}{
		{"a.txt", "new-a"},
		{"b.txt", "new-b"},
		{"c.txt", "new-c"},
	} {
		data, err := os.ReadFile(filepath.Join(dir, tc.name))
		if err != nil {
			t.Fatal(err)
		}
		if string(data) != tc.content {
			t.Fatalf("%s: got %q, want %q", tc.name, string(data), tc.content)
		}
	}
}

func TestFileOpsService_ApplyWorkspaceEdit_EmptyEdits(t *testing.T) {
	dir := t.TempDir()
	bus := NewEventBus()
	svc := NewFileOpsService(dir, bus, testLogger{})

	msg := svc.ApplyWorkspaceEdit(nil)
	if msg.Succeeded() {
		t.Fatal("expected failure for empty edits")
	}
}

// ── Workspace integration tests ──

func TestWorkspace_CreateFile(t *testing.T) {
	dir := t.TempDir()
	ws := testWorkspace(t, dir)
	bus := NewEventBus()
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

func TestWorkspace_CreateFolder(t *testing.T) {
	dir := t.TempDir()
	ws := testWorkspace(t, dir)
	bus := NewEventBus()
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

func TestWorkspace_RenamePath(t *testing.T) {
	dir := t.TempDir()
	ws := testWorkspace(t, dir)
	bus := NewEventBus()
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

func TestWorkspace_DeletePath(t *testing.T) {
	dir := t.TempDir()
	ws := testWorkspace(t, dir)
	bus := NewEventBus()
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

func TestWorkspace_ApplyWorkspaceEdit(t *testing.T) {
	dir := t.TempDir()
	ws := testWorkspace(t, dir)
	bus := NewEventBus()
	ws.SetEventBus(bus)

	path := filepath.Join(dir, "edit.txt")
	if err := os.WriteFile(path, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}

	edits := []FileEdit{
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

func TestWorkspace_FileOps_ReturnsResultWithoutEventBusEcho(t *testing.T) {
	dir := t.TempDir()
	ws := testWorkspace(t, dir)
	bus := NewEventBus()
	ws.SetEventBus(bus)

	path := filepath.Join(dir, "event-test.txt")
	msg := ws.CreateFile(path)
	if !msg.Succeeded() {
		t.Fatalf("CreateFile failed: %v", msg.Err)
	}

	if events := bus.RecentEvents(1); len(events) != 0 {
		t.Fatalf("workspace echoed a returned file result through EventBus: %v", events)
	}
}

// ── helpers ──

func testWorkspace(t *testing.T, dir string) *Workspace {
	t.Helper()
	ws := &Workspace{
		RootPath: dir,
		FileOps:  NewFileOpsService(dir, nil, testLogger{}),
		Logger:   testLogger{},
	}
	return ws
}

func TestFileOpsService_ApplyWorkspaceEdit_ValidationIsTransactional(t *testing.T) {
	for _, kind := range []string{"later mismatch", "empty preimage", "duplicate", "outside root", "directory", "symlink", "symlink parent", "oversized"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			svc := NewFileOpsService(dir, nil, nil)
			a, b := filepath.Join(dir, "a"), filepath.Join(dir, "b")
			if err := os.WriteFile(a, []byte("old-a"), 0o751); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(b, []byte("old-b"), 0o640); err != nil {
				t.Fatal(err)
			}
			edits := []FileEdit{{Path: a, OldContent: "old-a", NewContent: "new-a"}, {Path: b, OldContent: "old-b", NewContent: "new-b"}}
			switch kind {
			case "later mismatch":
				edits[1].OldContent = "wrong"
			case "empty preimage":
				edits[1].OldContent = ""
			case "duplicate":
				edits[1] = FileEdit{Path: a, OldContent: "new-a", NewContent: "second"}
			case "outside root":
				edits[1].Path = filepath.Join(t.TempDir(), "outside")
			case "directory":
				edits[1].Path = dir
			case "symlink":
				link := filepath.Join(dir, "link")
				if err := os.Symlink(b, link); err != nil {
					t.Skip(err)
				}
				edits[1].Path = link
			case "symlink parent":
				link := filepath.Join(dir, "link-dir")
				if err := os.Symlink(dir, link); err != nil {
					t.Skip(err)
				}
				edits[1].Path = filepath.Join(link, "b")
			case "oversized":
				f, err := os.OpenFile(b, os.O_WRONLY, 0)
				if err != nil {
					t.Fatal(err)
				}
				err = f.Truncate(maxWorkspaceEditBytes + 1)
				closeErr := f.Close()
				if err != nil {
					t.Fatal(err)
				}
				if closeErr != nil {
					t.Fatal(closeErr)
				}
			}
			msg := svc.ApplyWorkspaceEdit(edits)
			if msg.Succeeded() {
				t.Fatal("unsafe transaction succeeded")
			}
			assertWorkspaceEditFile(t, a, "old-a", 0o751)
			if kind != "oversized" {
				assertWorkspaceEditFile(t, b, "old-b", 0o640)
			}
			matches, err := filepath.Glob(filepath.Join(dir, ".crude-workspace-edit-*"))
			if err != nil || len(matches) != 0 {
				t.Fatalf("staging files remain: %v, %v", matches, err)
			}
		})
	}
}

func TestFileOpsService_ApplyWorkspaceEdit_EmptyFileAndModes(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "empty")
	if err := os.WriteFile(path, nil, 0o751); err != nil {
		t.Fatal(err)
	}
	svc := NewFileOpsService(dir, nil, nil)
	if msg := svc.ApplyWorkspaceEdit([]FileEdit{{Path: path, OldContent: "", NewContent: "filled"}}); !msg.Succeeded() {
		t.Fatal(msg.Err)
	}
	assertWorkspaceEditFile(t, path, "filled", 0o751)
}

func TestFileOpsService_ApplyWorkspaceEdit_CommitFailureRollsBack(t *testing.T) {
	for _, afterCommit := range []bool{false, true} {
		t.Run(fmt.Sprint(afterCommit), func(t *testing.T) {
			dir := t.TempDir()
			svc := NewFileOpsService(dir, nil, nil)
			edits := make([]FileEdit, 3)
			for i := range edits {
				path := filepath.Join(dir, fmt.Sprint(i))
				if err := os.WriteFile(path, []byte("before"), 0o751); err != nil {
					t.Fatal(err)
				}
				edits[i] = FileEdit{Path: path, OldContent: "before", NewContent: "after"}
			}
			calls := 0
			svc.commitWorkspaceEdit = func(to string, publish func() error) error {
				calls++
				failAt := 2
				if afterCommit {
					failAt = 3
				}
				if calls == failAt {
					return fmt.Errorf("injected replacement failure")
				}
				return publish()
			}
			msg := svc.ApplyWorkspaceEdit(edits)
			if msg.Succeeded() {
				t.Fatal("failed transaction reported success")
			}
			for _, edit := range edits {
				assertWorkspaceEditFile(t, edit.Path, "before", 0o751)
			}
			if strings.Contains(msg.Detail, "applied") {
				t.Fatalf("partial success detail: %s", msg.Detail)
			}
		})
	}
}

func TestFileOpsService_ApplyWorkspaceEdit_MutationLease(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a")
	if err := os.WriteFile(path, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	unlock := fileio.LockTreeMutation()
	defer unlock()
	svc := NewFileOpsService(dir, nil, nil)
	if msg := svc.ApplyWorkspaceEdit([]FileEdit{{Path: path, OldContent: "old", NewContent: "new"}}); msg.Succeeded() {
		t.Fatal("edit bypassed mutation lease")
	}
	assertWorkspaceEditFile(t, path, "old", 0o644)
}

func assertWorkspaceEditFile(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != content {
		t.Fatalf("%s: got %q, want %q", path, data, content)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != mode {
		t.Fatalf("%s: mode %v, want %v", path, info.Mode(), mode)
	}
}

func listEntries(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func TestCopyPathCopiesFilesAndFoldersExactly(t *testing.T) {
	dir := t.TempDir()
	svc := NewFileOpsService(dir, NewEventBus(), testLogger{})
	if err := os.MkdirAll(filepath.Join(dir, "src", "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "src", "nested", "run.sh"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "note.txt"), []byte("note"), 0o640); err != nil {
		t.Fatal(err)
	}
	if res := svc.CopyPath(filepath.Join(dir, "src"), filepath.Join(dir, "src copy")); !res.Succeeded() || !res.IsDir {
		t.Fatalf("folder copy: %+v", res)
	}
	data, err := os.ReadFile(filepath.Join(dir, "src copy", "nested", "run.sh"))
	if err != nil || string(data) != "#!/bin/sh\n" {
		t.Fatalf("copied folder content %q err=%v", data, err)
	}
	if info, _ := os.Stat(filepath.Join(dir, "src copy", "nested", "run.sh")); runtime.GOOS != "windows" && info.Mode().Perm()&0o100 == 0 {
		t.Fatalf("copied script lost its execute bit: %v", info.Mode())
	}
	if res := svc.CopyPath(filepath.Join(dir, "note.txt"), filepath.Join(dir, "src", "note.txt")); !res.Succeeded() {
		t.Fatalf("file copy: %+v", res)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "src", "note.txt")); string(data) != "note" {
		t.Fatalf("copied file content %q", data)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "note.txt")); string(data) != "note" {
		t.Fatal("copy changed the source")
	}
	// No staging entries remain.
	for _, name := range append(listEntries(t, dir), listEntries(t, filepath.Join(dir, "src"))...) {
		if strings.Contains(name, ".copy-") {
			t.Fatalf("staging entry left behind: %s", name)
		}
	}
}

func TestCopyPathRefusesUnsafeTargetsAndLeavesNothing(t *testing.T) {
	dir := t.TempDir()
	svc := NewFileOpsService(dir, NewEventBus(), testLogger{})
	if err := os.MkdirAll(filepath.Join(dir, "a"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a", "x"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "b"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if res := svc.CopyPath(filepath.Join(dir, "a", "x"), filepath.Join(dir, "b")); res.Succeeded() {
		t.Fatal("copy overwrote an existing file")
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "b")); string(data) != "keep" {
		t.Fatal("refused copy changed the existing target")
	}
	if res := svc.CopyPath(filepath.Join(dir, "a"), filepath.Join(dir, "a", "inner")); res.Succeeded() {
		t.Fatal("copied a folder into itself")
	}
	if runtime.GOOS != "windows" {
		if err := os.Symlink("x", filepath.Join(dir, "a", "link")); err != nil {
			t.Fatal(err)
		}
		if res := svc.CopyPath(filepath.Join(dir, "a"), filepath.Join(dir, "c")); !res.Succeeded() {
			t.Fatalf("folder with a link: %+v", res)
		}
		if target, err := os.Readlink(filepath.Join(dir, "c", "link")); err != nil || target != "x" {
			t.Fatalf("links must be copied as links, not followed: target=%q err=%v", target, err)
		}
		// A copy that cannot finish leaves no partial target.
		if err := os.Chmod(filepath.Join(dir, "a", "x"), 0); err != nil {
			t.Fatal(err)
		}
		if os.Getuid() != 0 {
			if res := svc.CopyPath(filepath.Join(dir, "a"), filepath.Join(dir, "d")); res.Succeeded() {
				t.Fatal("copied an unreadable file")
			}
			if _, err := os.Lstat(filepath.Join(dir, "d")); !os.IsNotExist(err) {
				t.Fatal("failed copy left a partial target")
			}
		}
	}
	for _, name := range listEntries(t, dir) {
		if strings.Contains(name, ".copy-") {
			t.Fatalf("staging entry left behind: %s", name)
		}
	}
}
