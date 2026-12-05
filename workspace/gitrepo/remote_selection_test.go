package gitrepo

import (
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"crude/internal/testgit"

	"crude/internal/gitplatform"
)

func gitSelectionOutput(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), "git", append(append(gitplatform.Args(), "-C", dir), args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestGitRemoteSelectionOnlyTouchesSelectedRemote(t *testing.T) {
	origin, ours, theirs := remoteFixture(t)
	ctx := t.Context()
	s := New(ours)
	mirror := filepath.Join(t.TempDir(), "selected remote.git")
	testgit.Must(t, "", "init", "--bare", "-b", "main", mirror)
	testgit.Must(t, theirs, "push", mirror, "HEAD:refs/heads/from-second")

	if err := s.AddRemote(ctx, "backup", origin); err != nil {
		t.Fatal(err)
	}
	if err := s.EditRemote(ctx, "backup", mirror); err != nil {
		t.Fatal(err)
	}
	backup, err := s.Remote(ctx, "backup")
	if err != nil || backup != (Remote{Name: "backup", FetchURL: mirror, PushURL: mirror}) {
		t.Fatalf("backup = %+v, %v", backup, err)
	}
	remotes, err := s.Remotes(ctx)
	if err != nil || len(remotes) != 2 || remotes[0] != backup || remotes[1].Name != "origin" || remotes[1].FetchURL != origin {
		t.Fatalf("remotes = %+v, %v", remotes, err)
	}

	before := gitSelectionOutput(t, ours, "rev-parse", "refs/remotes/origin/main")
	wanted := gitSelectionOutput(t, theirs, "rev-parse", "HEAD")
	if before == wanted {
		t.Fatal("fixture needs an unfetched origin commit")
	}
	if err := s.FetchRemote(ctx, "backup"); err != nil {
		t.Fatal(err)
	}
	if got := gitSelectionOutput(t, ours, "rev-parse", "refs/remotes/origin/main", "refs/remotes/backup/from-second"); got != before+"\n"+wanted {
		t.Fatalf("selected fetch updated wrong refs: %s", got)
	}

	// The current branch is divergent from the explicitly selected branch.
	// A fast-forward-only pull must not merge or inherit pull.rebase.
	oursBefore := gitSelectionOutput(t, ours, "rev-parse", "HEAD")
	testgit.Must(t, ours, "config", "pull.rebase", "true")
	if _, err := s.PullRemote(ctx, "backup", "from-second", PullFastForward); err == nil {
		t.Fatal("fast-forward-only pull accepted divergence")
	}
	if got := gitSelectionOutput(t, ours, "rev-parse", "HEAD"); got != oursBefore {
		t.Fatalf("fast-forward-only pull moved HEAD: %s", got)
	}
	testgit.Must(t, ours, "config", "pull.ff", "only")
	conflicts, err := s.PullRemote(ctx, "backup", "from-second", PullMerge)
	if err != nil || len(conflicts.Conflicts) != 1 || conflicts.Conflicts[0] != "app.txt" {
		t.Fatalf("merge pull = %+v, %v", conflicts, err)
	}
	if got := gitSelectionOutput(t, ours, "rev-parse", "MERGE_HEAD"); got != wanted {
		t.Fatalf("merge pulled wrong commit: %s", got)
	}
	if err := s.AbortOperation(ctx); err != nil {
		t.Fatal(err)
	}
	conflicts, err = s.PullRemote(ctx, "backup", "from-second", PullRebase)
	if err != nil || len(conflicts.Conflicts) != 1 || conflicts.Summary != "Rebase stopped with conflicts" {
		t.Fatalf("rebase pull = %+v, %v", conflicts, err)
	}
	if err := s.AbortOperation(ctx); err != nil {
		t.Fatal(err)
	}
	if got := gitSelectionOutput(t, ours, "config", "--get", "branch.main.remote"); got != "origin" {
		t.Fatalf("selected pull changed the upstream: %s", got)
	}

	if err := s.RemoveRemote(ctx, "backup"); err != nil {
		t.Fatal(err)
	}
	remotes, err = s.Remotes(ctx)
	if err != nil || len(remotes) != 1 || remotes[0].Name != "origin" {
		t.Fatalf("remotes after remove = %+v, %v", remotes, err)
	}
	if err := testgit.Run(t, ours, "show-ref", "--verify", "refs/remotes/backup/from-second"); err == nil {
		t.Fatal("removed remote left its tracking ref")
	}
	if got := gitSelectionOutput(t, mirror, "rev-parse", "refs/heads/from-second"); got != wanted {
		t.Fatalf("remote removal changed the remote repository: %s", got)
	}
}

func TestGitPushReviewedRejectsStalePreviewAndUsesExactDestination(t *testing.T) {
	origin, ours, _ := remoteFixture(t)
	ctx := t.Context()
	s := New(ours)
	mirror := filepath.Join(t.TempDir(), "push target.git")
	testgit.Must(t, "", "init", "--bare", mirror)
	if err := s.AddRemote(ctx, "backup", origin); err != nil {
		t.Fatal(err)
	}
	preview := func() PushPreview {
		t.Helper()
		p, err := s.PreviewPush(ctx, "backup", "publish/feature", true)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	oldURL := preview()
	testgit.Must(t, ours, "config", "remote.backup.pushurl", mirror)
	if err := s.PushReviewed(ctx, oldURL); !errors.Is(err, ErrPushPreviewStale) {
		t.Fatalf("changed push URL = %v", err)
	}
	beforeCommit := preview()
	testgit.Must(t, ours, "commit", "--allow-empty", "-m", "new commit")
	if err := s.PushReviewed(ctx, beforeCommit); !errors.Is(err, ErrPushPreviewStale) {
		t.Fatalf("changed HEAD = %v", err)
	}
	beforeCheckout := preview()
	testgit.Must(t, ours, "switch", "-c", "other")
	if err := s.PushReviewed(ctx, beforeCheckout); !errors.Is(err, ErrPushPreviewStale) {
		t.Fatalf("changed branch at the same HEAD = %v", err)
	}
	valid := preview()
	tampered := valid
	tampered.Branch = "main"
	if err := s.PushReviewed(ctx, tampered); !errors.Is(err, ErrPushPreviewStale) {
		t.Fatalf("changed request = %v", err)
	}
	if err := New(ours).PushReviewed(ctx, valid); !errors.Is(err, ErrPushPreviewStale) {
		t.Fatalf("changed service = %v", err)
	}
	if err := testgit.Run(t, origin, "show-ref", "--verify", "refs/heads/publish/feature"); err == nil {
		t.Fatal("stale preview wrote the origin")
	}
	if err := testgit.Run(t, mirror, "show-ref"); err == nil {
		t.Fatal("stale preview wrote the selected remote")
	}
	if valid.PushURL != mirror || valid.Head != gitSelectionOutput(t, ours, "rev-parse", "HEAD") || valid.LocalBranch != "other" {
		t.Fatalf("push preview = %+v", valid)
	}
	testgit.Must(t, ours, "config", "push.followTags", "true")
	testgit.Must(t, ours, "tag", "-a", "extra", "-m", "not in the preview")
	testgit.Must(t, ours, "config", "remote.backup.push", "+refs/heads/*:refs/heads/*")
	if err := s.PushReviewed(ctx, valid); err != nil {
		t.Fatal(err)
	}
	if got := gitSelectionOutput(t, mirror, "show-ref"); got != valid.Head+" refs/heads/publish/feature" {
		t.Fatalf("push did not publish exactly the reviewed ref: %s", got)
	}
	if got := gitSelectionOutput(t, ours, "rev-parse", "--abbrev-ref", "@{upstream}"); got != "backup/publish/feature" {
		t.Fatalf("configured upstream = %s", got)
	}
	testgit.Must(t, ours, "switch", "-c", "diverged", "refs/remotes/origin/main")
	testgit.Must(t, ours, "commit", "--allow-empty", "-m", "diverged")
	rejected := preview()
	if err := s.PushReviewed(ctx, rejected); !errors.Is(err, ErrPushBehind) {
		t.Fatalf("non-fast-forward push = %v", err)
	}
	if got := gitSelectionOutput(t, mirror, "rev-parse", "refs/heads/publish/feature"); got != valid.Head {
		t.Fatalf("non-fast-forward push moved remote HEAD: %s", got)
	}
}

func TestGitRemoteSelectionRejectsAmbiguousTargets(t *testing.T) {
	origin, ours, _ := remoteFixture(t)
	s := New(ours)
	ctx := t.Context()
	if err := s.FetchRemote(ctx, origin); err == nil {
		t.Fatal("selected fetch accepted a path instead of a configured remote name")
	}
	testgit.Must(t, ours, "config", "remotes.origin", "unconfigured")
	if err := s.FetchRemote(ctx, "origin"); err == nil || !strings.Contains(err.Error(), "remote group") {
		t.Fatalf("selected fetch resolved a configured remote group: %v", err)
	}
	if _, err := s.PullRemote(ctx, "origin", "main:refs/heads/other", PullMerge); err == nil {
		t.Fatal("selected pull accepted a refspec instead of a branch name")
	}
	if _, err := s.PreviewPush(ctx, "origin", "HEAD", false); err == nil {
		t.Fatal("push preview accepted HEAD as a destination branch")
	}
	testgit.Must(t, ours, "config", "--add", "remote.origin.pushurl", origin)
	testgit.Must(t, ours, "config", "--add", "remote.origin.pushurl", "https://example.test/another.git")
	if _, err := s.PreviewPush(ctx, "origin", "main", false); err == nil {
		t.Fatal("push preview accepted a remote that writes to multiple endpoints")
	}
}
