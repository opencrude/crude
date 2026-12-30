package gitrepo

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGitLocalBranchActions(t *testing.T) {
	root := gitLogFixture(t)
	base := gitLogCommit(t, root, "Alice", "2024-02-01", "base", "tracked.txt")
	tip := gitLogCommit(t, root, "Alice", "2024-02-02", "tip", "another.txt")
	service := New(root)
	ctx := t.Context()
	gitActionOK(t, service.CreateBranch(ctx, "topic/original", base))
	gitActionOK(t, service.CreateBranch(ctx, "existing", ""))
	if err := service.CreateBranch(ctx, "existing", base); err == nil {
		t.Fatal("create replaced an existing branch")
	}
	if err := service.RenameBranch(ctx, "topic/original", "existing"); err == nil {
		t.Fatal("rename replaced an existing branch")
	}
	gitActionOK(t, service.RenameBranch(ctx, "topic/original", "topic/renamed"))
	if got := gitLogRun(t, root, "for-each-ref", "--format=%(refname) %(objectname)", "refs/heads"); got !=
		"refs/heads/existing "+tip+"\nrefs/heads/main "+tip+"\nrefs/heads/topic/renamed "+base {
		t.Fatalf("unexpected local branches: %s", got)
	}
	if got := gitLogRun(t, root, "symbolic-ref", "HEAD"); got != "refs/heads/main" {
		t.Fatalf("create or rename switched HEAD: %s", got)
	}
	merged, err := service.PreviewBranchDelete(ctx, "topic/renamed")
	if err != nil || merged.LostCount != 0 || merged.Tip != base {
		t.Fatalf("review of a merged branch: %+v, %v", merged, err)
	}
	gitActionOK(t, service.DeleteBranch(ctx, merged))
	divergent := gitLogRun(t, root, "commit-tree", "HEAD^{tree}", "-p", base, "-m", "divergent")
	gitActionOK(t, service.CreateBranch(ctx, "unmerged", divergent))
	for _, name := range []string{"main", "--force", "@{-1}", ""} {
		if _, err := service.PreviewBranchDelete(ctx, name); err == nil {
			t.Errorf("unexpectedly reviewed %q", name)
		}
		if err := service.DeleteBranch(ctx, BranchDeletion{Name: name, Tip: tip}); err == nil {
			t.Errorf("unexpectedly deleted %q", name)
		}
	}
	// The person sees the commits that only this branch has. A branch that
	// moved since then stays, and a deleted one comes back as it was.
	gitLogRun(t, root, "update-ref", "refs/remotes/origin/unmerged", base)
	gitLogRun(t, root, "config", "remote.origin.url", ".")
	gitLogRun(t, root, "config", "remote.origin.fetch", "+refs/heads/*:refs/remotes/origin/*")
	gitLogRun(t, root, "branch", "--set-upstream-to=origin/unmerged", "unmerged")
	lost, err := service.PreviewBranchDelete(ctx, "unmerged")
	if err != nil || lost.LostCount != 1 || len(lost.Lost) != 1 || lost.Lost[0].Subject != "divergent" || lost.Upstream != "refs/remotes/origin/unmerged" {
		t.Fatalf("review of an unmerged branch: %+v, %v", lost, err)
	}
	stale := lost
	stale.Tip = base
	if err := service.DeleteBranch(ctx, stale); !errors.Is(err, ErrBranchDeletionStale) {
		t.Fatalf("deleted a branch that moved: %v", err)
	}
	if got := gitLogRun(t, root, "for-each-ref", "--format=%(refname:short)", "refs/heads"); got != "existing\nmain\nunmerged" {
		t.Fatalf("the deletion modified another branch: %s", got)
	}
	gitActionOK(t, service.DeleteBranch(ctx, lost))
	gitActionOK(t, service.RestoreBranch(ctx, lost))
	if got := gitLogRun(t, root, "for-each-ref", "--format=%(objectname) %(upstream:short)", "refs/heads/unmerged"); got != divergent+" origin/unmerged" {
		t.Fatalf("the restored branch is different: %s", got)
	}
	if err := service.CreateBranch(ctx, "invalid-start", "--all"); err == nil {
		t.Fatal("branch accepted an invalid start point")
	}
}

func TestGitLocalTagActions(t *testing.T) {
	root := gitLogFixture(t)
	base := gitLogCommit(t, root, "Alice", "2024-02-01", "base", "tracked.txt")
	tip := gitLogCommit(t, root, "Alice", "2024-02-02", "tip", "another.txt")
	gitLogRun(t, root, "config", "tag.gpgSign", "true")
	gitLogRun(t, root, "config", "tag.sort", "-refname")
	gitLogRun(t, root, "update-ref", "refs/remotes/origin/release", base)
	service := New(root)
	ctx := t.Context()
	if list, err := service.Tags(ctx); err != nil || len(list) != 0 {
		t.Fatalf("empty local tags: %+v, %v", list, err)
	}
	gitActionOK(t, service.CreateTag(ctx, "release", "", ""))
	gitActionOK(t, service.CreateTag(ctx, "releases/v0", base, "# release\n\nnotes"))
	if err := service.CreateTag(ctx, "release", base, ""); err == nil {
		t.Fatal("create replaced the existing tag")
	}
	list, err := service.Tags(ctx)
	gitActionOK(t, err)
	if len(list) != 2 || list[0] != (Tag{Name: "release", Hash: tip, Target: tip}) ||
		list[1].Name != "releases/v0" || list[1].Hash == base || list[1].Target != base {
		t.Fatalf("unexpected tags: %+v", list)
	}
	if contents := gitLogRun(t, root, "cat-file", "-p", list[1].Hash); !strings.HasSuffix(contents, "\n# release\n\nnotes") {
		t.Fatalf("annotation changed: %s", contents)
	}
	gitActionOK(t, service.DeleteTag(ctx, "release"))
	list, err = service.Tags(ctx)
	gitActionOK(t, err)
	if len(list) != 1 || list[0].Name != "releases/v0" || gitLogRun(t, root, "rev-parse", "refs/remotes/origin/release") != base {
		t.Fatalf("delete touched the wrong ref: %+v", list)
	}
	if err := service.DeleteTag(ctx, "--force"); err == nil {
		t.Fatal("invalid tag name accepted")
	}
}

func TestGitStashActions(t *testing.T) {
	root := gitLogFixture(t)
	gitLogCommit(t, root, "Alice", "2024-02-01", "base", "tracked.txt")
	gitLogRun(t, root, "config", "log.date", "relative")
	gitLogRun(t, root, "config", "stash.index", "true")
	service := New(root)
	ctx := t.Context()
	if list, err := service.Stashes(ctx); err != nil || len(list) != 0 {
		t.Fatalf("empty stash list: %+v, %v", list, err)
	}
	gitActionOK(t, os.WriteFile(filepath.Join(root, "tracked.txt"), []byte("stage me\n"), 0o644))
	gitLogRun(t, root, "add", "tracked.txt")
	gitActionOK(t, os.WriteFile(filepath.Join(root, "untracked"), []byte("save me\n"), 0o644))
	gitActionOK(t, service.CreateStash(ctx, StashCreateOptions{Message: "--looks-like-an-option", KeepIndex: true}))
	first := gitStashFixtureList(t, service)
	if len(first) != 1 || first[0].Selector != "stash@{0}" || !strings.Contains(first[0].Subject, "--looks-like-an-option") {
		t.Fatalf("first stash: %+v", first)
	}
	if got := gitLogRun(t, root, "status", "--porcelain"); got != "M  tracked.txt\n?? untracked" {
		t.Fatalf("keep-index or default untracked behavior: %q", got)
	}
	gitActionOK(t, service.CreateStash(ctx, StashCreateOptions{Message: "with untracked", IncludeUntracked: true}))
	if got := gitLogRun(t, root, "status", "--porcelain"); got != "" {
		t.Fatalf("stash did not save index and untracked file: %q", got)
	}
	if err := service.DropStash(ctx, StashSelection{Selector: first[0].Selector, Hash: first[0].Hash, Token: first[0].Token}); !errors.Is(err, ErrStashSelectionStale) {
		t.Fatalf("drop acted on a stale selection: %v", err)
	}
	list := gitStashFixtureList(t, service)
	if len(list) != 2 || list[1].Hash != first[0].Hash || list[1].Selector != "stash@{1}" || list[0].Hash == first[0].Hash {
		t.Fatalf("drop altered the stash list: %+v", list)
	}
	for _, restoreIndex := range []bool{false, true} {
		// Apply to a clean state between checks without removing either stash.
		gitActionOK(t, service.ApplyStash(ctx, StashSelection{Selector: list[0].Selector, Hash: list[0].Hash, Token: list[0].Token}, restoreIndex))
		want := "M tracked.txt\n?? untracked" // gitLogRun trims the first line's leading space.
		if restoreIndex {
			want = "M  tracked.txt\n?? untracked"
		}
		if got := gitLogRun(t, root, "status", "--porcelain"); got != want {
			t.Fatalf("apply with restoreIndex=%v: %q, want %q", restoreIndex, got, want)
		}
		if !restoreIndex {
			gitActionOK(t, service.CreateStash(ctx, StashCreateOptions{IncludeUntracked: true}))
			fresh := gitStashFixtureList(t, service)
			gitActionOK(t, service.DropStash(ctx, StashSelection{Selector: fresh[0].Selector, Hash: fresh[0].Hash, Token: fresh[0].Token}))
			list = gitStashFixtureList(t, service)
		}
	}
	list = gitStashFixtureList(t, service)
	if len(list) != 2 {
		t.Fatalf("apply removed a stash: %+v", list)
	}
	gitActionOK(t, service.DropStash(ctx, StashSelection{Selector: list[1].Selector, Hash: list[1].Hash, Token: list[1].Token}))
	left := gitStashFixtureList(t, service)
	if len(left) != 1 || left[0].Hash != list[0].Hash {
		t.Fatalf("drop removed the wrong stash: %+v", left)
	}
}

func TestGitStashDropRejectsChangedReflogWithSameHash(t *testing.T) {
	root := gitLogFixture(t)
	gitLogCommit(t, root, "Alice", "2024-02-01", "base", "tracked.txt")
	service := New(root)
	ctx := t.Context()
	gitActionOK(t, os.WriteFile(filepath.Join(root, "tracked.txt"), []byte("changes\n"), 0o644))
	gitActionOK(t, service.CreateStash(ctx, StashCreateOptions{Message: "original"}))
	entry := gitStashFixtureList(t, service)[0]
	// Git suppresses reflog writes when old and new hashes are identical.
	gitActionOK(t, os.WriteFile(filepath.Join(root, "tracked.txt"), []byte("other changes\n"), 0o644))
	gitActionOK(t, service.CreateStash(ctx, StashCreateOptions{Message: "intermediate"}))
	gitLogRun(t, root, "stash", "store", "--message=duplicate object", entry.Hash)
	list := gitStashFixtureList(t, service)
	if len(list) != 3 || list[0].Selector != entry.Selector || list[0].Hash != entry.Hash {
		t.Fatalf("fixture did not shift the selected reflog entry to the same hash: %+v", list)
	}
	if err := service.DropStash(ctx, StashSelection{Selector: entry.Selector, Hash: entry.Hash, Token: entry.Token}); !errors.Is(err, ErrStashSelectionStale) {
		t.Fatalf("drop accepted a different reflog entry with the same hash: %v", err)
	}
	if err := service.DropStash(ctx, StashSelection{Selector: list[0].Selector, Hash: list[0].Hash}); err == nil {
		t.Fatal("drop went ahead without a list token")
	}
	if remaining := gitStashFixtureList(t, service); len(remaining) != 3 {
		t.Fatalf("a failed drop still modified the stash list: %+v", remaining)
	}
}

func gitStashFixtureList(t *testing.T, service *Service) []Stash {
	t.Helper()
	list, err := service.Stashes(t.Context())
	gitActionOK(t, err)
	return list
}

func gitActionOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
