// Package testgit creates real repositories for cross-owner tests.
package testgit

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Run runs a native Git fixture command and reports its diagnostics on failure.
func Run(t testing.TB, dir string, args ...string) error {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Logf("git %s: %s", strings.Join(args, " "), strings.TrimSpace(string(out)))
		return err
	}
	return nil
}

// Must runs a fixture command with an explicit identity and default branch.
func Must(t testing.TB, dir string, args ...string) {
	t.Helper()
	options := []string{"-c", "user.name=T", "-c", "user.email=t@example.test", "-c", "init.defaultBranch=main"}
	if err := Run(t, dir, append(options, args...)...); err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
}

// Write writes exact bytes for a native Git fixture.
func Write(t testing.TB, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// AssertFile checks the exact bytes on disk, not a decoded Git projection.
func AssertFile(t testing.TB, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if string(got) != want || err != nil {
		t.Fatalf("%s = %q, %v; want %q", path, got, err, want)
	}
}

// Seed creates a clean checkout with a tracked file whose name contains spaces.
func Seed(t testing.TB) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	Must(t, root, "init", "-b", "main")
	Must(t, root, "config", "core.autocrlf", "false")
	Write(t, filepath.Join(root, "file with space.txt"), "first\nold\nlast\n")
	Must(t, root, "add", ".")
	Must(t, root, "commit", "-m", "base")
	return root
}
