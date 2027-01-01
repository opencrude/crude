package gitrepo

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReviewedBranchRebase(t *testing.T) {
	ctx := t.Context()
	root := gitLogFixture(t)
	s := New(root)
	base := gitLogCommit(t, root, "Ana", "2024-01-01", "base", "base")
	gitLogRun(t, root, "switch", "-c", "onto")
	dest := gitLogCommit(t, root, "Ana", "2024-01-02", "destination", "target")
	gitLogRun(t, root, "switch", "main")
	up := gitLogCommit(t, root, "Ana", "2024-01-03", "omit", "omit")
	first := gitLogCommit(t, root, "Ana", "2024-01-04", "premier", "déjà vu.txt")
	gitLogRun(t, root, "update-ref", "refs/remotes/origin/feature", first)
	head := gitLogCommit(t, root, "Ana", "2024-01-05", "last", "last")
	in := BranchRebase{Onto: "onto", Upstream: up, RebaseMerges: true, AutoStash: true}
	if _, err := s.PreviewBranchRebase(ctx, BranchRebase{Onto: base, Upstream: dest}); !errors.Is(err, ErrRewriteState) {
		t.Fatalf("accepted a starting commit outside the branch: %v", err)
	}
	write := func(v string) { t.Helper(); gitActionOK(t, os.WriteFile(filepath.Join(root, "base"), []byte(v), 0644)) }
	write("local")
	p, err := s.PreviewBranchRebase(ctx, in)
	gitActionOK(t, err)
	if len(p.Commits) != 2 || p.Commits[0].Hash != first || !p.Commits[0].Published || p.Commits[1].Published || !p.Dirty {
		t.Fatalf("preview: %+v", p)
	}
	write("newer")
	if _, err = s.ApplyBranchRebase(ctx, in, p.Token); !errors.Is(err, ErrRewriteStale) {
		t.Fatal(err)
	}
	write("local")
	gitLogRun(t, root, "update-ref", "refs/heads/onto", base, dest)
	if _, err = s.ApplyBranchRebase(ctx, in, p.Token); !errors.Is(err, ErrRewriteStale) {
		t.Fatal(err)
	}
	gitLogRun(t, root, "update-ref", "refs/heads/onto", dest, base)
	_, err = s.ApplyBranchRebase(ctx, in, p.Token)
	gitActionOK(t, err)
	got, err := os.ReadFile(filepath.Join(root, "base"))
	gitActionOK(t, err)
	if string(got) != "local" || gitLogRun(t, root, "rev-parse", "HEAD~2") != dest || gitLogRun(t, root, "rev-parse", p.RecoveryBranch) != head || gitLogRun(t, root, "show", "HEAD:déjà vu.txt") != "premier" {
		t.Fatal("wrong tree, recovery or autostash")
	}
}
func TestReviewedBranchRebaseConflict(t *testing.T) {
	root := gitLogFixture(t)
	ctx := t.Context()
	s := New(root)
	const file = "Français é.txt"
	gitLogCommit(t, root, "Ana", "2024-02-01", "base", file)
	gitLogRun(t, root, "switch", "-c", "other")
	gitLogCommit(t, root, "Ana", "2024-02-02", "other", file)
	gitLogRun(t, root, "switch", "main")
	head := gitLogCommit(t, root, "Ana", "2024-02-03", "local", file)
	p, err := s.PreviewBranchRebase(ctx, BranchRebase{Onto: "other"})
	gitActionOK(t, err)
	result, err := s.ApplyBranchRebase(ctx, p.Request, p.Token)
	gitActionOK(t, err)
	if len(result.Conflicts) != 1 || result.Conflicts[0] != file {
		t.Fatalf("%+v", result)
	}
	gitActionOK(t, s.AbortOperation(ctx))
	if gitLogRun(t, root, "rev-parse", "HEAD") != head {
		t.Fatal("abort lost HEAD")
	}
}

func TestReviewedBranchRebaseNativePolicy(t *testing.T) {
	root := gitLogFixture(t)
	ctx := t.Context()
	s := New(root)
	base := gitLogCommit(t, root, "A", "2024-01-01", "base", "base")
	gitLogRun(t, root, "switch", "-c", "other")
	gitLogCommit(t, root, "A", "2024-01-02", "other", "untracked file")
	gitLogRun(t, root, "switch", "main")
	head := gitLogCommit(t, root, "A", "2024-01-03", "local", "local")
	gitLogRun(t, root, "config", "filter.lfs.clean", "cat")
	gitLogRun(t, root, "config", "filter.lfs.process", "false")
	gitLogRun(t, root, "config", "core.hooksPath", ".git/hooks")
	for _, name := range []string{"untracked file", "unrelated", "build"} {
		gitActionOK(t, os.WriteFile(filepath.Join(root, name), []byte("private"), 0644))
	}
	gitActionOK(t, os.WriteFile(filepath.Join(root, ".gitignore"), []byte("build\n"), 0644))
	backup := "recovery/rebase-" + head[:12]
	gitLogRun(t, root, "branch", backup, base)
	p, err := s.PreviewBranchRebase(ctx, BranchRebase{Onto: "other"})
	gitActionOK(t, err)
	if p.RecoveryBranch != backup+"-1" || p.Dirty {
		t.Fatal(p)
	}
	hook := filepath.Join(root, ".git", "hooks", "pre-rebase")
	gitActionOK(t, os.MkdirAll(filepath.Dir(hook), 0755))
	gitActionOK(t, os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0755))
	if _, err = s.ApplyBranchRebase(ctx, p.Request, p.Token); err == nil || gitLogRun(t, root, "rev-parse", "HEAD") != head {
		t.Fatal("ignored hook")
	}
	gitActionOK(t, os.Remove(hook))
	_, err = s.ApplyBranchRebase(ctx, p.Request, p.Token)
	var block *RebaseObstruction
	if !errors.As(err, &block) || len(block.Paths) != 1 || block.Paths[0] != "untracked file" {
		t.Fatalf("obstruction: %v", err)
	}
	gitActionOK(t, os.Remove(filepath.Join(root, "untracked file")))
	_, err = s.ApplyBranchRebase(ctx, p.Request, p.Token)
	gitActionOK(t, err)
	if gitLogRun(t, root, "rev-parse", backup) != base || gitLogRun(t, root, "rev-parse", p.RecoveryBranch) != head {
		t.Fatal("wrong backup")
	}
}

func TestReviewedBranchRebaseMerges(t *testing.T) {
	root := gitLogFixture(t)
	s := New(root)
	ctx := t.Context()
	base := gitLogCommit(t, root, "A", "2024-01-01", "base", "base")
	gitLogRun(t, root, "switch", "-c", "next")
	tip := gitLogCommit(t, root, "A", "2024-01-02", "next", "next")
	gitLogRun(t, root, "switch", "-c", "side", base)
	gitLogCommit(t, root, "A", "2024-01-03", "side", "side")
	gitLogRun(t, root, "switch", "main")
	gitLogCommit(t, root, "A", "2024-01-04", "main", "main")
	gitLogRun(t, root, "merge", "--no-edit", "side")
	p, e := s.PreviewBranchRebase(ctx, BranchRebase{Onto: "next", RebaseMerges: true})
	gitActionOK(t, e)
	if len(p.Commits) != 3 || !p.Commits[2].Merge {
		t.Fatal(p)
	}
	_, e = s.ApplyBranchRebase(ctx, p.Request, p.Token)
	gitActionOK(t, e)
	if len(strings.Fields(gitLogRun(t, root, "rev-list", "--parents", "-1", "HEAD"))) != 3 || gitLogRun(t, root, "rev-parse", "HEAD~2") != tip {
		t.Fatal("flattened or misplaced merge")
	}
}
