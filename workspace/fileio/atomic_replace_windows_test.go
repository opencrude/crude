package fileio

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"crude/agent/codexio"

	"golang.org/x/sys/windows"
)

// Exercise the real apply_patch entry point. A reader can outlive a short
// indexing burst. Publication may wait; the patch and receipt must not replay.
func TestCheckedSaveApplyPatchWhileIndexed(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "example.go")
	if err := os.WriteFile(path, []byte("package before\n"), 0600); err != nil {
		t.Fatal(err)
	}
	patch, err := codexio.Parse("*** Begin Patch\n*** Update File: example.go\n@@\n-package before\n+package after\n*** End Patch")
	if err != nil {
		t.Fatal(err)
	}
	ed := newMutationEditor(t, "indexing")
	prepared, completed := 0, 0
	closed := make(chan error, 1)
	changes, err := ed.ApplyCodexPatch(t.Context(), root, patch, codexio.PreserveLineEndings, func(r MutationReceipt) (MutationComplete, error) {
		prepared++
		reader, err := os.Open(path) // Windows Go readers deny delete sharing.
		if err != nil {
			t.Fatal(err)
		}
		time.AfterFunc(600*time.Millisecond, func() { closed <- reader.Close() })
		return func(id string, committed bool) error {
			completed++
			if id != r.OperationID || !committed {
				t.Error("the original patch was not committed")
			}
			return nil
		}, nil
	})
	if prepared > 0 {
		if err := <-closed; err != nil {
			t.Fatal(err)
		}
	}
	if prepared != 1 || completed != 1 || len(changes) != 1 || err != nil {
		t.Fatalf("one patch, one receipt: prepared=%d completed=%d changes=%d: %v", prepared, completed, len(changes), err)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "package after\n" || string(changes[0].Before.Bytes) != "package before\n" {
		t.Fatalf("wrong disk or undo image: %q, %v", got, err)
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 1 {
		t.Fatalf("patch leaked a stage: %v, %v", entries, err)
	}
}

func TestCheckedSaveLockDoesNotHideConflicts(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "note")
	if err := os.WriteFile(path, []byte("before"), 0600); err != nil {
		t.Fatal(err)
	}
	reader, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	checks := 0
	err = WriteAtomicChecked(path, []byte("after"), 0600, func() error {
		checks++
		return nil
	})
	if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) || WriteCommitted(err) || !strings.Contains(err.Error(), "Close it in other programs") || checks < 2 {
		t.Fatalf("persistent reader: %v (%d checks)", err, checks)
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	// A caller can refuse publication with the same error. Retrying that
	// refusal would authorize an operation the caller explicitly rejected.
	checks = 0
	err = WriteAtomicChecked(path, []byte("after"), 0600, func() error {
		checks++
		return windows.ERROR_SHARING_VIOLATION
	})
	if checks != 1 || !errors.Is(err, windows.ERROR_SHARING_VIOLATION) || WriteCommitted(err) {
		t.Fatalf("precondition: %v (%d checks)", err, checks)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "before" {
		t.Fatalf("a refused edit reached disk: %q, %v", got, err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Fatalf("failed publication left stages: %v, %v", entries, err)
	}
}

// Editors and indexers briefly read a just-created stage or its destination
// without FILE_SHARE_DELETE. Use real handles to exercise both rename paths.
func TestCheckedSaveWithTransientReader(t *testing.T) {
	for _, block := range []string{"target", "stage", "rollback"} {
		t.Run(block, func(t *testing.T) {
			dir := t.TempDir()
			target := filepath.Join(dir, "note.txt")
			if err := os.WriteFile(target, []byte("before"), 0600); err != nil {
				t.Fatal(err)
			}
			stale := errors.New("review expired")
			checks := 0
			released := make(chan error, 1)
			err := WriteAtomicChecked(target, []byte("after"), 0600, func() error {
				checks++
				if checks == 1 {
					path := target
					if block != "target" {
						entries, err := os.ReadDir(dir)
						if err != nil || len(entries) != 2 {
							t.Fatalf("stage: %v, %v", entries, err)
						}
						for _, entry := range entries {
							if entry.Name() != filepath.Base(target) {
								path = filepath.Join(dir, entry.Name())
							}
						}
					}
					reader, err := os.Open(path)
					if err != nil {
						t.Fatal(err)
					}
					time.AfterFunc(80*time.Millisecond, func() { released <- reader.Close() })
				}
				if block == "rollback" {
					return stale
				}
				return nil
			})
			if checks == 0 {
				t.Fatalf("did not reach publication: %v", err)
			}
			if closeErr := <-released; closeErr != nil {
				t.Fatal(closeErr)
			}
			want := "after"
			if block == "rollback" {
				want = "before"
				if !errors.Is(err, stale) || checks != 1 {
					t.Fatalf("failed precondition was retried or lost: %v (%d checks)", err, checks)
				}
			} else if err != nil || checks < 2 {
				t.Fatalf("did not recheck and save after the reader closed: %v (%d checks)", err, checks)
			}
			if data, err := os.ReadFile(target); err != nil || string(data) != want {
				t.Fatalf("target = %q, %v; want %q", data, err, want)
			}
			if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
				t.Fatalf("save leaked a temporary file: %v, %v", entries, err)
			}
		})
	}
}

func TestCheckedSavePreservesReplacementAtStageName(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(target, []byte("before"), 0600); err != nil {
		t.Fatal(err)
	}
	var stage string
	err := WriteAtomicChecked(target, []byte("draft"), 0600, func() error {
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != 2 {
			t.Fatalf("stage: %v, %v", entries, err)
		}
		for _, entry := range entries {
			if entry.Name() != filepath.Base(target) {
				stage = filepath.Join(dir, entry.Name())
			}
		}
		if err := os.Rename(stage, stage+".moved"); err != nil {
			t.Fatal(err)
		}
		return os.WriteFile(stage, []byte("other work"), 0600)
	})
	if err == nil || WriteCommitted(err) {
		t.Fatalf("published a different stage: %v", err)
	}
	for path, want := range map[string]string{target: "before", stage: "other work"} {
		if got, err := os.ReadFile(path); err != nil || string(got) != want {
			t.Fatalf("%s: %q, %v", path, got, err)
		}
	}
}

func TestSharedReplacementRejectsChangedSourceOrTarget(t *testing.T) {
	for _, changed := range []string{"stage", "target"} {
		t.Run(changed, func(t *testing.T) {
			dir := t.TempDir()
			stage, target := filepath.Join(dir, "stage"), filepath.Join(dir, "target")
			if err := os.WriteFile(stage, []byte("new"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(target, []byte("old"), 0o600); err != nil {
				t.Fatal(err)
			}
			sourceInfo, err := captureRenameIdentity(stage, false)
			if err != nil {
				t.Fatal(err)
			}
			targetInfo, err := captureRenameIdentity(target, false)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, changed)
			if err := os.Rename(path, path+".original"); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("later work"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := replaceSharedFile(stage, target, sourceInfo, targetInfo, nil); err == nil {
				t.Fatal("replacement accepted a substituted file")
			}
			data, err := os.ReadFile(path)
			if err != nil || string(data) != "later work" {
				t.Fatalf("later work = %q, %v", data, err)
			}
			if _, err := os.Stat(stage); err != nil {
				t.Fatalf("stage disappeared after a refused replacement: %v", err)
			}
		})
	}
}

func TestSharedReplacementRejectsInPlaceChangeWithRestoredMtime(t *testing.T) {
	dir := t.TempDir()
	stage, target := filepath.Join(dir, "stage"), filepath.Join(dir, "target")
	if err := os.WriteFile(stage, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	sourceInfo, err := captureRenameIdentity(stage, false)
	if err != nil {
		t.Fatal(err)
	}
	targetInfo, err := captureRenameIdentity(target, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("alt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(target, targetInfo.stat.ModTime(), targetInfo.stat.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := replaceSharedFile(stage, target, sourceInfo, targetInfo, nil); err == nil {
		t.Fatal("replacement overwrote an in-place change with the same size and mtime")
	}
	data, err := os.ReadFile(target)
	if err != nil || string(data) != "alt" {
		t.Fatalf("later work = %q, %v", data, err)
	}
}

// Two different three-byte images must not compare equal even if every
// metadata field agrees. Exercise both comparisons without relying on the
// clock resolution of the Windows runner.
func TestSharedReplacementRequiresCapturedContent(t *testing.T) {
	for _, which := range []string{"stage", "target"} {
		t.Run(which, func(t *testing.T) {
			dir := t.TempDir()
			stage, target := filepath.Join(dir, "stage"), filepath.Join(dir, "target")
			if err := os.WriteFile(stage, []byte("new"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(target, []byte("old"), 0600); err != nil {
				t.Fatal(err)
			}
			a, err := captureRenameIdentity(stage, false)
			if err != nil {
				t.Fatal(err)
			}
			b, err := captureRenameIdentity(target, false)
			if err != nil {
				t.Fatal(err)
			}
			if which == "stage" {
				a.digest = b.digest
			} else {
				b.digest = a.digest
			}
			if err := replaceSharedFile(stage, target, a, b, nil); err == nil || WriteCommitted(err) {
				t.Fatalf("accepted a different %s image: %v", which, err)
			}
			for path, want := range map[string]string{stage: "new", target: "old"} {
				got, err := os.ReadFile(path)
				if err != nil || string(got) != want {
					t.Fatalf("%s: %q, %v", path, got, err)
				}
			}
		})
	}
}

func TestSharedReplacementRechecksPreconditionBeforePublishing(t *testing.T) {
	target := filepath.Join(t.TempDir(), "target")
	if err := os.WriteFile(target, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	reader, err := OpenReadSharedDelete(target)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Close() }()
	checks := 0
	stale := errors.New("later work appeared")
	err = WriteAtomicChecked(target, []byte("new"), 0o600, func() error {
		checks++
		if checks == 1 {
			return nil
		}
		if err := os.WriteFile(target, []byte("later work"), 0o600); !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
			t.Fatalf("expected the guard to deny in-place writes during the precondition; got %v", err)
		}
		return stale
	})
	if !errors.Is(err, stale) || WriteCommitted(err) || checks != 2 {
		t.Fatalf("replacement result = %v, checks=%d", err, checks)
	}
	data, err := os.ReadFile(target)
	if err != nil || string(data) != "old" {
		t.Fatalf("original bytes = %q, %v", data, err)
	}
}

// A checked save cannot safely observe the file while another writer owns
// it. It must leave the file alone, not fall back to an unconditional move.
func TestCheckedSaveRefusesActiveWriter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "document")
	if err := os.WriteFile(path, []byte("later work"), 0600); err != nil {
		t.Fatal(err)
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	writer, err := windows.CreateFile(name, windows.GENERIC_WRITE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = windows.CloseHandle(writer) }()
	called := false
	err = WriteAtomicChecked(path, []byte("draft"), 0600, func() error { called = true; return nil })
	if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) || WriteCommitted(err) || called {
		t.Fatalf("result %v; precondition ran=%v", err, called)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "later work" {
		t.Fatalf("saved bytes %q, %v", got, err)
	}
}

func TestCheckedSaveKeepsNewlyCreatedTarget(t *testing.T) {
	path := filepath.Join(t.TempDir(), "note")
	appeared := make(chan error, 1)
	create := make(chan struct{})
	go func() { <-create; appeared <- os.WriteFile(path, []byte("other document"), 0600) }()
	err := WriteAtomicChecked(path, []byte("ours"), 0600, func() error { close(create); return <-appeared })
	if !errors.Is(err, os.ErrExist) || WriteCommitted(err) {
		t.Fatalf("unexpected save result: %v", err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "other document" {
		t.Fatalf("new target = %q, %v", got, err)
	}
}

func TestSharedReplacementRefusesDifferentAccessMetadata(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Give the existing target a protected DACL unlike an inherited stage.
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;OW)(A;;FA;;;SY)")
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(target, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
	reader, err := OpenReadSharedDelete(target)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Close() }()
	err = WriteAtomicChecked(target, []byte("new"), 0o600, nil)
	if err == nil || !strings.Contains(err.Error(), "file access metadata differs") || WriteCommitted(err) {
		t.Fatalf("replacement with different DACL = %v", err)
	}
	data, err := os.ReadFile(target)
	if err != nil || string(data) != "old" {
		t.Fatalf("protected target = %q, %v", data, err)
	}
}

func TestSharedReplacementRespectsReadOnlyTarget(t *testing.T) {
	target := filepath.Join(t.TempDir(), "target")
	if err := os.WriteFile(target, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(target, 0o400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(target, 0o600) })
	reader, err := OpenReadSharedDelete(target)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Close() }()
	if err := WriteAtomicChecked(target, []byte("new"), 0o600, nil); err == nil || WriteCommitted(err) {
		t.Fatalf("read-only target accepted replacement: %v", err)
	}
	data, err := os.ReadFile(target)
	if err != nil || string(data) != "old" {
		t.Fatalf("read-only target = %q, %v", data, err)
	}
}

func TestSharedReplacementWithLongUnicodePath(t *testing.T) {
	dir := t.TempDir()
	for range 5 {
		dir = filepath.Join(dir, strings.Repeat("long", 14))
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "متن.txt")
	if err := os.WriteFile(target, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	reader, err := OpenReadSharedDelete(target)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Close() }()
	if err := WriteAtomicChecked(target, []byte("new"), 0o600, nil); err != nil {
		t.Fatal(err)
	}
	old, err := io.ReadAll(reader)
	if err != nil || string(old) != "old" {
		t.Fatalf("open reader = %q, %v", old, err)
	}
	data, err := os.ReadFile(target)
	if err != nil || string(data) != "new" {
		t.Fatalf("new target = %q, %v", data, err)
	}
	created := filepath.Join(dir, "جدید.txt")
	if err := WriteAtomicNewChecked(created, []byte("created"), 0o600, nil); err != nil {
		t.Fatalf("create at long path: %v", err)
	}
	if data, err := os.ReadFile(created); err != nil || string(data) != "created" {
		t.Fatalf("created target = %q, %v", data, err)
	}
}
