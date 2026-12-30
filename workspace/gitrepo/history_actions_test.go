package gitrepo

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestLogAuthorsPutThePersonHereFirst(t *testing.T) {
	root := gitLogFixture(t)
	gitLogCommit(t, root, "Alice", "2024-02-01", "one", "a.txt")
	gitLogCommit(t, root, "Alice", "2024-02-02", "two", "b.txt")
	gitLogRun(t, root, "commit", "--allow-empty", "--author=Bob <bob@example.test>", "-m", "three")
	last := gitLogRun(t, root, "rev-parse", "HEAD")
	gitLogRun(t, root, "config", "user.email", "BOB@example.test")
	service := New(root)
	authors, err := service.LogAuthors(t.Context())
	gitActionOK(t, err)
	var names []string
	for _, author := range authors {
		names = append(names, author.Name)
	}
	if len(authors) < 2 || !authors[0].Me || !slices.Contains(names, "Alice") {
		t.Fatalf("authors are %+v", authors)
	}
	// The filter of each one gives the commits that the list counted.
	for _, author := range authors {
		page, err := service.Log(t.Context(), LogQuery{Author: author.Filter(), AllRefs: true})
		if err != nil || len(page.Entries) != author.Commits {
			t.Errorf("%s: the filter gives %d commits, the list says %d (%v)", author.Name, len(page.Entries), author.Commits, err)
		}
	}
	refs, err := service.CommitRefs(t.Context(), last)
	if err != nil || !slices.Equal(refs, []string{"main"}) {
		t.Fatalf("the branches of the last commit are %v, %v", refs, err)
	}
}

func TestCommitPatchAppliesElsewhere(t *testing.T) {
	root := gitLogFixture(t)
	gitLogCommit(t, root, "Alice", "2024-02-01", "base", "a.txt")
	base := gitLogRun(t, root, "rev-parse", "HEAD")
	tip := gitLogCommit(t, root, "Alice", "2024-02-02", "add the second file", "b.txt")
	patch, err := New(root).CommitPatch(t.Context(), tip)
	gitActionOK(t, err)
	if !strings.Contains(string(patch), "Subject: [PATCH] add the second file") {
		t.Fatalf("the patch has no subject:\n%s", patch)
	}
	file := filepath.Join(t.TempDir(), "one.patch")
	gitActionOK(t, os.WriteFile(file, patch, 0o600))
	want := gitLogRun(t, root, "rev-parse", tip+"^{tree}")
	gitLogRun(t, root, "checkout", "-q", "-b", "other", base)
	gitLogRun(t, root, "-c", "user.name=Bob", "-c", "user.email=bob@example.test", "am", "-q", file)
	if got := gitLogRun(t, root, "rev-parse", "HEAD^{tree}"); got != want {
		t.Fatal("the patch gives other files")
	}
}

func TestRecentBranchesFollowTheSwitches(t *testing.T) {
	root := gitLogFixture(t)
	gitLogCommit(t, root, "Alice", "2024-02-01", "base", "a.txt")
	for _, name := range []string{"one", "two", "three"} {
		gitLogRun(t, root, "branch", name)
	}
	for _, name := range []string{"one", "two", "one", "main"} {
		gitLogRun(t, root, "checkout", "-q", name)
	}
	snapshot, err := New(root).Snapshot(t.Context())
	gitActionOK(t, err)
	got := map[string]int{}
	for _, branch := range snapshot.Branches {
		got[branch.Name] = branch.Recent
	}
	if got["main"] != 0 || got["one"] != 1 || got["two"] != 2 || got["three"] != 0 {
		t.Fatalf("recent branches are %v", got)
	}
}

// A reset moves the branch, and nothing that it takes away is gone.
func TestResetKeepsWhatItTakesAway(t *testing.T) {
	for _, c := range []struct {
		mode         ResetMode
		file, status string
		stash        bool
	}{
		{ResetSoft, "edited\n", "MM a.txt\nA  b.txt", false},
		{ResetMixed, "edited\n", " M a.txt\n?? b.txt", false},
		{ResetHard, "a\n", "", true},
	} {
		t.Run(string(c.mode), func(t *testing.T) {
			root := gitLogFixture(t)
			gitLogRun(t, root, "config", "core.autocrlf", "false")
			gitLogRun(t, root, "config", "user.name", "Alice")
			gitLogRun(t, root, "config", "user.email", "alice@example.test")
			write := func(name, text string) {
				gitActionOK(t, os.WriteFile(filepath.Join(root, name), []byte(text), 0o600))
			}
			commit := func(message string) string {
				gitLogRun(t, root, "add", ".")
				gitLogRun(t, root, "commit", "-q", "-m", message)
				return gitLogRun(t, root, "rev-parse", "HEAD")
			}
			write("a.txt", "a\n")
			base := commit("base")
			write("a.txt", "a two\n")
			write("b.txt", "b\n")
			head := commit("two")
			write("a.txt", "edited\n")
			branch := gitLogRun(t, root, "branch", "--show-current")
			service := New(root)
			in := CommitSelection{Action: CommitReset, Commit: base, Head: head, Branch: branch, Mode: c.mode}
			preview, err := service.PreviewCommitAction(t.Context(), in)
			if err != nil || preview.Removed != 1 || preview.Edits != 1 || preview.RecoveryBranch != "recovery/reset-"+head[:12] {
				t.Fatalf("review: %+v, %v", preview, err)
			}
			_, err = service.ApplyCommitAction(t.Context(), in, preview.Token, "")
			gitActionOK(t, err)
			if got := gitLogRun(t, root, "rev-parse", "HEAD", preview.RecoveryBranch); got != base+"\n"+head {
				t.Fatalf("the branch and its copy are at %s", got)
			}
			text, err := os.ReadFile(filepath.Join(root, "a.txt"))
			if err != nil || string(text) != c.file {
				t.Errorf("a.txt is %q, want %q (%v)", text, c.file, err)
			}
			if got := gitLogRun(t, root, "status", "--porcelain"); strings.TrimSpace(got) != strings.TrimSpace(c.status) {
				t.Errorf("status is\n%s\nwant\n%s", got, c.status)
			}
			if got := gitLogRun(t, root, "stash", "list") != ""; got != c.stash {
				t.Errorf("a stash with the edits: %v, want %v", got, c.stash)
			}
			if c.stash {
				if got := gitLogRun(t, root, "show", "stash@{0}:a.txt"); got != "edited" {
					t.Errorf("the stash has %q", got)
				}
			}
		})
	}
}

// Keep refuses rather than lose an edit, and then leaves no copy behind.
func TestResetKeepRefusesAnEditedFileThatDiffers(t *testing.T) {
	root := gitLogFixture(t)
	base := gitLogCommit(t, root, "Alice", "2024-02-01", "base", "a.txt")
	gitActionOK(t, os.WriteFile(filepath.Join(root, "a.txt"), []byte("two\n"), 0o600))
	gitLogRun(t, root, "add", ".")
	gitLogRun(t, root, "-c", "user.name=A", "-c", "user.email=a@example.test", "commit", "-q", "-m", "two")
	head := gitLogRun(t, root, "rev-parse", "HEAD")
	gitActionOK(t, os.WriteFile(filepath.Join(root, "a.txt"), []byte("edited\n"), 0o600))
	service := New(root)
	in := CommitSelection{Action: CommitReset, Commit: base, Head: head, Branch: "main", Mode: ResetKeep}
	preview, err := service.PreviewCommitAction(t.Context(), in)
	gitActionOK(t, err)
	if _, err := service.ApplyCommitAction(t.Context(), in, preview.Token, ""); err == nil {
		t.Fatal("the reset replaced an edited file")
	}
	if got := gitLogRun(t, root, "for-each-ref", "--format=%(refname:short) %(objectname)", "refs/heads"); got != "main "+head {
		t.Fatalf("the refused reset changed the branches: %s", got)
	}
}
