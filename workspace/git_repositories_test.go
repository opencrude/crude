package workspace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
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

func TestGitStatusSeparatesSubmoduleFilesFromParentPointers(t *testing.T) {
	root, source := gitDiscoveryDirectory(t), gitDiscoveryDirectory(t)
	gitDiscoveryInit(t, root)
	gitDiscoveryInit(t, source)
	git := func(dir string, args ...string) {
		t.Helper()
		if err := runGit(t, dir, args...); err != nil {
			t.Fatal(err)
		}
	}
	write := func(dir, file, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, file), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	commit := func(dir string) {
		t.Helper()
		git(dir, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.test", "commit", "-qm", "Fixture")
	}
	write(source, "note.txt", "child baseline\n")
	git(source, "add", "note.txt")
	commit(source)
	write(root, "note.txt", "parent baseline\n")
	git(root, "add", "note.txt")
	git(root, "-c", "protocol.file.allow=always", "submodule", "add", source, "modules/library")
	commit(root)
	git(root, "config", "user.name", "Fixture")
	git(root, "config", "user.email", "fixture@example.test")
	child := filepath.Join(root, "modules", "library")
	write(root, "note.txt", "parent edit\n")
	write(child, "note.txt", "child edit\n")
	write(child, "new.txt", "not tracked\n")
	service := NewGitService(root)
	get := func(service *GitService) GitSnapshot {
		t.Helper()
		snapshot, err := service.Snapshot(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return snapshot
	}
	parent := get(service)
	assertGitChange(t, parent.Changes, "note.txt", GitAreaWorking)
	if len(parent.Changes) != 1 {
		t.Fatalf("child files became parent changes: %+v", parent.Changes)
	}
	module, err := service.Repository(child)
	if err != nil {
		t.Fatal(err)
	}
	own := get(module)
	assertGitChange(t, own.Changes, "note.txt", GitAreaWorking)
	assertGitChange(t, own.Changes, "new.txt", GitAreaUntracked)

	git(child, "add", "note.txt")
	commit(child)
	const path = "modules/library"
	assertGitChange(t, get(service).Changes, path, GitAreaWorking)
	change := GitChange{Path: path, AbsolutePath: child, Area: GitAreaWorking}
	comparison, err := service.Compare(t.Context(), change)
	if err != nil || comparison.BeforeObject == "" || comparison.AfterObject == "" || comparison.AfterObject == comparison.BeforeObject {
		t.Fatalf("pointer comparison = %+v, %v", comparison, err)
	}
	// A second child commit invalidates the first review.
	git(child, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.test", "commit", "--allow-empty", "-qm", "Move HEAD")
	if err := service.StageReviewed(t.Context(), comparison); !errors.Is(err, ErrGitReviewStale) {
		t.Fatalf("staging old submodule pointer = %v", err)
	}
	comparison, err = service.Compare(t.Context(), change)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.StageReviewed(t.Context(), comparison); err != nil {
		t.Fatal(err)
	}
	assertGitChange(t, get(service).Changes, path, GitAreaStaged)
	if err := service.CommitStaged(t.Context(), []string{path}, "Update library pointer"); err != nil {
		t.Fatal(err)
	}
	if parent := get(service); len(parent.Changes) != 1 {
		t.Fatalf("committing the pointer changed parent status unexpectedly: %+v", parent.Changes)
	}
	assertGitChange(t, get(module).Changes, "new.txt", GitAreaUntracked)
}

func TestGitDenseStatusMatchesNativeWithoutWritingLiveIndex(t *testing.T) {
	root, source := gitDiscoveryDirectory(t), gitDiscoveryDirectory(t)
	gitDiscoveryInit(t, root)
	gitDiscoveryInit(t, source)
	git := func(dir string, input []byte, args ...string) []byte {
		t.Helper()
		out, err := gitStdout(t.Context(), dir, input, args...)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	commit := func(dir string) {
		t.Helper()
		git(dir, nil, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.test", "commit", "--allow-empty", "-qm", "Fixture")
	}
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	commit(source)
	initial := strings.TrimSpace(string(git(source, nil, "rev-parse", "HEAD")))
	commit(source)
	current := strings.TrimSpace(string(git(source, nil, "rev-parse", "HEAD")))
	var modules, entries strings.Builder
	// Use real Git directory pointers with a shared control checkout for most
	// rows. Three links exercise changed, removed and staged pointers.
	for i := range gitStatusDenseThreshold {
		path := fmt.Sprintf("submodule-%03d", i)
		oid := current
		if i < 2 {
			oid = initial
		}
		fmt.Fprintf(&entries, "160000 %s\t%s\x00", oid, path)
		fmt.Fprintf(&modules, "[submodule %q]\n\tpath = %s\n\turl = ../source\n", path, path)
		if i == 2 {
			continue
		}
		if err := os.Mkdir(filepath.Join(root, path), 0700); err != nil {
			t.Fatal(err)
		}
		write(filepath.Join(root, path, ".git"), "gitdir: "+filepath.ToSlash(filepath.Join(source, ".git"))+"\n")
	}
	write(filepath.Join(root, ".gitmodules"), modules.String())
	git(root, nil, "add", ".gitmodules")
	git(root, []byte(entries.String()), "update-index", "-z", "--index-info")
	commit(root)
	git(root, nil, "update-index", "--cacheinfo", "160000,"+current+",submodule-001")
	write(filepath.Join(root, "outside.txt"), "an ordinary untracked file\n")
	index := filepath.Join(root, ".git", "index")
	before, err := os.ReadFile(index)
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"--no-optional-locks", "status", "--porcelain=v2", "-z", "--branch", "--ahead-behind", "--untracked-files=all", "--ignore-submodules=dirty"}
	want := git(root, nil, args...)
	got, used := gitStatusDense(t.Context(), root, args)
	if !used || !bytes.Equal(got, want) {
		t.Fatalf("accelerated status differs from Git (used=%t):\n got %q\nwant %q", used, got, want)
	}
	after, err := os.ReadFile(index)
	if err != nil || !bytes.Equal(after, before) {
		t.Fatalf("live index changed: %v", err)
	}
}

// BenchmarkGitSubmoduleStatus accepts a disposable superproject with 2,000
// initialized submodules; run both native Git's recursive status and the
// exact Changes view read on the same checkout and machine.
func BenchmarkGitSubmoduleStatus(b *testing.B) {
	root := os.Getenv("CRUDE_GIT_SCALE_ROOT")
	if root == "" {
		b.Skip("set CRUDE_GIT_SCALE_ROOT to the 2,000-submodule fixture")
	}
	b.Run("Recursive", func(b *testing.B) {
		for b.Loop() {
			if _, err := gitStdout(b.Context(), root, nil, "--no-optional-locks", "status", "--porcelain=v2", "-z", "--untracked-files=all", "--branch", "--ahead-behind"); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("Snapshot", func(b *testing.B) {
		service := NewGitService(root)
		for b.Loop() {
			if snapshot, err := service.Snapshot(b.Context()); err != nil || snapshot.RepositoryRoot == "" {
				b.Fatalf("Changes view has no status: %v", err)
			}
		}
	})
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
