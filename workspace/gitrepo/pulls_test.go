package gitrepo

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Each way to pull leaves its own trace in Git. The list has what the server
// brought, never the local work, and the files of a pull are only the files
// that the server changed.
func TestPullsListWhatTheServerBrought(t *testing.T) {
	server := gitLogFixture(t)
	gitLogCommit(t, server, "Ada", "2024-01-05", "Start", "zero.txt")
	work := filepath.Join(t.TempDir(), "work")
	gitLogRun(t, server, "clone", "--quiet", server, work)
	gitLogRun(t, work, "config", "user.name", "Crude Test")
	gitLogRun(t, work, "config", "user.email", "crude@example.test")
	commit := func(root, name string) string {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(name+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		gitLogRun(t, root, "add", "--all")
		gitLogRun(t, root, "commit", "--quiet", "-m", "Add "+name)
		return gitLogRun(t, root, "rev-parse", "HEAD")
	}
	service := New(work)
	read := func() []Pull {
		t.Helper()
		pulls, err := service.Pulls(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return pulls
	}
	if pulls := read(); len(pulls) != 0 {
		t.Fatalf("a new clone has pulls: %+v", pulls)
	}
	start := gitLogRun(t, work, "rev-parse", "HEAD")

	// Fetched work waits, and then arrives with a fast-forward.
	commit(server, "one.txt")
	two := commit(server, "two.txt")
	gitLogRun(t, work, "fetch", "--quiet")
	if pulls := read(); len(pulls) != 1 || !pulls[0].Waiting || pulls[0].Commits != 2 || pulls[0].Tip != two || pulls[0].From != "origin/main" {
		t.Fatalf("fetched work = %+v", pulls)
	}
	gitLogRun(t, work, "pull", "--quiet", "--ff-only")
	pulls := read()
	if len(pulls) != 1 || pulls[0].Waiting || pulls[0].Base != start || pulls[0].Tip != two || pulls[0].Commits != 2 || pulls[0].When.UTC().Format(time.DateOnly) != "2024-01-05" {
		t.Fatalf("fast-forward = %+v", pulls)
	}
	files := func(pull Pull) (names []string) {
		t.Helper()
		view, err := service.RangeOverview(t.Context(), pull.Base, pull.Tip)
		if err != nil || len(view.Parents) != 1 || view.Parents[0] != pull.Base || view.Commit.Hash != pull.Tip {
			t.Fatalf("files of %+v: %+v %v", pull, view, err)
		}
		for _, file := range view.Files {
			names = append(names, file.Path)
		}
		return names
	}
	if names := files(pulls[0]); len(names) != 2 || names[0] != "one.txt" || names[1] != "two.txt" {
		t.Fatalf("files of the fast-forward = %v", names)
	}

	// A rebase puts the local commit on top; only the commit of the server counts.
	commit(work, "mine.txt")
	three := commit(server, "three.txt")
	gitLogRun(t, work, "pull", "--quiet", "--rebase")
	if pulls = read(); len(pulls) != 2 || pulls[0].Commits != 1 || pulls[0].Tip != three {
		t.Fatalf("rebase = %+v", pulls)
	}
	if names := files(pulls[0]); len(names) != 1 || names[0] != "three.txt" {
		t.Fatalf("files of the rebase = %v", names)
	}

	// A merge names the branch that the person gave.
	four := commit(server, "four.txt")
	gitLogRun(t, work, "pull", "--quiet", "--no-rebase", "--no-edit", "origin", "refs/heads/main")
	if pulls = read(); len(pulls) != 3 || pulls[0].From != "origin/main" || pulls[0].Commits != 1 || pulls[0].Tip != four {
		t.Fatalf("merge = %+v", pulls)
	}
	if names := files(pulls[0]); len(names) != 1 || names[0] != "four.txt" {
		t.Fatalf("files of the merge = %v", names)
	}

	// A fetch and a merge are a pull too; an own commit is not.
	commit(server, "five.txt")
	gitLogRun(t, work, "fetch", "--quiet")
	gitLogRun(t, work, "merge", "--quiet", "--no-edit", "origin/main")
	commit(work, "mine-again.txt")
	if pulls = read(); len(pulls) != 4 || pulls[0].Waiting || pulls[0].Commits != 1 {
		t.Fatalf("fetch and merge = %+v", pulls)
	}
	gitLogRun(t, work, "checkout", "--quiet", "--detach")
	if pulls = read(); len(pulls) != 0 {
		t.Fatalf("a detached head has pulls: %+v", pulls)
	}
}
