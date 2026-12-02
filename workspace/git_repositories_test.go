package workspace

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

func TestFindGitRepositories(t *testing.T) {
	root := gitDiscoveryDirectory(t)
	api := filepath.Join(root, "services", "api")
	web := filepath.Join(root, "web")
	gitDiscoveryInit(t, api)
	gitDiscoveryInit(t, filepath.Join(root, "node_modules", "package"))
	gitDiscoveryInit(t, filepath.Join(root, "a", "b", "c", "d", "e"))
	assertRoots := func(want ...string) {
		t.Helper()
		roots, err := FindGitRepositories(t.Context(), root)
		if err != nil || !slices.Equal(roots, want) {
			t.Fatalf("roots = %v, %v; want %v", roots, err, want)
		}
	}
	assertRoots(api)
	moved := filepath.Join(gitDiscoveryDirectory(t), "checkout")
	gitDiscoveryInit(t, moved)
	if err := os.Rename(moved, web); err != nil {
		t.Fatal(err)
	}
	assertRoots(api, web)
	gitDiscoveryInit(t, root)
	assertRoots(root, api, web)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := FindGitRepositories(ctx, root); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled scan: %v", err)
	}
}

func TestListGitRepositoriesReadsNestedBranchIdentity(t *testing.T) {
	root := gitDiscoveryDirectory(t)
	api := filepath.Join(root, "services", "api")
	web := filepath.Join(root, "apps", "web")
	gitDiscoveryInit(t, api)
	gitDiscoveryInit(t, web)
	if out, err := exec.CommandContext(t.Context(), "git", "-C", api, "symbolic-ref", "HEAD", "refs/heads/topic/api").CombinedOutput(); err != nil {
		t.Fatalf("set unborn branch: %v: %s", err, out)
	}
	rows, err := ListGitRepositories(t.Context(), root)
	if err != nil || len(rows) != 2 {
		t.Fatalf("repository list = %+v, %v; want two rows", rows, err)
	}
	if rows[0].Root != web || rows[1] != (GitRepositorySummary{Root: api, Name: "api", Path: "services/api", Branch: "topic/api"}) {
		t.Fatalf("unexpected rows: %+v", rows)
	}
}

func TestGitSelectedRepositoryDoesNotFallBackToParent(t *testing.T) {
	root := gitDiscoveryDirectory(t)
	child := filepath.Join(root, "child")
	gitDiscoveryInit(t, root)
	gitDiscoveryInit(t, child)
	if err := os.WriteFile(filepath.Join(root, "note"), []byte("parent\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(child, "note"), []byte("child\n"), 0600); err != nil {
		t.Fatal(err)
	}
	owner := NewGitService(root)
	selected, err := owner.Repository(child)
	if err != nil {
		t.Fatal(err)
	}
	if same, err := owner.Repository(child); err != nil || same != selected {
		t.Fatalf("second selection did not reuse repository service: %v", err)
	}
	if err := selected.Stage(t.Context(), "note"); err != nil {
		t.Fatal(err)
	}
	parent, err := owner.Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	assertGitChange(t, parent.Changes, "note", GitAreaUntracked)
	outside := gitDiscoveryDirectory(t)
	gitDiscoveryInit(t, outside)
	if _, err := owner.Repository(outside); err == nil {
		t.Fatal("selected a repository outside the workspace")
	}
	if err := os.Rename(filepath.Join(child, ".git"), filepath.Join(child, ".retired-git")); err != nil {
		t.Fatal(err)
	}
	if err := selected.Stage(t.Context(), "note"); err == nil {
		t.Fatal("staging fell back to the parent after removing the selected worktree")
	}
	parent, err = owner.Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	assertGitChange(t, parent.Changes, "note", GitAreaUntracked)
}

func gitDiscoveryDirectory(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func gitDiscoveryInit(t *testing.T, root string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git executable is required")
	}
	if out, err := exec.CommandContext(t.Context(), "git", "init", "-q", "--", root).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
}
