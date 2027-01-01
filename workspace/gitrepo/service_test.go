package gitrepo

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"crude/internal/testgit"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing/object"
)

func TestGitServiceSnapshotAndIndexOperations(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git executable is required for mutation coverage")
	}
	root := t.TempDir()
	repo, err := git.PlainInit(root, false)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := repo.Config()
	if err != nil {
		t.Fatal(err)
	}
	cfg.User.Name = "Crude Test"
	cfg.User.Email = "crude@example.test"
	if err := repo.SetConfig(cfg); err != nil {
		t.Fatal(err)
	}
	tracked := filepath.Join(root, "main.go")
	if err := os.WriteFile(tracked, []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	wt, err := repo.Worktree()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := wt.Add("main.go"); err != nil {
		t.Fatal(err)
	}
	if _, err := wt.Commit("initial", &git.CommitOptions{Author: &object.Signature{
		Name: "Crude Test", Email: "crude@example.test", When: time.Now(),
	}}); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(tracked, []byte("package main\nvar changed = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "new.txt"), []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}

	service := New(root)
	snapshot, err := service.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.RepositoryRoot != root || len(snapshot.RecentCommits) != 1 {
		t.Fatalf("snapshot=%#v", snapshot)
	}
	assertGitChange(t, snapshot.Changes, "main.go", AreaWorking)
	assertGitChange(t, snapshot.Changes, "new.txt", AreaUntracked)
	if len(snapshot.Branches) != 1 || snapshot.Branches[0].Name == "" || snapshot.Branches[0].Remote {
		t.Fatalf("local-only branches=%#v", snapshot.Branches)
	}

	if err := service.Stage(context.Background(), "main.go"); err != nil {
		t.Fatal(err)
	}
	snapshot, err = service.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	assertGitChange(t, snapshot.Changes, "main.go", AreaStaged)

	if err := service.Unstage(context.Background(), "main.go"); err != nil {
		t.Fatal(err)
	}
	snapshot, err = service.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	assertGitChange(t, snapshot.Changes, "main.go", AreaWorking)

	if err := service.StageAll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := service.Commit(context.Background(), "source control test"); err != nil {
		t.Fatal(err)
	}
	snapshot, err = service.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Changes) != 0 {
		t.Fatalf("changes after commit=%#v", snapshot.Changes)
	}
	if len(snapshot.RecentCommits) < 2 || snapshot.RecentCommits[0].Subject != "source control test" {
		t.Fatalf("recent commits=%#v", snapshot.RecentCommits)
	}
}

func TestGitSnapshotIgnoresUncommittedBranchRefs(t *testing.T) {
	root, service := nativeGitFixture(t)
	wantHead := gitLogRun(t, root, "rev-parse", "HEAD")
	// Git writes the next ref to a lockfile before publishing the branch.
	// Exercise both a complete lockfile and one the writer has not filled yet.
	refs := filepath.Join(root, ".git", "refs", "heads")
	complete := filepath.Join(refs, "new-branch.lock")
	testgit.Write(t, complete, wantHead+"\n")
	testgit.Write(t, filepath.Join(refs, "empty-branch.lock"), "")

	snapshot, err := service.Snapshot(t.Context())
	if err != nil || len(snapshot.Branches) != 1 || snapshot.Branches[0].Name != "main" ||
		snapshot.Branches[0].Tip != wantHead {
		t.Fatalf("snapshot published an uncommitted ref or lost the current branch: %+v, %v", snapshot.Branches, err)
	}
	testgit.AssertFile(t, complete, wantHead+"\n")
	if err := os.Rename(complete, filepath.Join(refs, "new-branch")); err != nil {
		t.Fatal(err)
	}
	snapshot, err = service.Snapshot(t.Context())
	if err != nil || len(snapshot.Branches) != 2 || snapshot.Branches[1].Name != "new-branch" ||
		snapshot.Branches[1].Tip != wantHead {
		t.Fatalf("published branch did not reach the next snapshot: %+v, %v", snapshot.Branches, err)
	}
}

func TestGitServiceListsRemoteBranchesAndChecksThemOut(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git executable is required for mutation coverage")
	}
	origin := t.TempDir()
	originRepo, err := git.PlainInit(origin, false)
	if err != nil {
		t.Fatal(err)
	}
	setGitIdentity(t, originRepo)
	wt, err := originRepo.Worktree()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(origin, "main.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := wt.Add("main.go"); err != nil {
		t.Fatal(err)
	}
	if _, err := wt.Commit("initial", &git.CommitOptions{Author: &object.Signature{
		Name: "Crude Test", Email: "crude@example.test", When: time.Now(),
	}}); err != nil {
		t.Fatal(err)
	}
	if err := testgit.Run(t, origin, "checkout", "-b", "feature/remote"); err != nil {
		t.Fatal(err)
	}
	if err := testgit.Run(t, origin, "checkout", "master"); err != nil {
		// Fresh repos may default to master or main; resolve and retry.
		def := defaultBranch(t, origin)
		if err := testgit.Run(t, origin, "checkout", def); err != nil {
			t.Fatal(err)
		}
	}

	clone := t.TempDir()
	if err := testgit.Run(t, "", "clone", origin, clone); err != nil {
		t.Fatal(err)
	}
	service := New(clone)
	snapshot, err := service.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var local, remote []BranchSummary
	for _, branch := range snapshot.Branches {
		if branch.Remote {
			remote = append(remote, branch)
		} else {
			local = append(local, branch)
		}
	}
	if len(local) == 0 || len(remote) == 0 {
		t.Fatalf("want local+remote branches, got %#v", snapshot.Branches)
	}
	var remoteFeature string
	for _, branch := range remote {
		if strings.HasSuffix(branch.Name, "feature/remote") {
			remoteFeature = branch.Name
		}
	}
	if remoteFeature == "" {
		t.Fatalf("remote branches=%#v, want feature/remote", remote)
	}
	for _, branch := range remote {
		if branch.Name == "HEAD" || strings.HasSuffix(branch.Name, "/HEAD") {
			t.Fatalf("remote HEAD alias must be skipped: %#v", remote)
		}
	}
	// Checking out a remote-tracking name creates a local tracking branch.
	if err := service.Checkout(context.Background(), remoteFeature); err != nil {
		t.Fatal(err)
	}
	after, err := service.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if after.Branch != "feature/remote" {
		t.Fatalf("branch=%q want feature/remote after remote checkout", after.Branch)
	}
}

func setGitIdentity(t *testing.T, repo *git.Repository) {
	t.Helper()
	cfg, err := repo.Config()
	if err != nil {
		t.Fatal(err)
	}
	cfg.User.Name = "Crude Test"
	cfg.User.Email = "crude@example.test"
	if err := repo.SetConfig(cfg); err != nil {
		t.Fatal(err)
	}
}

func defaultBranch(t *testing.T, dir string) string {
	t.Helper()
	cmd := exec.Command("git", "-C", dir, "branch", "--show-current")
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

func assertGitChange(t *testing.T, changes []Change, path string, area ChangeArea) {
	t.Helper()
	for _, change := range changes {
		if change.Path == path && change.Area == area {
			return
		}
	}
	t.Fatalf("missing change path=%q area=%v in %#v", path, area, changes)
}

func TestGitSnapshotNamesTheUpstreamOfEachBranch(t *testing.T) {
	root, service := nativeGitFixture(t)
	gitLogRun(t, root, "branch", "topic")
	gitLogRun(t, root, "config", "branch.topic.remote", "origin")
	gitLogRun(t, root, "config", "branch.topic.merge", "refs/heads/review")
	snapshot, err := service.Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, branch := range snapshot.Branches {
		if want := map[string]string{"topic": "origin/review"}[branch.Name]; branch.Upstream != want {
			t.Errorf("%s follows %q, want %q", branch.Name, branch.Upstream, want)
		}
	}
}

// A fetch packs tracking refs. Enumerating them must not reopen the pack
// for every branch to decide whether to hide a symbolic alias.
func snapshotWithTrackingRefs(t testing.TB, n int) *Service {
	t.Helper()
	root := testgit.Seed(t)
	var refs strings.Builder
	for i := range n {
		fmt.Fprintf(&refs, "create refs/remotes/origin/topic-%04d HEAD\n", i)
	}
	if n > 0 {
		cmd := exec.Command("git", "update-ref", "--stdin")
		cmd.Dir = root
		cmd.Stdin = strings.NewReader(refs.String())
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		testgit.Must(t, root, "pack-refs", "--all")
		testgit.Must(t, root, "symbolic-ref", "refs/remotes/origin/alternate", "refs/remotes/origin/topic-0000")
	}
	return New(root)
}

func TestSnapshotOmitsSymbolicRemoteAliases(t *testing.T) {
	s := snapshotWithTrackingRefs(t, 2)
	got, err := s.Snapshot(t.Context())
	if err != nil || len(got.Branches) != 3 || !got.Branches[0].Current || got.Branches[1].Name != "origin/topic-0000" || got.Branches[2].Name != "origin/topic-0001" || got.Branches[1].Tip != got.Head {
		t.Fatalf("branches: %+v, %v", got.Branches, err)
	}
}

func BenchmarkSnapshotTrackingRefs(b *testing.B) {
	for _, n := range []int{0, 2000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			s := snapshotWithTrackingRefs(b, n)
			if _, err := s.Snapshot(b.Context()); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				snap, err := s.Snapshot(b.Context())
				if err != nil || len(snap.Branches) != n+1 {
					b.Fatalf("%d refs, error %v", len(snap.Branches), err)
				}
			}
		})
	}
}
