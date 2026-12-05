package gitrepo

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"crude/internal/testgit"
)

func TestGitWorktreeManagementMoveLockUnlockAndRemove(t *testing.T) {
	root, git := nativeGitFixture(t)
	ws := WorktreeScope{Root: root, WithClosedFolders: noOpenDocuments}
	row := managementCheckout(t, git, root, "linked checkout", "topic")
	move := WorktreeSelection{Action: WorktreeMove, Path: row.Path, Destination: "new folder"}
	lock := WorktreeSelection{Action: WorktreeLock, Path: row.Path}
	oldMove := managementReview(t, ws, git, move)
	managementApply(t, ws, git, lock)
	if err := ws.Apply(t.Context(), git, move, oldMove.Token); err == nil {
		t.Fatal("moved a worktree locked since review")
	}
	rows, err := git.ListWorktrees(t.Context())
	if err != nil || len(rows) != 2 || !rows[1].Locked {
		t.Fatalf("worktrees after lock: %+v, %v", rows, err)
	}
	managementApply(t, ws, git, WorktreeSelection{Action: WorktreeUnlock, Path: row.Path})
	testgit.Write(t, filepath.Join(row.Path, "untracked"), "keep this file\n")
	review := managementReview(t, ws, git, move)
	if review.Destination != filepath.Join(root, "new folder") {
		t.Fatalf("review destination = %q", review.Destination)
	}
	if err := ws.Apply(t.Context(), git, move, "wrong token"); !errors.Is(err, ErrReviewStale) {
		t.Fatalf("apply wrong token: %v", err)
	}
	managementApply(t, ws, git, move)
	moved := managementPath(t, git, review.Destination)
	if moved.Branch != row.Branch || moved.Head != row.Head || moved.Locked {
		t.Fatalf("moved registration = %+v; original = %+v", moved, row)
	}
	testgit.AssertFile(t, filepath.Join(moved.Path, "untracked"), "keep this file\n")
	remove := WorktreeSelection{Action: WorktreeRemove, Path: moved.Path}
	if _, err := ws.Review(t.Context(), git, remove); err == nil {
		t.Fatal("review accepted removal with untracked data")
	}
	if err := os.Rename(filepath.Join(moved.Path, "untracked"), filepath.Join(root, "retained")); err != nil {
		t.Fatal(err)
	}
	managementApply(t, ws, git, remove)
	if _, err := os.Lstat(moved.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("clean checkout remains after remove: %v", err)
	}
	rows, err = git.ListWorktrees(t.Context())
	if err != nil || len(rows) != 1 {
		t.Fatalf("worktrees after remove: %+v, %v", rows, err)
	}
	testgit.Must(t, root, "show-ref", "--verify", "refs/heads/topic")
}

func TestGitWorktreeManagementRejectsChangedAndProtectedFolders(t *testing.T) {
	root, git := nativeGitFixture(t)
	ws := WorktreeScope{Root: root, WithClosedFolders: noOpenDocuments}
	row := managementCheckout(t, git, root, "checkout", "topic")
	remove := WorktreeSelection{Action: WorktreeRemove, Path: row.Path}
	review := managementReview(t, ws, git, remove)
	tracked := filepath.Join(row.Path, "file with space.txt")
	testgit.Write(t, tracked, "uncommitted edit\n")
	if err := ws.Apply(t.Context(), git, remove, review.Token); err == nil {
		t.Fatal("removed a checkout modified after review")
	}
	testgit.AssertFile(t, tracked, "uncommitted edit\n")
	testgit.Write(t, tracked, "first\nold\nlast\n")
	testgit.Write(t, filepath.Join(root, ".git", "info", "exclude"), "ignored.txt\n")
	testgit.Write(t, filepath.Join(row.Path, "ignored.txt"), "keep ignored data\n")
	if _, err := ws.Review(t.Context(), git, remove); err == nil {
		t.Fatal("removed ignored data")
	}
	if err := os.Rename(filepath.Join(row.Path, "ignored.txt"), filepath.Join(root, "saved-ignored.txt")); err != nil {
		t.Fatal(err)
	}
	testgit.Must(t, row.Path, "update-index", "--assume-unchanged", "file with space.txt")
	if _, err := ws.Review(t.Context(), git, remove); err == nil {
		t.Fatal("accepted removal when Git skips a tracked file")
	}
	testgit.Must(t, row.Path, "update-index", "--no-assume-unchanged", "file with space.txt")
	lock := WorktreeSelection{Action: WorktreeLock, Path: row.Path}
	ws.ManagedDirectory = row.Path
	if _, err := ws.Review(t.Context(), git, lock); err == nil || !strings.Contains(err.Error(), "managed execution") {
		t.Fatalf("managed checkout does not block lock: %v", err)
	}
	ws.ManagedDirectory = ""
	outside := gitDiscoveryDirectory(t)
	outsideRow := managementCheckout(t, git, outside, "external", "external")
	for _, tc := range []struct {
		path string
		git  *Service
	}{{root, git}, {outsideRow.Path, git}, {row.Path, New(row.Path)}} {
		if _, err := ws.Review(t.Context(), tc.git, WorktreeSelection{Action: WorktreeLock, Path: tc.path}); err == nil {
			t.Errorf("unprotected worktree %q", tc.path)
		}
	}
	if _, err := ws.Review(t.Context(), git, WorktreeSelection{Action: WorktreeMove, Path: row.Path, Destination: "../escape"}); err == nil {
		t.Fatal("approved a move outside the workspace")
	}
	if err := os.Symlink(outside, filepath.Join(root, "link")); err == nil {
		if _, err := ws.Review(t.Context(), git, WorktreeSelection{Action: WorktreeMove, Path: row.Path, Destination: "link/escape"}); err == nil {
			t.Fatal("approved a symlink destination")
		}
	}
}

func TestGitWorktreeManagementPrunesOnlyReviewedMissingFolder(t *testing.T) {
	root, git := nativeGitFixture(t)
	ws := WorktreeScope{Root: root}
	one := managementCheckout(t, git, root, "one", "one")
	two := managementCheckout(t, git, root, "two", "two")
	for _, row := range []Worktree{one, two} {
		testgit.Write(t, filepath.Join(row.Path, "keep"), row.Branch)
		if err := os.Rename(row.Path, row.Path+"-offline"); err != nil {
			t.Fatal(err)
		}
		if got := managementPath(t, git, row.Path); !got.Prunable {
			t.Fatalf("missing checkout registration is not stale: %+v", got)
		}
	}
	prune := WorktreeSelection{Action: WorktreePrune, Path: one.Path}
	review := managementReview(t, ws, git, prune)
	if err := os.Mkdir(one.Path, 0o755); err != nil {
		t.Fatal(err)
	}
	testgit.Write(t, filepath.Join(one.Path, "new"), "new folder contents")
	if err := ws.Apply(t.Context(), git, prune, review.Token); err == nil {
		t.Fatal("pruned a folder that reappeared after review")
	}
	if err := os.Rename(one.Path, one.Path+"-new"); err != nil {
		t.Fatal(err)
	}
	managementApply(t, ws, git, prune)
	if got := managementPath(t, git, two.Path); !got.Prunable {
		t.Fatalf("prune changed the other registration: %+v", got)
	}
	rows, err := git.ListWorktrees(t.Context())
	if err != nil || len(rows) != 2 {
		t.Fatalf("worktrees after targeted prune: %+v, %v", rows, err)
	}
	testgit.AssertFile(t, filepath.Join(one.Path+"-offline", "keep"), "one")
	testgit.AssertFile(t, filepath.Join(one.Path+"-new", "new"), "new folder contents")
	testgit.Must(t, root, "show-ref", "--verify", "refs/heads/one")
	retained, err := filepath.Glob(filepath.Join(root, ".git", "crude-pruned-worktree-*", "gitdir"))
	if err != nil || len(retained) != 1 {
		t.Fatalf("retained registration = %v, %v", retained, err)
	}
}

func managementCheckout(t *testing.T, git *Service, parent, name, branch string) Worktree {
	t.Helper()
	row, err := git.CreateWorktree(t.Context(), branch, filepath.Join(parent, name))
	if err != nil {
		t.Fatal(err)
	}
	return row
}

func managementReview(t *testing.T, ws WorktreeScope, git *Service, in WorktreeSelection) WorktreeReview {
	t.Helper()
	review, err := ws.Review(t.Context(), git, in)
	if err != nil || review.Token == "" {
		t.Fatalf("review %+v: %+v, %v", in, review, err)
	}
	return review
}

func managementApply(t *testing.T, ws WorktreeScope, git *Service, in WorktreeSelection) {
	t.Helper()
	review := managementReview(t, ws, git, in)
	if err := ws.Apply(t.Context(), git, in, review.Token); err != nil {
		t.Fatalf("apply %+v: %v", in, err)
	}
}

func managementPath(t *testing.T, git *Service, path string) Worktree {
	t.Helper()
	rows, err := git.ListWorktrees(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.Path == path {
			return row
		}
	}
	t.Fatalf("missing registration for %q: %+v", path, rows)
	return Worktree{}
}

func noOpenDocuments(_ context.Context, run func(func(...string) error) error) error {
	return run(func(...string) error { return nil })
}
