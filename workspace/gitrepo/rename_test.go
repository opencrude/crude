package gitrepo

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Git reports a moved file as one renamed file after it is staged. Staging,
// unstaging and committing treat both names as one change.
func TestMovedFileIsOneChange(t *testing.T) {
	root := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", root, "-c", "user.name=T", "-c", "user.email=t@example.test"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("init")
	run("config", "user.name", "T")
	run("config", "user.email", "t@example.test")
	if err := os.WriteFile(filepath.Join(root, "old.txt"), []byte(strings.Repeat("line\n", 20)), 0o600); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("commit", "-m", "first")
	if err := os.Rename(filepath.Join(root, "old.txt"), filepath.Join(root, "new.txt")); err != nil {
		t.Fatal(err)
	}
	service := New(root)
	if err := service.Stage(t.Context(), "old.txt", "new.txt"); err != nil {
		t.Fatal(err)
	}
	if got := run("status", "--porcelain"); got != "R  old.txt -> new.txt" {
		t.Fatalf("staged: %q", got)
	}
	if err := service.Unstage(t.Context(), "new.txt"); err != nil {
		t.Fatal(err)
	}
	if got := run("diff", "--cached", "--name-only"); got != "" {
		t.Errorf("Unstage left %q staged", got)
	}
	if err := service.Stage(t.Context(), "old.txt", "new.txt"); err != nil {
		t.Fatal(err)
	}
	if err := service.CommitStaged(t.Context(), []string{"new.txt", "old.txt", "other.txt"}, "wrong"); err == nil {
		t.Error("a commit took a set that is not staged")
	}
	if err := service.CommitStaged(t.Context(), []string{"new.txt", "old.txt"}, "move"); err != nil {
		t.Errorf("both names: %v", err)
	}
	if got := run("status", "--porcelain"); got != "" {
		t.Errorf("after the commit: %q", got)
	}
}
