package workspace

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"crude/types/insight"
)

// A checkpoint carries the repository's uncommitted state, covering edits by
// shell commands and editors that no file tool recorded. Another checkout and
// a plain directory have no evidence; a failed read is never a clean tree.
func TestWorkingTreeBriefListsEveryUncommittedChange(t *testing.T) {
	root := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"config", "user.name", "Crude Test"}, {"config", "user.email", "crude@example.test"}} {
		if err := runGit(t, root, args...); err != nil {
			t.Fatal(err)
		}
	}
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("kept.go", "package kept\n")
	write("edited.go", "package edited\n")
	if err := runGit(t, root, "add", "."); err != nil {
		t.Fatal(err)
	}
	if err := runGit(t, root, "commit", "-qm", "base"); err != nil {
		t.Fatal(err)
	}
	write("edited.go", "package edited // changed by a shell script\n")
	write("staged.go", "package staged\n")
	if err := runGit(t, root, "add", "staged.go"); err != nil {
		t.Fatal(err)
	}
	write("notes.md", "new\n")

	git := NewGitService(root)
	brief := git.workingTreeBrief(t.Context(), root)
	if brief == nil || !brief.Available || brief.Branch == "" {
		t.Fatalf("brief = %+v", brief)
	}
	want := []insight.WorkingTreeChange{{Path: "staged.go", State: "staged added"}, {Path: "edited.go", State: "modified"}, {Path: "notes.md", State: "untracked"}}
	if !slices.Equal(brief.Changes, want) {
		t.Fatalf("changes = %+v, want %+v", brief.Changes, want)
	}
	// An isolated run reads its own checkout, not the workspace's.
	isolated := t.TempDir()
	if err := runGit(t, root, "worktree", "add", "-q", "-b", "isolated", isolated); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(isolated, "child.go"), []byte("package child\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if other := git.workingTreeBrief(t.Context(), isolated); other == nil || !other.Available || other.Branch != "isolated" ||
		!slices.Equal(other.Changes, []insight.WorkingTreeChange{{Path: "child.go", State: "untracked"}}) {
		t.Fatalf("isolated checkout state = %+v", other)
	}
	// A workspace inside a larger repository names paths from the workspace.
	nested := filepath.Join(root, "service")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nested, "api.go"), []byte("package api\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	inner := NewGitService(nested).workingTreeBrief(t.Context(), nested)
	if inner == nil || !slices.Contains(inner.Changes, insight.WorkingTreeChange{Path: "api.go", State: "untracked"}) ||
		!slices.ContainsFunc(inner.Changes, func(c insight.WorkingTreeChange) bool {
			return c.State == "modified" && strings.HasSuffix(c.Path, "/edited.go") && filepath.IsAbs(filepath.FromSlash(c.Path))
		}) {
		t.Fatalf("nested workspace paths = %+v", inner)
	}
	// No repository: no evidence, not a clean tree.
	if plain := NewGitService(t.TempDir()); plain.workingTreeBrief(t.Context(), plain.root) != nil {
		t.Fatal("a directory without a repository reported repository state")
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if failed := git.workingTreeBrief(cancelled, root); failed == nil || failed.Available || len(failed.Changes) != 0 {
		t.Fatalf("a failed read looked like a clean tree: %+v", failed)
	}
}
