package fileops

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"crude/workspace/fileio"
)

func TestWorkspaceEditRefusesChangedStagingFile(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "source")
	if err := os.WriteFile(path, []byte("before"), 0600); err != nil {
		t.Fatal(err)
	}
	ops := New(root, nil)
	changed := false
	result := ops.ApplyReviewed([]Edit{{Path: path, OldContent: "before", NewContent: "after"}}, nil, func() error {
		paths, err := filepath.Glob(filepath.Join(root, ".crude-workspace-edit-*"))
		if err != nil {
			return err
		}
		for _, stage := range paths {
			data, err := os.ReadFile(stage)
			if err != nil {
				return err
			}
			if string(data) == "after" {
				changed = true
				return os.WriteFile(stage, []byte("forged"), 0600)
			}
		}
		t.Fatal("did not find the staged postimage")
		return nil
	}, nil, nil)
	if !changed || result.Err == nil || !result.NoEffect {
		t.Fatalf("changed stage was admitted: %+v", result)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "before" {
		t.Fatalf("target changed: %q, %v", data, err)
	}
}

// Use the real publisher after a second editor has saved. The earlier edit
// in the batch must roll back, and the second editor's file must survive.
func TestWorkspaceEditChecksReviewedBytesAtPublication(t *testing.T) {
	root := t.TempDir()
	a, b := filepath.Join(root, "a"), filepath.Join(root, "b")
	for _, path := range []string{a, b} {
		if err := os.WriteFile(path, []byte("before"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ops := New(root, nil)
	ops.SetCommitHook(func(to string, publish func() error) error {
		if to == b {
			if err := os.WriteFile(b, []byte("second editor"), 0600); err != nil {
				return err
			}
		}
		return publish()
	})
	result := ops.ApplyWorkspaceEdit([]Edit{{Path: a, OldContent: "before", NewContent: "first change"}, {Path: b, OldContent: "before", NewContent: "second change"}})
	if result.Err == nil {
		t.Fatalf("reported success after the second file changed: %+v", result)
	}
	for path, want := range map[string]string{a: "before", b: "second editor"} {
		got, err := os.ReadFile(path)
		if err != nil || string(got) != want {
			t.Fatalf("%s: %q, %v", path, got, err)
		}
	}
}

func TestWorkspaceEditDoesNotOverwriteChangedCommittedTarget(t *testing.T) {
	root := t.TempDir()
	a, b := filepath.Join(root, "a"), filepath.Join(root, "b")
	for _, path := range []string{a, b} {
		if err := os.WriteFile(path, []byte("before"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ops := New(root, nil)
	count := 0
	ops.SetCommitHook(func(to string, publish func() error) error {
		if err := publish(); err != nil {
			return err
		}
		count++
		if count == 2 {
			return os.WriteFile(a, []byte("outside change"), 0600)
		}
		return nil
	})
	result := ops.ApplyReviewed([]Edit{
		{Path: a, OldContent: "before", NewContent: "after"},
		{Path: b, OldContent: "before", NewContent: "after"},
	}, nil, nil, nil, nil)
	if result.Err == nil || result.NoEffect || errors.Is(result.Err, os.ErrNotExist) {
		t.Fatalf("changed postimage was reported as committed: %+v", result)
	}
	if data, err := os.ReadFile(a); err != nil || string(data) != "outside change" {
		t.Fatalf("later change was overwritten: %q %v", data, err)
	}
}

// A file action waits for a short change that holds the mutation lease, and
// still refuses when the lease stays held.
func TestCopyWaitsForAShortMutation(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "manual")
	if err := os.MkdirAll(source, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "guide.txt"), []byte("guide"), 0o600); err != nil {
		t.Fatal(err)
	}
	ops := New(root, nil)
	unlock, ok := fileio.TryLockMutation()
	if !ok {
		t.Fatal("the mutation lease is held at the start")
	}
	go func() {
		time.Sleep(mutationWait / 5)
		unlock()
	}()
	if result := ops.CopyPath(source, filepath.Join(root, "manual copy")); result.Err != nil {
		t.Fatal("copy failed during a short change", result.Err)
	}
	data, err := os.ReadFile(filepath.Join(root, "manual copy", "guide.txt"))
	if err != nil || string(data) != "guide" {
		t.Fatalf("copy = %q, %v", data, err)
	}

	held, ok := fileio.TryLockMutation()
	if !ok {
		t.Fatal("the copy kept the mutation lease")
	}
	defer held()
	if result := ops.CopyPath(source, filepath.Join(root, "manual copy 2")); result.Err == nil {
		t.Fatal("copy ran while another change held the lease")
	}
}
