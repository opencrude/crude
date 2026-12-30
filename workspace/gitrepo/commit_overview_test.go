package gitrepo

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"crude/internal/testgit"
)

func TestCommitOverviewNamesTheChangedFiles(t *testing.T) {
	root := t.TempDir()
	run := func(args ...string) { testgit.Must(t, root, args...) }
	write := func(name, text string) {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		testgit.Write(t, path, text)
	}
	run("init", "-b", "main")
	long := strings.Repeat("a line that stays\n", 20)
	write("old name.txt", long)
	write("notes/gone.md", "one\ntwo\n")
	run("add", ".")
	run("commit", "-m", "First")
	run("mv", "old name.txt", "نام new.txt")
	run("rm", "notes/gone.md")
	write("bin", "\x00\x01")
	write("a/b/c.go", "package c\n\nvar x int\n")
	run("add", ".")
	run("commit", "-m", "Second\n\nThe body.\nMore.")
	service := New(root)
	log, err := service.Log(t.Context(), LogQuery{Limit: 5})
	if err != nil || len(log.Entries) != 2 {
		t.Fatalf("log: %v %v", log, err)
	}
	view, err := service.CommitOverview(t.Context(), log.Entries[0].Hash)
	if err != nil {
		t.Fatal(err)
	}
	if view.Message != "Second\n\nThe body.\nMore." || view.Commit.Subject != "Second" || view.Email != "t@example.test" || view.Committer != "T" ||
		!slices.Equal(view.Parents, []string{log.Entries[1].Hash}) || view.Commit.When.IsZero() || view.Committed.IsZero() {
		t.Fatalf("overview = %+v", view)
	}
	want := []CommitFile{
		{Path: "a/b/c.go", Code: "A", Added: 3},
		{Path: "bin", Code: "A", Binary: true},
		{Path: "notes/gone.md", Code: "D", Removed: 2},
		{Path: "نام new.txt", OriginalPath: "old name.txt", Code: "R"},
	}
	if !slices.Equal(view.Files, want) {
		t.Fatalf("files = %+v", view.Files)
	}
	first, err := service.CommitOverview(t.Context(), log.Entries[1].Hash)
	if err != nil || len(first.Parents) != 0 || len(first.Files) != 2 || first.Files[0].Code != "A" {
		t.Fatalf("first commit = %+v %v", first, err)
	}
	if _, err := service.CommitOverview(t.Context(), "main"); err == nil {
		t.Fatal("a name was accepted as a commit")
	}
}
