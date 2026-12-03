package workspace

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestGitLogGraphAndFilters(t *testing.T) {
	root := gitLogFixture(t)
	initial := gitLogCommit(t, root, "Alice", "2024-01-02", "initial [review]", "files/[a].txt")
	gitLogRun(t, root, "switch", "-c", "feature")
	feature := gitLogCommit(t, root, "Bob", "2024-01-03", "feature work", "other.txt")
	gitLogRun(t, root, "tag", "-a", "work", "-m", "feature tag")
	gitLogRun(t, root, "switch", "main")
	main := gitLogCommit(t, root, "Alice", "2024-01-04", "main REVIEW", "files/a.txt")
	gitLogRun(t, root, "merge", "--no-ff", "feature", "-m", "Merge feature")
	merge := gitLogRun(t, root, "rev-parse", "HEAD")
	orphan := gitLogRun(t, root, "commit-tree", "HEAD^{tree}", "-m", "unmerged ref")
	gitLogRun(t, root, "update-ref", "refs/remotes/origin/unmerged", orphan)
	gitLogRun(t, root, "config", "log.decorate", "no")

	service := NewGitService(filepath.Join(root, "files"))
	ctx := t.Context()
	read := func(query GitLogQuery) GitLogPage {
		t.Helper()
		page, err := service.Log(ctx, query)
		if err != nil {
			t.Fatal(err)
		}
		return page
	}
	page := read(GitLogQuery{Limit: 1})
	assertGitLogHashes(t, page.Entries, merge)
	if !page.HasMore || !slices.Equal(page.Entries[0].Parents, []string{main, feature}) ||
		!slices.Contains(page.Entries[0].Refs, "HEAD") || !slices.Contains(page.Entries[0].Refs, "refs/heads/main") {
		t.Fatalf("merge graph or pagination: %+v", page)
	}
	page = read(GitLogQuery{Limit: 1, Offset: 3})
	assertGitLogHashes(t, page.Entries, initial)
	if page.HasMore {
		t.Fatal("last page has more entries")
	}
	page = read(GitLogQuery{Ref: "refs/tags/work"})
	assertGitLogHashes(t, page.Entries, feature, initial)
	if !slices.Contains(page.Entries[0].Refs, "refs/tags/work") || page.Entries[0].Author != "Bob" {
		t.Fatalf("feature author or tag missing: %+v", page.Entries[0])
	}
	assertGitLogHashes(t, read(GitLogQuery{FirstParent: true}).Entries, merge, main, initial)
	assertGitLogHashes(t, read(GitLogQuery{Author: "aLiCe", Message: "[REVIEW]"}).Entries, initial)
	assertGitLogHashes(t, read(GitLogQuery{Message: "review", Limit: 1, Offset: 1}).Entries, initial)
	page = read(GitLogQuery{Path: "files/[a].txt"})
	assertGitLogHashes(t, page.Entries, initial)
	page = read(GitLogQuery{Path: "other.txt"})
	assertGitLogHashes(t, page.Entries, merge, feature)
	if !slices.Equal(page.Entries[0].Parents, []string{main, feature}) ||
		!slices.Equal(page.Entries[1].Parents, []string{initial}) {
		t.Fatalf("path filtering rewrote parents: %+v", page.Entries)
	}
	page = read(GitLogQuery{Author: "Bob", Since: time.Date(2024, 1, 3, 0, 0, 0, 0, time.UTC), Until: time.Date(2024, 1, 4, 0, 0, 0, 0, time.UTC)})
	assertGitLogHashes(t, page.Entries, feature)
	if page.Entries[0].When.Day() != 3 {
		t.Fatalf("author date: %v", page.Entries[0].When)
	}
	page = read(GitLogQuery{AllRefs: true, Message: "unmerged ref"})
	assertGitLogHashes(t, page.Entries, orphan)
	if !slices.Contains(page.Entries[0].Refs, "refs/remotes/origin/unmerged") {
		t.Fatalf("remote ref missing: %+v", page.Entries[0])
	}
}

func TestGitLogFuzzyPagesAndScope(t *testing.T) {
	root := gitLogFixture(t)
	old := gitLogCommit(t, root, "Alice", "2024-01-02", "reconnect worker", "tracked.txt")
	gitLogCommit(t, root, "Bob", "2024-01-03", "unrelated change", "other.txt")
	newer := gitLogCommit(t, root, "Bob", "2024-01-04", "reconnect provider", "tracked.txt")
	gitLogCommit(t, root, "Alice", "2024-01-05", "release notes", "notes.txt")
	service := NewGitService(root)
	query := GitLogQuery{Search: "RECONNCT", Limit: 1}
	first, err := service.Log(t.Context(), query)
	gitActionOK(t, err)
	assertGitLogHashes(t, first.Entries, newer)
	if !first.HasMore || first.NextOffset != 3 {
		t.Fatalf("the cursor must skip candidates before the next match: %+v", first)
	}
	query.Offset = first.NextOffset
	second, err := service.Log(t.Context(), query)
	gitActionOK(t, err)
	assertGitLogHashes(t, second.Entries, old)
	if second.HasMore {
		t.Fatal("last match advertised another page")
	}
	query = GitLogQuery{Search: "reconnct alice", Path: "tracked.txt", Since: time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)}
	filtered, err := service.Log(t.Context(), query)
	gitActionOK(t, err)
	assertGitLogHashes(t, filtered.Entries, old)
	query.Search = old[:12]
	filtered, err = service.Log(t.Context(), query)
	gitActionOK(t, err)
	assertGitLogHashes(t, filtered.Entries, old)
}

func TestGitLogUnbornAndInvalid(t *testing.T) {
	service := NewGitService(gitLogFixture(t))
	ctx := t.Context()
	for _, query := range []GitLogQuery{{}, {AllRefs: true}} {
		page, err := service.Log(ctx, query)
		if err != nil || len(page.Entries) != 0 || page.HasMore {
			t.Fatalf("unborn repository: %+v, %v", page, err)
		}
	}
	for _, query := range []GitLogQuery{{Ref: "--all"}, {Ref: "HEAD", AllRefs: true}, {Path: "../outside"}, {Limit: 501}, {Offset: -1}} {
		if _, err := service.Log(ctx, query); err == nil {
			t.Errorf("accepted an invalid query: %+v", query)
		}
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := service.Log(canceled, GitLogQuery{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Git log: %v", err)
	}
}

func TestGitCompareBranchesReadsCommittedTips(t *testing.T) {
	root := gitLogFixture(t)
	initial := gitLogCommit(t, root, "Alice", "2024-01-02", "initial", "old file.txt")
	gitLogRun(t, root, "switch", "-c", "feature")
	gitLogRun(t, root, "mv", "old file.txt", "new [file].txt")
	gitLogRun(t, root, "commit", "-m", "rename")
	target := gitLogCommit(t, root, "Bob", "2024-01-03", "target-only", "feature.txt")
	gitLogRun(t, root, "update-ref", "refs/remotes/origin/feature", target)
	gitLogRun(t, root, "switch", "main")
	base := gitLogCommit(t, root, "Alice", "2024-01-04", "base-only", "base.txt")
	if err := os.WriteFile(filepath.Join(root, "dirty.txt"), []byte("not committed"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitLogRun(t, root, "add", "dirty.txt")
	service := NewGitService(root)
	result, err := service.CompareBranches(t.Context(), GitBranchCompareQuery{Base: "refs/heads/main", Target: "refs/remotes/origin/feature", Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if result.BaseHash != base || result.TargetHash != target || result.Behind != 1 || result.Ahead != 2 ||
		!slices.Equal(result.MergeBases, []string{initial}) {
		t.Fatalf("wrong divergence: %+v", result)
	}
	assertGitLogHashes(t, result.BaseCommits, base)
	assertGitLogHashes(t, result.TargetCommits, target)
	wantChanges := []GitBranchChange{{Path: "base.txt", Code: "D"}, {Path: "feature.txt", Code: "A"}, {Path: "new [file].txt", OriginalPath: "old file.txt", Code: "R"}}
	if !slices.Equal(result.Changes, wantChanges) {
		t.Fatalf("changes = %+v, want %+v", result.Changes, wantChanges)
	}
	if got := gitLogRun(t, root, "status", "--short", "--branch"); got != "## main\nA  dirty.txt" {
		t.Fatalf("branch or index changed: %q", got)
	}
	result, err = service.CompareBranches(t.Context(), GitBranchCompareQuery{Base: "refs/heads/main"})
	if err != nil || result.Target != "HEAD" || result.Ahead != 0 || result.Behind != 0 || len(result.Changes) != 0 {
		t.Fatalf("same tip: %+v, %v", result, err)
	}
	orphan := gitLogRun(t, root, "commit-tree", "HEAD^{tree}", "-m", "independent root")
	result, err = service.CompareBranches(t.Context(), GitBranchCompareQuery{Base: orphan})
	if err != nil || len(result.MergeBases) != 0 || result.Behind != 1 || result.Ahead != 2 {
		t.Fatalf("unrelated histories: %+v, %v", result, err)
	}
}

func gitLogFixture(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_AUTHOR_DATE", "2024-01-05T12:00:00Z")
	t.Setenv("GIT_COMMITTER_DATE", "2024-01-05T12:00:00Z")
	gitLogRun(t, root, "init", "--initial-branch=main")
	gitLogRun(t, root, "config", "user.name", "Git Log Fixture")
	gitLogRun(t, root, "config", "user.email", "git-log@example.test")
	return root
}

func gitLogRun(t *testing.T, root string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", root}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func gitLogCommit(t *testing.T, root, author, date, message, name string) string {
	t.Helper()
	absolute := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(absolute), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(absolute, []byte(message+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitLogRun(t, root, "--literal-pathspecs", "add", "--", name)
	t.Setenv("GIT_COMMITTER_DATE", date+"T12:00:00Z")
	gitLogRun(t, root, "commit", "--author="+author+" <author@example.test>", "--date="+date+"T12:00:00Z", "-m", message)
	return gitLogRun(t, root, "rev-parse", "HEAD")
}

func assertGitLogHashes(t *testing.T, entries []GitLogEntry, want ...string) {
	t.Helper()
	got := make([]string, 0, len(entries))
	for _, entry := range entries {
		got = append(got, entry.Hash)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("commit hashes = %v, want %v; entries: %+v", got, want, entries)
	}
}
