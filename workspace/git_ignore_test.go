package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestGitIgnoreMatchesOnlySelectedFile(t *testing.T) {
	root := gitLogFixture(t)
	sub := filepath.Join(root, "log")
	if err := os.Mkdir(sub, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name, value string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(sub, name), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(".gitignore", "# previous\r\n")
	write("[1] bill.txt", "keep")
	write("1 bill.txt", "neighbor")
	s := NewGitService(root)
	v, err := s.PreviewIgnore(t.Context(), "log/[1] bill.txt")
	if err != nil {
		t.Fatal(err)
	}
	write(".gitignore", "# later\r\n")
	if err := ApplyGitIgnore(t.Context(), s, nil, v); !errors.Is(err, ErrGitReviewStale) {
		t.Fatalf("stale edit: %v", err)
	}
	v, err = s.PreviewIgnore(t.Context(), v.Path)
	if err != nil {
		t.Fatal(err)
	}
	if v.IgnoreFile != "log/.gitignore" {
		t.Fatal(v)
	}
	if err := ApplyGitIgnore(t.Context(), s, nil, v); err != nil {
		t.Fatal(err)
	}
	if got := gitLogRun(t, root, "ls-files", "--others", "--exclude-standard", "--", "log"); got != "log/.gitignore\nlog/1 bill.txt" {
		t.Fatal(got)
	}
	if data, err := os.ReadFile(filepath.Join(sub, ".gitignore")); err != nil || string(data) != "# later\r\n/\\[1\\]\\ bill.txt\r\n" {
		t.Fatalf("rules = %q: %v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(sub, "[1] bill.txt")); err != nil || string(data) != "keep" {
		t.Fatal("ignored data changed")
	}
}
