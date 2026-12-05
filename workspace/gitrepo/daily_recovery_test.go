package gitrepo

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"crude/internal/testgit"
)

func TestGitUndoLastCommitPreservesIndexAndWorkingBytes(t *testing.T) {
	root := gitLogFixture(t)
	parent := gitLogCommit(t, root, "Author", "2024-01-01", "base", "file")
	head := gitLogCommit(t, root, "Author", "2024-01-02", "feature", "work")
	s := New(root)
	in := CommitSelection{Action: CommitUndo, Commit: head, Head: head, Branch: "main"}
	v := previewCommitTest(t, s, in)
	write := func(data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, "work"), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("staged\n")
	gitLogRun(t, root, "add", "work")
	write("private\n")
	if _, err := s.ApplyCommitAction(t.Context(), in, v.Token, ""); !errors.Is(err, ErrCommitActionStale) {
		t.Fatalf("stale index: %v", err)
	}
	gitLogRun(t, root, "update-ref", "refs/remotes/team/main", head)
	if _, err := s.PreviewCommitAction(t.Context(), in); err == nil {
		t.Fatal("offered undo for a shared commit")
	}
	gitLogRun(t, root, "update-ref", "-d", "refs/remotes/team/main", head)
	v = previewCommitTest(t, s, in)
	read := func(name string) []byte {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	idx := read(".git/index")
	_, err := s.ApplyCommitAction(t.Context(), in, v.Token, "")
	gitActionOK(t, err)
	if !bytes.Equal(idx, read(".git/index")) || string(read("work")) != "private\n" || gitLogRun(t, root, "rev-parse", "HEAD") != parent || gitLogRun(t, root, "rev-parse", v.RecoveryBranch) != head {
		t.Fatal("undo changed files, index or recovery tip")
	}
}

func TestGitLeasePushRefusesChangedAndProtectedTips(t *testing.T) {
	origin, ours, theirs := remoteFixture(t)
	s := New(ours)
	ctx := t.Context()
	if _, err := s.PreviewLeasePush(ctx, "origin", "main"); err == nil {
		t.Fatal("protected main accepted")
	}
	testgit.Must(t, ours, "switch", "-c", "topic")
	testgit.Must(t, ours, "commit", "--allow-empty", "-m", "old topic")
	testgit.Must(t, ours, "push", "-u", "origin", "topic")
	old := gitSelectionOutput(t, ours, "rev-parse", "HEAD")
	testgit.Must(t, ours, "commit", "--amend", "--allow-empty", "-m", "replacement")
	v, err := s.PreviewLeasePush(ctx, "origin", "topic")
	gitActionOK(t, err)
	if v.Lease != old {
		t.Fatalf("wrong lease %s", v.Lease)
	}
	testgit.Must(t, ours, "config", "crude.protectedBranch", "top*")
	if err := s.PushReviewed(ctx, v); err == nil {
		t.Fatal("ignored new protection")
	}
	testgit.Must(t, ours, "config", "--unset", "crude.protectedBranch")
	testgit.Must(t, theirs, "fetch", "origin")
	testgit.Must(t, theirs, "switch", "-c", "topic", "origin/topic")
	testgit.Must(t, theirs, "commit", "--allow-empty", "-m", "teammate")
	testgit.Must(t, theirs, "push", "origin", "topic")
	later := gitSelectionOutput(t, theirs, "rev-parse", "HEAD")
	if err := s.PushReviewed(ctx, v); err == nil || gitSelectionOutput(t, origin, "rev-parse", "topic") != later {
		t.Fatal("overwrote a newer remote commit")
	}
	testgit.Must(t, ours, "fetch", "origin")
	fresh, err := s.PreviewLeasePush(ctx, "origin", "topic")
	gitActionOK(t, err)
	gitActionOK(t, s.PushReviewed(ctx, fresh))
	if gitSelectionOutput(t, origin, "rev-parse", "topic") != fresh.Head || gitSelectionOutput(t, ours, "rev-parse", "recovery/push-"+later[:12]) != later {
		t.Fatal("push or recovery branch has wrong commit")
	}
}
