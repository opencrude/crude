package gitrepo

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"crude/internal/testgit"
)

func TestRemoteTagDeletePinsObjectAndNamespace(t *testing.T) {
	origin, ours, _ := remoteFixture(t)
	ctx := t.Context()
	bare := filepath.Join(t.TempDir(), "push here.git")
	testgit.Must(t, "", "init", "--bare", bare)
	const tag = "release/one"
	const ref = "refs/tags/" + tag
	testgit.Must(t, ours, "config", "remote.origin.pushurl", bare)
	testgit.Must(t, ours, "tag", "-a", tag, "-m", "first")
	testgit.Must(t, ours, "push", "origin", ref, "HEAD:refs/heads/"+tag)
	first := gitSelectionOutput(t, bare, "rev-parse", ref)
	testgit.Must(t, ours, "tag", "-f", "-a", tag, "-m", "second")
	s := New(ours)
	preview, err := s.PreviewRemoteTagDelete(ctx, "origin", tag)
	if err != nil || preview.Hash != first || preview.PushURL != bare || preview.Token == "" {
		t.Fatalf("preview=%+v %v", preview, err)
	}
	if got := gitSelectionOutput(t, bare, "rev-parse", ref); got != first {
		t.Fatal("preview changed the remote")
	}
	local := gitSelectionOutput(t, ours, "rev-parse", ref)
	second := gitSelectionOutput(t, ours, "rev-parse", "HEAD")
	testgit.Must(t, bare, "update-ref", ref, second, first)
	if err := s.DeleteRemoteTag(ctx, preview); err == nil || !strings.Contains(err.Error(), "review the remote tags again") {
		t.Fatalf("moved tag: %v", err)
	}
	if got := gitSelectionOutput(t, bare, "rev-parse", ref); got != second {
		t.Fatal("deleted a replacement tag")
	}
	preview, err = s.PreviewRemoteTagDelete(ctx, "origin", tag)
	if err != nil {
		t.Fatal(err)
	}
	testgit.Must(t, ours, "config", "remote.origin.pushurl", origin)
	if err := s.DeleteRemoteTag(ctx, preview); err == nil {
		t.Fatal("changed destination accepted")
	}
	testgit.Must(t, ours, "config", "remote.origin.pushurl", bare)
	testgit.Must(t, ours, "config", "push.followTags", "true")
	if err := s.DeleteRemoteTag(ctx, preview); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteRemoteTag(ctx, preview); err == nil || !strings.Contains(err.Error(), "review the remote tags again") {
		t.Fatalf("missing tag: %v", err)
	}
	if testgit.Run(t, bare, "show-ref", "--verify", ref) == nil || gitSelectionOutput(t, bare, "rev-parse", "refs/heads/"+tag) != gitSelectionOutput(t, ours, "rev-parse", "HEAD") || gitSelectionOutput(t, ours, "rev-parse", ref) != local {
		t.Fatal("wrong namespace or local tag changed")
	}
}

// A hook moves the remote tag after Git advertised it. An explicit lease
// must still protect the replacement at the receiving end.
func TestRemoteTagDeleteRaceAtPush(t *testing.T) {
	bare, root, _ := remoteFixture(t)
	ctx := t.Context()
	s := New(root)
	testgit.Must(t, root, "tag", "-a", "race", "-m", "race")
	testgit.Must(t, root, "push", "origin", "refs/tags/race")
	v, err := s.PreviewRemoteTagDelete(ctx, "origin", "race")
	if err != nil {
		t.Fatal(err)
	}
	testgit.Must(t, root, "config", "core.hooksPath", ".git/hooks")
	hook := "#!/bin/sh\nset -eu\nunset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE\ngit --git-dir=\"$2\" update-ref refs/tags/race refs/heads/main\n"
	if err := os.WriteFile(filepath.Join(root, ".git", "hooks", "pre-push"), []byte(hook), 0755); err != nil {
		t.Fatal(err)
	}
	err = s.DeleteRemoteTag(ctx, v)
	if got := gitSelectionOutput(t, bare, "rev-parse", "refs/tags/race"); got != gitSelectionOutput(t, bare, "rev-parse", "refs/heads/main") {
		t.Fatal("replacement lost or hook did not run")
	}
	if err == nil || !strings.Contains(err.Error(), "review the remote tags again") || strings.Contains(err.Error(), "\n") {
		t.Fatalf("moving tag refusal: %v", err)
	}
}
