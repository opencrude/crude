package gitrepo

import (
	"os"
	"path/filepath"
	"testing"

	"crude/internal/testgit"
)

func nativeGitFixture(t *testing.T) (string, *Service) {
	t.Helper()
	root := testgit.Seed(t)
	return root, New(root)
}

func TestGitNativeWorktreeCreatesBranchFromCommitWithoutHook(t *testing.T) {
	root, service := nativeGitFixture(t)
	marker := filepath.Join(root, "checkout-ran")
	// This hook cannot be allowed to execute even when the repo chooses it.
	// Write the sentinel via GIT_COMMON_DIR-independent absolute paths.
	hook := filepath.Join(root, ".git", "hooks", "post-checkout")
	testgit.Must(t, root, "config", "core.hooksPath", filepath.ToSlash(filepath.Dir(hook)))
	if err := os.MkdirAll(filepath.Dir(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hook, []byte("#!/bin/sh\n: > \""+filepath.ToSlash(marker)+"\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	testgit.Write(t, filepath.Join(root, "file with space.txt"), "dirty source\n")
	other, _ := nativeGitFixture(t)
	t.Setenv("GIT_DIR", filepath.Join(other, ".git"))
	t.Setenv("GIT_WORK_TREE", other)
	destination := filepath.Join(root, "linked checkout")
	row, err := service.CreateWorktree(t.Context(), "feature/topic", destination)
	if err != nil || row.Path != destination || row.Branch != "feature/topic" || row.Head == "" {
		t.Fatalf("worktree = %+v, %v", row, err)
	}
	testgit.AssertFile(t, filepath.Join(destination, "file with space.txt"), "first\nold\nlast\n")
	testgit.AssertFile(t, filepath.Join(root, "file with space.txt"), "dirty source\n")
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("checkout hook ran: %v", err)
	}
	list, err := New(destination).ListWorktrees(t.Context())
	if err != nil || len(list) != 2 || list[0].Branch != "main" || list[1] != row {
		t.Fatalf("linked list = %+v, %v", list, err)
	}
	if _, err := service.CreateWorktree(t.Context(), "feature/topic", filepath.Join(root, "another")); err == nil {
		t.Fatal("existing branch was reused")
	}
	if _, err := service.CreateWorktree(t.Context(), "another", filepath.Join(root, ".git", "unsafe")); err == nil {
		t.Fatal("Git administration destination was accepted")
	}
}

func TestGitNativeWorktreeRefusesConfiguredCheckoutFilter(t *testing.T) {
	root, service := nativeGitFixture(t)
	testgit.Write(t, filepath.Join(root, ".gitattributes"), "*.txt filter=external\n")
	testgit.Must(t, root, "add", ".gitattributes")
	testgit.Must(t, root, "commit", "-m", "attributes")
	testgit.Must(t, root, "config", "filter.external.smudge", "must-never-run")
	testgit.Must(t, root, "config", "filter.external.required", "true")
	destination := filepath.Join(root, "checkout")
	if _, err := service.CreateWorktree(t.Context(), "filtered", destination); err == nil {
		t.Fatal("filtered checkout accepted")
	}
	if _, err := os.Stat(destination); !os.IsNotExist(err) {
		t.Fatalf("failed check created a folder: %v", err)
	}
}
