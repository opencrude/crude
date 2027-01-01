package gitrepo

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func newestUndo(t *testing.T, s *Service) UndoAction {
	t.Helper()
	p, e := s.UndoActions(t.Context(), 0, 1)
	gitActionOK(t, e)
	if len(p.Entries) != 1 {
		t.Fatal("missing reflog entry")
	}
	return p.Entries[0]
}
func TestReflogUndoRedo(t *testing.T) {
	root := gitLogFixture(t)
	ctx := t.Context()
	s := New(root)
	const file = "été change.txt"
	base := gitLogCommit(t, root, "A", "2024-01-01", "base", "other")
	head := gitLogCommit(t, root, "A", "2024-01-02", "one", file)
	gitLogRun(t, root, "update-ref", "refs/remotes/origin/shared", head)
	a := newestUndo(t, s)
	if a.Kind != UndoCommit || !a.Available || a.Old != base || a.New != head || a.Added != 1 || a.Removed != 0 {
		t.Fatal(a)
	}
	write := func(name, value string) {
		t.Helper()
		gitActionOK(t, os.WriteFile(filepath.Join(root, name), []byte(value), 0644))
	}
	write("other", "staged\n")
	gitLogRun(t, root, "add", "other")
	write("other", "unstaged\n")
	v, e := s.PreviewUndo(ctx, a, false)
	gitActionOK(t, e)
	if len(v.Blockers) != 0 || len(v.Leaving) != 1 || !v.Leaving[0].Published || len(v.Returning) != 0 {
		t.Fatal(v)
	}
	write("other", "newer\n")
	if _, e = s.ApplyUndo(ctx, a, false, v.Token); !errors.Is(e, ErrUndoStale) {
		t.Fatal(e)
	}
	write("other", "unstaged\n")
	r, e := s.ApplyUndo(ctx, a, false, v.Token)
	gitActionOK(t, e)
	if r.Head != base || r.Redo.Undoes != a.ID || gitLogRun(t, root, "rev-parse", r.RecoveryBranch) != head {
		t.Fatal(r)
	}
	if _, err := os.Lstat(filepath.Join(root, file)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("file still present")
	}
	s = New(root)
	p, e := s.UndoActions(ctx, 0, 2)
	gitActionOK(t, e)
	if len(p.Entries) != 2 || p.Entries[0].ID != r.Redo.ID || p.Entries[1].UndoneBy != r.Redo.ID || p.Next != 2 {
		t.Fatal(p)
	}
	v, e = s.PreviewUndo(ctx, r.Redo, false)
	gitActionOK(t, e)
	if len(v.Returning) != 1 || v.Returning[0].Hash != head {
		t.Fatal(v)
	}
	_, e = s.ApplyUndo(ctx, r.Redo, false, v.Token)
	gitActionOK(t, e)
	data, e := os.ReadFile(filepath.Join(root, "other"))
	gitActionOK(t, e)
	if gitLogRun(t, root, "rev-parse", "HEAD") != head || gitLogRun(t, root, "show", ":other") != "staged" || string(data) != "unstaged\n" {
		t.Fatal("lost staged or local edits")
	}
}
func TestReflogUndoBlockersAndStash(t *testing.T) {
	root := gitLogFixture(t)
	ctx := t.Context()
	s := New(root)
	const file = "test file.txt"
	base := writeGitLineHistoryFile(t, root, file, "before\n2\n3\n4\n5\n6\n7\n", "before")
	writeGitLineHistoryFile(t, root, file, "after\n2\n3\n4\n5\n6\n7\n", "after")
	a := newestUndo(t, s)
	gitActionOK(t, os.WriteFile(filepath.Join(root, file), []byte("after\n2\n3\n4\n5\n6\nlocal\n"), 0644))
	p, e := s.PreviewUndo(ctx, a, false)
	gitActionOK(t, e)
	if !slices.Equal(p.Blockers, []string{file}) || p.Token != "" {
		t.Fatal(p)
	}
	if _, e = s.ApplyUndo(ctx, a, false, p.Token); !errors.Is(e, ErrUndoBlocked) {
		t.Fatal(e)
	}
	p, e = s.PreviewUndo(ctx, a, true)
	gitActionOK(t, e)
	r, e := s.ApplyUndo(ctx, a, true, p.Token)
	gitActionOK(t, e)
	data, e := os.ReadFile(filepath.Join(root, file))
	gitActionOK(t, e)
	if r.Head != base || r.Stash == "" || !strings.HasSuffix(string(data), "local\n") || !strings.HasPrefix(string(data), "before\n") {
		t.Fatal(r, string(data))
	}
}
func TestReflogUndoCheckout(t *testing.T) {
	root := gitLogFixture(t)
	ctx := t.Context()
	s := New(root)
	gitLogCommit(t, root, "A", "2024-01-01", "base", "base")
	gitLogRun(t, root, "switch", "-c", "été")
	a := newestUndo(t, s)
	if a.Kind != UndoCheckout || a.PreviousBranch != "main" || a.Branch != "été" {
		t.Fatal(a)
	}
	p, e := s.PreviewUndo(ctx, a, false)
	gitActionOK(t, e)
	r, e := s.ApplyUndo(ctx, a, false, p.Token)
	gitActionOK(t, e)
	if gitLogRun(t, root, "branch", "--show-current") != "main" || r.Redo.Undoes != a.ID {
		t.Fatal(r)
	}
	p, e = s.PreviewUndo(ctx, r.Redo, false)
	gitActionOK(t, e)
	_, e = s.ApplyUndo(ctx, r.Redo, false, p.Token)
	gitActionOK(t, e)
	if gitLogRun(t, root, "branch", "--show-current") != "été" {
		t.Fatal("wrong branch")
	}
}
func TestReflogUndoGroupsAndLostCommits(t *testing.T) {
	root := gitLogFixture(t)
	ctx := t.Context()
	s := New(root)
	base := gitLogCommit(t, root, "A", "2024-01-01", "base", "base")
	gitLogCommit(t, root, "A", "2024-01-02", "main", "main")
	gitLogRun(t, root, "switch", "-c", "side", base)
	gitLogCommit(t, root, "A", "2024-01-03", "one", "one")
	before := gitLogCommit(t, root, "A", "2024-01-04", "two", "two")
	gitLogRun(t, root, "rebase", "main")
	after := gitLogRun(t, root, "rev-parse", "HEAD")
	p, e := s.UndoActions(ctx, 0, 20)
	gitActionOK(t, e)
	if len(p.Entries) != 6 || p.Entries[0].Kind != UndoRebase || p.Entries[0].Old != before || p.Entries[0].New != after || p.Entries[0].Removed != 2 || p.Entries[0].Added != 3 {
		t.Fatalf("group: %+v", p.Entries)
	}
	lost, e := s.LostCommits(ctx, 0, 1, false)
	gitActionOK(t, e)
	if len(lost.Entries) != 1 || lost.Entries[0].Hash != before || !lost.HasMore {
		t.Fatal(lost)
	}
	gitActionOK(t, s.CreateBranch(ctx, "saved", before))
	lost, e = s.LostCommits(ctx, 0, 10, false)
	gitActionOK(t, e)
	if len(lost.Entries) != 0 {
		t.Fatal(lost)
	}
	gitLogRun(t, root, "switch", "main")
	gitLogRun(t, root, "cherry-pick", "side~2..side")
	a := newestUndo(t, s)
	if a.Kind != UndoPick || a.Added != 2 {
		t.Fatal(a)
	}
	gitLogRun(t, root, "revert", "--no-edit", "HEAD")
	if a = newestUndo(t, s); a.Kind != UndoRevert {
		t.Fatal(a)
	}
	gitLogRun(t, root, "commit", "--amend", "-m", "amended")
	if a = newestUndo(t, s); a.Kind != UndoAmend {
		t.Fatal(a)
	}
}
func TestReflogUndoDeepDroppedStash(t *testing.T) {
	root := gitLogFixture(t)
	ctx := t.Context()
	s := New(root)
	gitLogCommit(t, root, "A", "2024-01-01", "base", "base")
	gitActionOK(t, os.WriteFile(filepath.Join(root, "base"), []byte("save me"), 0644))
	gitLogRun(t, root, "stash", "push", "-m", "mine")
	hash := gitLogRun(t, root, "rev-parse", "refs/stash")
	gitLogRun(t, root, "stash", "drop")
	p, e := s.LostCommits(ctx, 0, 20, true)
	gitActionOK(t, e)
	if !slices.ContainsFunc(p.Entries, func(v LogEntry) bool { return v.Hash == hash }) {
		t.Fatalf("stash missing: %+v", p)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, e = s.LostCommits(cancelled, 0, 20, true); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}

func TestReflogUndoBlockedFormerBranchAndMissingObject(t *testing.T) {
	root := gitLogFixture(t)
	ctx := t.Context()
	s := New(root)
	base := gitLogCommit(t, root, "A", "2024-01-01", "base", "base")
	tip := gitLogCommit(t, root, "A", "2024-01-02", "tip", "tip")
	gitLogRun(t, root, "switch", "-c", "side")
	a := newestUndo(t, s)
	v, e := s.PreviewUndo(ctx, a, false)
	gitActionOK(t, e)
	gitLogRun(t, root, "update-ref", "refs/heads/main", base, tip)
	if _, e = s.ApplyUndo(ctx, a, false, v.Token); !errors.Is(e, ErrUndoStale) || gitLogRun(t, root, "branch", "--show-current") != "side" {
		t.Fatal("switched to moved branch", e)
	}
	// Model an expired old object without altering a real object or running GC.
	missing := strings.Repeat("a", len(tip))
	line := missing + " " + tip + " A <a@example.com> 1800000000 +0000\treset: moving to current\n"
	f, e := os.OpenFile(filepath.Join(root, ".git", "logs", "HEAD"), os.O_APPEND|os.O_WRONLY, 0)
	gitActionOK(t, e)
	_, e = f.WriteString(line)
	gitActionOK(t, e)
	gitActionOK(t, f.Close())
	a = newestUndo(t, s)
	if a.Available || a.Old != missing || a.Kind != UndoReset {
		t.Fatal(a)
	}
	if _, e = s.PreviewUndo(ctx, a, false); !errors.Is(e, ErrUndoUnavailable) {
		t.Fatal(e)
	}
}
func TestReflogUndoMergeAndRoot(t *testing.T) {
	root := gitLogFixture(t)
	ctx := t.Context()
	s := New(root)
	gitLogCommit(t, root, "A", "2024-01-01", "base", "base")
	a := newestUndo(t, s)
	if _, err := s.PreviewUndo(ctx, a, false); !errors.Is(err, ErrUndoUnavailable) {
		t.Fatal("initial commit had preimage", err)
	}
	gitLogRun(t, root, "switch", "-c", "other")
	gitLogCommit(t, root, "A", "2024-01-02", "side", "side")
	gitLogRun(t, root, "switch", "main")
	old := gitLogCommit(t, root, "A", "2024-01-03", "local", "local")
	gitLogRun(t, root, "merge", "--no-edit", "other")
	a = newestUndo(t, s)
	if a.Kind != UndoMerge || a.Added != 2 || a.Old != old {
		t.Fatal(a)
	}
	v, e := s.PreviewUndo(ctx, a, false)
	gitActionOK(t, e)
	_, e = s.ApplyUndo(ctx, a, false, v.Token)
	gitActionOK(t, e)
	if gitLogRun(t, root, "rev-parse", "HEAD") != old {
		t.Fatal("merge not undone")
	}
}
