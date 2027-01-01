package gitrepo

import (
	"errors"
	"path/filepath"
	"testing"

	"crude/internal/testgit"
)

func TestReviewedTagRecovery(t *testing.T) {
	_, ours, theirs := remoteFixture(t)
	ctx := t.Context()
	s := New(ours)
	remote := filepath.Join(t.TempDir(), "dépôt nu.git")
	testgit.Must(t, "", "init", "--bare", remote)
	gitLogRun(t, ours, "config", "remote.origin.pushurl", remote)
	const name = "sortie/été"
	const ref = "refs/tags/" + name
	gitLogRun(t, theirs, "tag", "-a", name, "-m", "évidence")
	gitLogRun(t, theirs, "tag", "plain")
	gitLogRun(t, theirs, "push", remote, "--tags")
	hash := gitLogRun(t, theirs, "rev-parse", ref)
	tip := gitLogRun(t, theirs, "rev-parse", "HEAD")
	tags, err := s.RemoteTags(ctx, "origin")
	gitActionOK(t, err)
	if len(tags) != 2 || tags[1] != (Tag{name, hash, tip}) || tags[0].Hash != tip || tags[0].Target != tip {
		t.Fatalf("tags: %+v", tags)
	}
	v, err := s.PreviewRemoteTagDelete(ctx, "origin", name)
	gitActionOK(t, err)
	d, err := s.DeleteRemoteTagRecoverable(ctx, v)
	gitActionOK(t, err)
	if d.Hash != hash || testgit.Run(t, remote, "show-ref", "--verify", ref) == nil || testgit.Run(t, ours, "show-ref", "--verify", ref) == nil || gitLogRun(t, ours, "rev-parse", d.RecoveryRef) != hash {
		t.Fatal("wrong remote recovery object")
	}
	gitLogRun(t, ours, "config", "remote.origin.pushurl", theirs)
	if err = s.RestoreDeletedTag(ctx, d); !errors.Is(err, ErrTagStale) {
		t.Fatal(err)
	}
	gitLogRun(t, ours, "config", "remote.origin.pushurl", remote)
	gitActionOK(t, s.RestoreDeletedTag(ctx, d))
	if gitLogRun(t, remote, "rev-parse", ref) != hash {
		t.Fatal("annotation lost")
	}
	gitLogRun(t, remote, "update-ref", ref, tip)
	if !errors.Is(s.RestoreDeletedTag(ctx, d), ErrTagStale) || gitLogRun(t, remote, "rev-parse", ref) != tip {
		t.Fatal("remote replacement overwritten")
	}
	gitLogRun(t, ours, "update-ref", ref, hash)
	local, e := s.DeleteLocalTagReviewed(ctx, tags[1])
	gitActionOK(t, e)
	gitLogRun(t, ours, "tag", name)
	if !errors.Is(s.RestoreDeletedTag(ctx, local), ErrTagStale) || gitLogRun(t, ours, "rev-parse", ref) == hash {
		t.Fatal("local replacement overwritten")
	}
	gitLogRun(t, ours, "tag", "-d", name)
	gitActionOK(t, s.RestoreDeletedTag(ctx, local))
	if gitLogRun(t, ours, "rev-parse", ref) != hash {
		t.Fatal("annotation lost locally")
	}
}
