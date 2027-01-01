package gitrepo

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDetachedSubmoduleBatch(t *testing.T) {
	root := gitLogFixture(t)
	ctx := t.Context()
	source := gitLogFixture(t)
	gitLogCommit(t, root, "A", "2024-01-01", "root", "root")
	old := gitLogCommit(t, source, "A", "2024-01-01", "old", "a")
	pin := gitLogCommit(t, source, "A", "2024-01-02", "new", "a")
	names := []string{"a été", "branch", "dirty", "missing"}
	for _, name := range names {
		if name != "missing" {
			gitLogRun(t, root, "clone", "--quiet", source, name)
			dir := filepath.Join(root, name)
			gitLogRun(t, dir, "config", "core.autocrlf", "false")
			if name == "branch" {
				gitLogRun(t, dir, "switch", "-c", "mine", old)
			} else {
				gitLogRun(t, dir, "checkout", "--detach", old)
			}
			if name == "dirty" {
				gitActionOK(t, os.WriteFile(filepath.Join(dir, "a"), []byte("mine"), 0644))
			}
		}
		gitLogRun(t, root, "update-index", "--add", "--cacheinfo", "160000,"+pin+","+name)
	}
	gitLogRun(t, root, "commit", "-m", "pin")
	s := New(root)
	v, err := s.PreviewSubmoduleUpdate(ctx)
	gitActionOK(t, err)
	if len(v.Entries) != 4 {
		t.Fatalf("entries: %+v", v)
	}
	for i, want := range []SubmoduleState{SubmoduleReady, SubmoduleBranch, SubmoduleDirty, SubmoduleMissing} {
		if v.Entries[i].State != want {
			t.Fatalf("%d: %+v", i, v.Entries)
		}
	}
	first := filepath.Join(root, names[0])
	file := filepath.Join(first, "x")
	gitActionOK(t, os.WriteFile(file, []byte("new"), 0644))
	if _, err = s.ApplySubmoduleUpdate(ctx, nil, v); !errors.Is(err, ErrSubmoduleStale) {
		t.Fatal(err)
	}
	gitActionOK(t, os.Remove(file))
	result, err := s.ApplySubmoduleUpdate(ctx, func(_ context.Context, paths []string, fn func() error) error {
		if len(paths) != 1 || paths[0] != first {
			t.Fatal(paths)
		}
		return fn()
	}, v)
	gitActionOK(t, err)
	if result.Entries[0].State != SubmoduleUpdated || gitLogRun(t, first, "rev-parse", "HEAD") != pin || gitLogRun(t, filepath.Join(root, "branch"), "branch", "--show-current") != "mine" {
		t.Fatal(result)
	}
	data, err := os.ReadFile(filepath.Join(root, "dirty", "a"))
	gitActionOK(t, err)
	if string(data) != "mine" {
		t.Fatal("overwrote dirty child")
	}
}
func TestDetachedSubmoduleDense(t *testing.T) {
	ctx := t.Context()
	root := gitLogFixture(t)
	pin := gitLogCommit(t, root, "A", "2024-01-01", "base", "base")
	var entries strings.Builder
	admin := filepath.Join(root, ".git", "modules", "fixture")
	gitActionOK(t, os.MkdirAll(admin, 0700))
	gitActionOK(t, os.WriteFile(filepath.Join(admin, "HEAD"), []byte(pin+"\n"), 0644))
	for i := range 2000 {
		name := fmt.Sprintf("module-%04d", i)
		fmt.Fprintf(&entries, "160000 %s\t%s\x00", pin, name)
		if i == 1999 {
			continue
		}
		dir := filepath.Join(root, name)
		gitActionOK(t, os.Mkdir(dir, 0755))
		gitActionOK(t, os.WriteFile(filepath.Join(dir, ".git"), []byte("gitdir: ../.git/modules/fixture\n"), 0644))
	}
	_, err := gitNative(ctx, root, []byte(entries.String()), nil, "update-index", "-z", "--index-info")
	gitActionOK(t, err)
	start := time.Now()
	plan, err := New(root).PreviewSubmoduleUpdate(ctx)
	gitActionOK(t, err)
	t.Logf("2,000 pins in %v", time.Since(start))
	if len(plan.Entries) != 1 || plan.Entries[0].Path != "module-1999" || plan.Entries[0].State != SubmoduleMissing {
		t.Fatalf("%d mismatches", len(plan.Entries))
	}
}

func TestDetachedSubmoduleNativeCRLF(t *testing.T) {
	root := gitLogFixture(t)
	ctx := t.Context()
	source := gitLogFixture(t)
	const name = "liée ici"
	old := gitLogCommit(t, source, "A", "2024-01-01", "old", "a")
	pin := gitLogCommit(t, source, "A", "2024-01-02", "new", "a")
	gitLogRun(t, root, "-c", "protocol.file.allow=always", "submodule", "add", "--", source, name)
	gitLogRun(t, root, "commit", "-m", "pin")
	path := filepath.Join(root, name)
	gitLogRun(t, path, "config", "core.autocrlf", "true")
	gitLogRun(t, path, "checkout", "--detach", old)
	if status := gitLogRun(t, path, "status", "--porcelain"); status != "" {
		t.Fatal(status)
	}
	s := New(root)
	v, err := s.PreviewSubmoduleUpdate(ctx)
	gitActionOK(t, err)
	if len(v.Entries) != 1 || v.Entries[0].State != SubmoduleReady {
		t.Fatalf("clean native checkout: %+v", v)
	}
	_, err = s.ApplySubmoduleUpdate(ctx, nil, v)
	gitActionOK(t, err)
	if gitLogRun(t, path, "rev-parse", "HEAD") != pin {
		t.Fatal("wrong HEAD")
	}
}
