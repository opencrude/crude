package workspace

import (
	"os"
	"path/filepath"
	"testing"
)

func TestGitCommitMessageSeedUsesTemplateAndProtectsHostFiles(t *testing.T) {
	root := gitLogFixture(t)
	service := NewGitService(root)
	if got, err := service.CommitMessageSeed(t.Context()); err != nil || got != "" {
		t.Fatalf("blank seed %q, %v", got, err)
	}
	if err := os.WriteFile(filepath.Join(root, "template"), []byte("Subject\r\n\r\nWhy:\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gitLogRun(t, root, "config", "commit.template", "template")
	if got, err := service.CommitMessageSeed(t.Context()); err != nil || got != "Subject\n\nWhy:\n" {
		t.Fatalf("template %q, %v", got, err)
	}
	outside := filepath.Join(t.TempDir(), "private")
	if err := os.WriteFile(outside, []byte("outside worktree"), 0600); err != nil {
		t.Fatal(err)
	}
	gitLogRun(t, root, "config", "commit.template", outside)
	if got, err := service.CommitMessageSeed(t.Context()); err == nil || got != "" {
		t.Fatalf("local config read an external file: %q, %v", got, err)
	}
}
