package workspace

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestGitReviewedCommitHooksAndSSHSigning(t *testing.T) {
	root := gitLogFixture(t)
	gitLogCommit(t, root, "A", "2024-01-01", "initial", "tracked")
	hook := filepath.Join(root, ".git", "hooks", "pre-commit")
	if err := os.MkdirAll(filepath.Dir(hook), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	service := NewGitService(root)
	commit := func(o GitCommitOptions) error {
		t.Helper()
		review, err := service.ReviewCommit(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return service.CommitReviewed(t.Context(), []string{"tracked"}, "reviewed", review.Fingerprint, o)
	}
	stage := func(content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, "tracked"), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		gitLogRun(t, root, "add", "tracked")
	}
	stage("next\n")
	if err := commit(GitCommitOptions{}); err == nil {
		t.Fatal("commit ignored pre-commit hook by default")
	}
	if err := commit(GitCommitOptions{SkipHooks: true}); err != nil {
		t.Fatal(err)
	}
	stage("signed\n")
	if err := commit(GitCommitOptions{}); err == nil {
		t.Fatal("skipping hooks changed repository defaults")
	}
	ssh, err := exec.LookPath("ssh-keygen")
	if err != nil {
		t.Skip("no ssh-keygen for signing fixture")
	}
	key := filepath.Join(t.TempDir(), "signing")
	if out, err := exec.CommandContext(t.Context(), ssh, "-q", "-t", "ed25519", "-N", "", "-f", key).CombinedOutput(); err != nil {
		t.Fatalf("test key: %s: %v", out, err)
	}
	if err := commit(GitCommitOptions{SkipHooks: true, SigningFormat: "ssh", SigningKey: key}); err != nil {
		t.Fatal(err)
	}
	if object := gitLogRun(t, root, "cat-file", "-p", "HEAD"); !strings.Contains(object, "-----BEGIN SSH SIGNATURE-----") {
		t.Fatal("commit does not contain its SSH signature")
	}
}
