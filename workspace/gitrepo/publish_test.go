package gitrepo

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"crude/internal/testgit"
)

// A commit of named files takes their whole content and nothing else. What the
// person staged stays staged, also when a hook refuses the commit.
func TestCommitFilesTakesOnlyTheNamedFiles(t *testing.T) {
	root := gitLogFixture(t)
	for _, name := range []string{"a.txt", "b.txt", "gone.txt", "[x].txt"} {
		gitLogCommit(t, root, "A", "2024-01-01", "base", name)
	}
	write := func(name, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		testgit.Write(t, filepath.Join(root, name), text)
	}
	write("a.txt", "staged\n")
	write("b.txt", "mine\n")
	gitLogRun(t, root, "add", "a.txt", "b.txt")
	write("a.txt", "staged and more\n")
	write("[x].txt", "literal\n")
	write("x.txt", "not a match\n")
	write("new/one.txt", "1\n")
	write("new/two.txt", "2\n")
	if err := os.Remove(filepath.Join(root, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	service := New(root)
	paths := []string{"a.txt", "new", "gone.txt", "[x].txt"}
	want := []string{"[x].txt", "a.txt", "gone.txt", "new/one.txt", "new/two.txt"}
	plan, err := service.PlanCommit(t.Context(), paths)
	if err != nil || plan.Branch != "main" || !slices.Equal(plan.Files, want) {
		t.Fatalf("the plan is %+v, %v", plan, err)
	}

	index := gitLogRun(t, root, "status", "--porcelain=v1")
	hook := filepath.Join(root, ".git", "hooks", "pre-commit")
	if err := os.MkdirAll(filepath.Dir(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hook, []byte("#!/bin/sh\necho no tests >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := service.CommitFiles(t.Context(), "refused", paths); err == nil || !strings.Contains(err.Error(), "no tests") {
		t.Fatalf("the hook did not stop the commit: %v", err)
	}
	if after := gitLogRun(t, root, "status", "--porcelain=v1"); after != index {
		t.Fatalf("a refused commit changed the index:\n%s\nwant\n%s", after, index)
	}
	if err := os.Remove(hook); err != nil {
		t.Fatal(err)
	}

	record, err := service.CommitFiles(t.Context(), "Take four\n\nWith a body.", paths)
	if err != nil {
		t.Fatal(err)
	}
	if record.Hash != gitLogRun(t, root, "rev-parse", "HEAD") || record.Subject != "Take four" || record.Branch != "main" || !slices.Equal(record.Files, want) {
		t.Fatalf("the record is %+v", record)
	}
	if text := gitLogRun(t, root, "show", "HEAD:a.txt"); text != "staged and more" {
		t.Fatalf("the commit has %q for a.txt", text)
	}
	if status := gitLogRun(t, root, "status", "--porcelain=v1"); status != "M  b.txt\n?? x.txt" {
		t.Fatalf("the other changes are not as they were: %q", status)
	}
	if _, err := service.CommitFiles(t.Context(), "again", []string{"a.txt"}); err == nil || !strings.Contains(err.Error(), "a.txt has no changes") {
		t.Fatalf("a file without changes gave %v", err)
	}
	if record, err = service.CommitFiles(t.Context(), "What is staged", nil); err != nil || !slices.Equal(record.Files, []string{"b.txt"}) {
		t.Fatalf("a commit of what is staged gave %+v, %v", record, err)
	}
	if _, err := service.CommitFiles(t.Context(), "nothing", nil); err == nil || !strings.Contains(err.Error(), "nothing is staged") {
		t.Fatalf("an empty index gave %v", err)
	}
}

func TestPlanPushNamesWhatTheRemoteGets(t *testing.T) {
	origin, ours, _ := remoteFixture(t)
	service := New(ours)
	before := gitLogRun(t, ours, "rev-list", "--count", "origin/main..HEAD")
	gitLogRun(t, ours, "commit", "--allow-empty", "-m", "second")
	plan, err := service.PlanPush(t.Context())
	if err != nil || plan.Branch != "main" || plan.Target != "origin/main" || plan.New || len(plan.Subjects) != plan.Commits || plan.Subjects[0] != "second" {
		t.Fatalf("the plan is %+v, %v (before: %s)", plan, err, before)
	}
	gitLogRun(t, ours, "switch", "-c", "topic", "origin/main", "--no-track")
	gitLogRun(t, ours, "commit", "--allow-empty", "-m", "topic work")
	plan, err = service.PlanPush(t.Context())
	if err != nil || plan.Target != "origin/topic" || !plan.New || !slices.Equal(plan.Subjects, []string{"topic work"}) {
		t.Fatalf("the plan of a new branch is %+v, %v", plan, err)
	}
	if err := service.Push(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got, want := gitLogRun(t, origin, "rev-parse", "topic"), gitLogRun(t, ours, "rev-parse", "HEAD"); got != want {
		t.Fatalf("the remote has %s, not %s", got, want)
	}
	if plan, err = service.PlanPush(t.Context()); err != nil || plan.New || plan.Commits != 0 {
		t.Fatalf("after the push the plan is %+v, %v", plan, err)
	}
}
