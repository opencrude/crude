package gitrepo

import (
	"path/filepath"
	"testing"
	"time"
)

// A list of branches says what the last commit of each one is, and how far it
// is from the branch on the server.
func TestBranchFacts(t *testing.T) {
	server := gitLogFixture(t)
	gitLogCommit(t, server, "Ada", "2024-01-05", "Start", "zero.txt")
	work := filepath.Join(t.TempDir(), "work")
	gitLogRun(t, server, "clone", "--quiet", server, work)
	gitLogRun(t, work, "config", "user.name", "Crude Test")
	gitLogRun(t, work, "config", "user.email", "crude@example.test")
	gitLogRun(t, work, "branch", "both", "origin/main")
	gitLogRun(t, work, "branch", "own", "--no-track")
	gitLogRun(t, work, "branch", "lost", "origin/main")
	gitLogRun(t, work, "config", "branch.lost.merge", "refs/heads/deleted")
	gitLogCommit(t, server, "Ada", "2024-02-06", "From the server", "one.txt")
	gitLogRun(t, work, "fetch", "--quiet")
	gitLogRun(t, work, "checkout", "--quiet", "both")
	gitLogCommit(t, work, "Kai", "2024-03-07", "Mine: one", "two.txt")
	gitLogCommit(t, work, "Kai", "2024-03-08", "Mine: two", "three.txt")

	facts, err := New(work).BranchFacts(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]BranchFact{}
	for _, fact := range facts {
		found[fact.Name] = fact
	}
	if len(found) != 5 { // both, lost, main, own and origin/main, without origin/HEAD
		t.Fatalf("branches = %+v", facts)
	}
	if f := found["both"]; f.Ahead != 2 || f.Behind != 1 || f.Subject != "Mine: two" || f.When.UTC().Format(time.DateOnly) != "2024-03-08" || f.Tip != gitLogRun(t, work, "rev-parse", "both") {
		t.Errorf("both = %+v", f)
	}
	if f := found["main"]; f.Ahead != 0 || f.Behind != 1 || f.Gone {
		t.Errorf("main = %+v", f)
	}
	if f := found["own"]; f.Ahead != 0 || f.Behind != 0 || f.Gone || f.Subject != "Start" {
		t.Errorf("own = %+v", f)
	}
	if f := found["lost"]; !f.Gone {
		t.Errorf("lost = %+v", f)
	}
	if f := found["origin/main"]; !f.Remote || f.Subject != "From the server" {
		t.Errorf("origin/main = %+v", f)
	}
}
