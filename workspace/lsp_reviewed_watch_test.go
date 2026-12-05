package workspace

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"crude/workspace/langserver"
)

func TestReviewedWatchMultiFileCommitAndExternalChange(t *testing.T) {
	for _, external := range []bool{false, true} {
		t.Run(map[bool]string{false: "own events", true: "external target event"}[external], func(t *testing.T) {
			root := t.TempDir()
			a, b := filepath.Join(root, "a"), filepath.Join(root, "b")
			for _, path := range []string{a, b} {
				if err := os.WriteFile(path, []byte("before"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			m := langserver.New(nil)
			t.Cleanup(m.Close)
			edits := []FileEdit{{Path: a, OldContent: "before", NewContent: "after"}, {Path: b, OldContent: "before", NewContent: "after"}}
			tx, err := m.BeginReviewedWatch(reviewedEditPaths(edits))
			if err != nil {
				t.Fatal(err)
			}
			ops := NewFileOpsService(root, nil, nil)
			commits := 0
			ops.commitWorkspaceEdit = func(to string, publish func() error) error {
				if err := publish(); err != nil {
					return err
				}
				commits++
				m.NotifyWatchedFilesChanged(context.Background(), to, 1)
				if external && commits == 1 {
					m.NotifyWatchedFilesChanged(context.Background(), b, 2)
				}
				return nil
			}
			result := ops.applyWorkspaceEdit(edits, nil, func() error { return nil }, m, tx)
			if external {
				if result.Err == nil || result.NoEffect || commits != 1 {
					t.Fatalf("external change did not stop the second commit: %+v", result)
				}
			} else if result.Err != nil || commits != 2 {
				t.Fatalf("owned notifications stopped the transaction: %+v", result)
			}
			want := "after"
			if external {
				want = "before"
			}
			for _, path := range []string{a, b} {
				data, err := os.ReadFile(path)
				if err != nil || string(data) != want {
					t.Fatalf("%s = %q, %v; want %q", path, data, err, want)
				}
			}
			m.ReplayReviewedWatch(tx)
		})
	}
}

// An unrelated event can arrive before a target notification. It must still
// revoke the in-flight transaction, including after its final disk commit.
func TestReviewedWatchUnrelatedChangeBeforeTargetNotification(t *testing.T) {
	root := t.TempDir()
	target, unrelated := filepath.Join(root, "target"), filepath.Join(root, "config")
	if err := os.WriteFile(target, []byte("before"), 0600); err != nil {
		t.Fatal(err)
	}
	m := langserver.New(nil)
	t.Cleanup(m.Close)
	edits := []FileEdit{{Path: target, OldContent: "before", NewContent: "after"}}
	tx, err := m.BeginReviewedWatch(reviewedEditPaths(edits))
	if err != nil {
		t.Fatal(err)
	}
	ops := NewFileOpsService(root, nil, nil)
	ops.commitWorkspaceEdit = func(to string, publish func() error) error {
		if err := publish(); err != nil {
			return err
		}
		m.NotifyWatchedFilesChanged(context.Background(), unrelated, 2)
		return nil
	}
	result := ops.applyWorkspaceEdit(edits, nil, func() error { return nil }, m, tx)
	if result.Err == nil || result.NoEffect || result.Detail != "workspace edit result needs inspection" {
		t.Fatalf("unrelated change during commit was reported as success: %+v", result)
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "after" {
		t.Fatalf("committed target was lost: %q, %v", data, err)
	}
	m.ReplayReviewedWatch(tx)
}
