package workspace

import (
	"os"
	"path/filepath"
	"testing"
)

func TestGitStashOnlySelectionAndRestoreBranch(t *testing.T) {
	root := gitLogFixture(t)
	gitLogCommit(t, root, "A", "2024-01-01", "initial", "one")
	base := gitLogCommit(t, root, "A", "2024-01-02", "other", "two")
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, path), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("one", "chosen\n")
	write("two", "other edits\n")
	write("[report]", "untracked")
	gitLogRun(t, root, "add", "two")
	service := NewGitService(root)
	opts := GitStashCreateOptions{OnlySelected: true, Head: base, Branch: "main", Paths: []string{"one", "[report]"}, Message: "daily work", IncludeUntracked: true}
	if err := service.CreateStash(t.Context(), opts); err == nil {
		t.Fatal("unselected staged file would leak into stash")
	}
	if got := gitLogRun(t, root, "stash", "list"); got != "" {
		t.Fatal(got)
	}
	gitLogRun(t, root, "restore", "--staged", "--", "two")
	gitActionOK(t, service.CreateStash(t.Context(), opts))
	if got := gitLogRun(t, root, "status", "--short"); got != "M two" {
		t.Fatal(got)
	}
	gitLogRun(t, root, "commit", "-am", "save other edits")
	list := gitStashFixtureList(t, service)
	st := list[0]
	gitActionOK(t, service.ApplyStashOnBranch(t.Context(), GitStashSelection{Selector: st.Selector, Hash: st.Hash, Token: st.Token}, "restore-daily"))
	if gitLogRun(t, root, "branch", "--show-current") != "restore-daily" || gitLogRun(t, root, "rev-parse", "HEAD") != base {
		t.Fatal("not on new branch at original stash base")
	}
	for name, want := range map[string]string{"one": "chosen\n", "two": "other\n", "[report]": "untracked"} {
		data, err := os.ReadFile(filepath.Join(root, name))
		if err != nil || string(data) != want {
			t.Fatalf("%s = %q: %v", name, data, err)
		}
	}
	if list := gitStashFixtureList(t, service); len(list) != 1 || list[0].Hash != st.Hash {
		t.Fatal("restore consumed stash")
	}
}
