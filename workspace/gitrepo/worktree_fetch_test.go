package gitrepo

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"crude/internal/testgit"
)

func TestWorktreeFetchTargets(t *testing.T) {
	origin, ours, theirs := remoteFixture(t)
	ctx := t.Context()
	s := New(ours)
	const topic = "topic/é"
	gitLogRun(t, theirs, "push", "origin", "HEAD:refs/heads/"+topic, "HEAD:refs/heads/unrelated")
	for _, name := range []string{"feature", "duplicate", "detached"} {
		dir := filepath.Join(t.TempDir(), "linked été")
		if name == "detached" {
			gitLogRun(t, ours, "worktree", "add", "--detach", dir, "HEAD")
			continue
		}
		gitLogRun(t, ours, "worktree", "add", "--no-track", "-b", name, dir, "HEAD")
		gitLogRun(t, ours, "config", "branch."+name+".remote", "origin")
		gitLogRun(t, ours, "config", "branch."+name+".merge", "refs/heads/"+topic)
	}
	p, e := s.WorktreeFetchTargets(ctx, 0, 1)
	gitActionOK(t, e)
	if p.Next != 1 || len(p.Targets) != 1 || p.Targets[0].Ref != "refs/heads/main" {
		t.Fatal(p)
	}
	p, e = s.WorktreeFetchTargets(ctx, p.Next, 1)
	gitActionOK(t, e)
	if p.Next != 0 || len(p.Targets) != 1 || p.Targets[0].Ref != "refs/heads/"+topic {
		t.Fatal(p)
	}
	offset := 0
	gitActionOK(t, s.fetchWorktreePage(ctx, &offset, ""))
	if gitLogRun(t, ours, "rev-parse", "origin/"+topic) != gitLogRun(t, origin, "rev-parse", topic) || testgit.Run(t, ours, "show-ref", "--verify", "refs/remotes/origin/unrelated") == nil {
		t.Fatal("wrong fetch scope")
	}
	gitActionOK(t, s.lockRemote(ctx, "test"))
	e = s.autoFetchRound(ctx, &offset)
	s.unlockRemote()
	gitActionOK(t, e)
	stop := s.StartAutoFetch(ctx)
	stop()
	stop()
}
func TestWorktreeFetchCredentialPause(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("WWW-Authenticate", `Basic realm="crude"`)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()
	origin, ours, _ := remoteFixture(t)
	ctx := t.Context()
	s := New(ours)
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "missing"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	gitLogRun(t, ours, "remote", "set-url", "origin", server.URL+"/repo.git")
	offset := 0
	if err := s.autoFetchRound(ctx, &offset); !errors.Is(err, ErrAuthentication) || !s.autoFetchPaused.Load() {
		t.Fatal("credential failure", err)
	}
	gitActionOK(t, s.autoFetchRound(ctx, &offset))
	gitLogRun(t, ours, "remote", "set-url", "origin", origin)
	gitActionOK(t, s.Fetch(ctx))
	if s.autoFetchPaused.Load() {
		t.Fatal("manual fetch did not resume")
	}
}
