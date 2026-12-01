package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"crude/workspace/document"
)

func TestGitWorktreeManagementMoveLockUnlockAndRemove(t *testing.T) {
	root, git := nativeGitFixture(t)
	ws := &Workspace{RootPath: root, LiveDocuments: &DocumentService{}}
	row := managementCheckout(t, git, root, "linked checkout", "topic")
	move := GitWorktreeSelection{Action: GitWorktreeMove, Path: row.Path, Destination: "new folder"}
	lock := GitWorktreeSelection{Action: GitWorktreeLock, Path: row.Path}
	oldMove := managementReview(t, ws, git, move)
	managementApply(t, ws, git, lock)
	if err := ws.ApplyGitWorktreeAction(t.Context(), git, move, oldMove.Token); err == nil {
		t.Fatal("moved a worktree locked since review")
	}
	rows, err := git.ListWorktrees(t.Context())
	if err != nil || len(rows) != 2 || !rows[1].Locked {
		t.Fatalf("worktrees after lock: %+v, %v", rows, err)
	}
	managementApply(t, ws, git, GitWorktreeSelection{Action: GitWorktreeUnlock, Path: row.Path})
	writeFile(t, filepath.Join(row.Path, "untracked"), "keep this file\n")
	review := managementReview(t, ws, git, move)
	if review.Destination != filepath.Join(root, "new folder") {
		t.Fatalf("review destination = %q", review.Destination)
	}
	if err := ws.ApplyGitWorktreeAction(t.Context(), git, move, "wrong token"); !errors.Is(err, ErrGitReviewStale) {
		t.Fatalf("apply wrong token: %v", err)
	}
	managementApply(t, ws, git, move)
	moved := managementPath(t, git, review.Destination)
	if moved.Branch != row.Branch || moved.Head != row.Head || moved.Locked {
		t.Fatalf("moved registration = %+v; original = %+v", moved, row)
	}
	assertNativeGitFile(t, filepath.Join(moved.Path, "untracked"), "keep this file\n")
	remove := GitWorktreeSelection{Action: GitWorktreeRemove, Path: moved.Path}
	if _, err := ws.ReviewGitWorktreeAction(t.Context(), git, remove); err == nil {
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
	gitMust(t, root, "show-ref", "--verify", "refs/heads/topic")
}

func TestGitWorktreeManagementRejectsChangedAndProtectedFolders(t *testing.T) {
	root, git := nativeGitFixture(t)
	ws := &Workspace{RootPath: root, LiveDocuments: &DocumentService{}}
	row := managementCheckout(t, git, root, "checkout", "topic")
	remove := GitWorktreeSelection{Action: GitWorktreeRemove, Path: row.Path}
	review := managementReview(t, ws, git, remove)
	tracked := filepath.Join(row.Path, "file with space.txt")
	writeFile(t, tracked, "uncommitted edit\n")
	if err := ws.ApplyGitWorktreeAction(t.Context(), git, remove, review.Token); err == nil {
		t.Fatal("removed a checkout modified after review")
	}
	assertNativeGitFile(t, tracked, "uncommitted edit\n")
	writeFile(t, tracked, "first\nold\nlast\n")
	writeFile(t, filepath.Join(root, ".git", "info", "exclude"), "ignored.txt\n")
	writeFile(t, filepath.Join(row.Path, "ignored.txt"), "keep ignored data\n")
	if _, err := ws.ReviewGitWorktreeAction(t.Context(), git, remove); err == nil {
		t.Fatal("removed ignored data")
	}
	if err := os.Rename(filepath.Join(row.Path, "ignored.txt"), filepath.Join(root, "saved-ignored.txt")); err != nil {
		t.Fatal(err)
	}
	gitMust(t, row.Path, "update-index", "--assume-unchanged", "file with space.txt")
	if _, err := ws.ReviewGitWorktreeAction(t.Context(), git, remove); err == nil {
		t.Fatal("accepted removal when Git skips a tracked file")
	}
	gitMust(t, row.Path, "update-index", "--no-assume-unchanged", "file with space.txt")
	ws.LiveDocuments.docs = map[string]*liveDocument{"a": {snapshot: document.Snapshot{Path: tracked, Dirty: true}}}
	if _, err := ws.ReviewGitWorktreeAction(t.Context(), git, remove); err == nil || !strings.Contains(err.Error(), "open files") {
		t.Fatalf("unsaved editor text does not block removal: %v", err)
	}
	ws.LiveDocuments.docs = nil
	lock := GitWorktreeSelection{Action: GitWorktreeLock, Path: row.Path}
	ws.WorkspaceDir = row.Path
	if _, err := ws.ReviewGitWorktreeAction(t.Context(), git, lock); err == nil || !strings.Contains(err.Error(), "managed execution") {
		t.Fatalf("managed checkout does not block lock: %v", err)
	}
	ws.WorkspaceDir = ""
	outside := gitDiscoveryDirectory(t)
	outsideRow := managementCheckout(t, git, outside, "external", "external")
	for _, tc := range []struct {
		path string
		git  *GitService
	}{{root, git}, {outsideRow.Path, git}, {row.Path, NewGitService(row.Path)}} {
		if _, err := ws.ReviewGitWorktreeAction(t.Context(), tc.git, GitWorktreeSelection{Action: GitWorktreeLock, Path: tc.path}); err == nil {
			t.Errorf("unprotected worktree %q", tc.path)
		}
	}
	if _, err := ws.ReviewGitWorktreeAction(t.Context(), git, GitWorktreeSelection{Action: GitWorktreeMove, Path: row.Path, Destination: "../escape"}); err == nil {
		t.Fatal("approved a move outside the workspace")
	}
	if err := os.Symlink(outside, filepath.Join(root, "link")); err == nil {
		if _, err := ws.ReviewGitWorktreeAction(t.Context(), git, GitWorktreeSelection{Action: GitWorktreeMove, Path: row.Path, Destination: "link/escape"}); err == nil {
			t.Fatal("approved a symlink destination")
		}
	}
}

func TestGitWorktreeManagementPrunesOnlyReviewedMissingFolder(t *testing.T) {
	root, git := nativeGitFixture(t)
	ws := &Workspace{RootPath: root}
	one := managementCheckout(t, git, root, "one", "one")
	two := managementCheckout(t, git, root, "two", "two")
	for _, row := range []GitWorktree{one, two} {
		writeFile(t, filepath.Join(row.Path, "keep"), row.Branch)
		if err := os.Rename(row.Path, row.Path+"-offline"); err != nil {
			t.Fatal(err)
		}
		if got := managementPath(t, git, row.Path); !got.Prunable {
			t.Fatalf("missing checkout registration is not stale: %+v", got)
		}
	}
	prune := GitWorktreeSelection{Action: GitWorktreePrune, Path: one.Path}
	review := managementReview(t, ws, git, prune)
	if err := os.Mkdir(one.Path, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(one.Path, "new"), "new folder contents")
	if err := ws.ApplyGitWorktreeAction(t.Context(), git, prune, review.Token); err == nil {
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
	assertNativeGitFile(t, filepath.Join(one.Path+"-offline", "keep"), "one")
	assertNativeGitFile(t, filepath.Join(one.Path+"-new", "new"), "new folder contents")
	gitMust(t, root, "show-ref", "--verify", "refs/heads/one")
	retained, err := filepath.Glob(filepath.Join(root, ".git", "crude-pruned-worktree-*", "gitdir"))
	if err != nil || len(retained) != 1 {
		t.Fatalf("retained registration = %v, %v", retained, err)
	}
}

func managementCheckout(t *testing.T, git *GitService, parent, name, branch string) GitWorktree {
	t.Helper()
	row, err := git.CreateWorktree(t.Context(), branch, filepath.Join(parent, name))
	if err != nil {
		t.Fatal(err)
	}
	return row
}

func managementReview(t *testing.T, ws *Workspace, git *GitService, in GitWorktreeSelection) GitWorktreeReview {
	t.Helper()
	review, err := ws.ReviewGitWorktreeAction(t.Context(), git, in)
	if err != nil || review.Token == "" {
		t.Fatalf("review %+v: %+v, %v", in, review, err)
	}
	return review
}

func managementApply(t *testing.T, ws *Workspace, git *GitService, in GitWorktreeSelection) {
	t.Helper()
	review := managementReview(t, ws, git, in)
	if err := ws.ApplyGitWorktreeAction(t.Context(), git, in, review.Token); err != nil {
		t.Fatalf("apply %+v: %v", in, err)
	}
}

func managementPath(t *testing.T, git *GitService, path string) GitWorktree {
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
	return GitWorktree{}
}
