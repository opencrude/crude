package gitrepo

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorktreeIncludeSelection(t *testing.T) {
	root := gitLogFixture(t)
	ctx := t.Context()
	s := New(root)
	dir := filepath.Join(t.TempDir(), "projet lié")
	write := func(name, value string) {
		t.Helper()
		p := filepath.Join(root, name)
		gitActionOK(t, os.MkdirAll(filepath.Dir(p), 0755))
		gitActionOK(t, os.WriteFile(p, []byte(value), 0600))
	}
	writeGitLineHistoryFile(t, root, ".gitignore", "cache/\n*.local\n", "ignore")
	write(".worktreeinclude", "# sample\n/cache/**\n!cache/no\n*.local\nother\n../outside\n")
	write("cache/été file", "abc")
	write("cache/no", "not selected")
	write("dir/one.local", "1234")
	write("other", "untracked")
	preview := func(l WorktreeIncludeLimits) (WorktreeIncludePreview, error) {
		return s.PreviewWorktreeInclude(ctx, "topic", dir, l, nil)
	}
	for _, l := range []WorktreeIncludeLimits{{Files: 1}, {Bytes: 6}} {
		if _, e := preview(l); !errors.Is(e, ErrIncludeLimit) {
			t.Fatal(e)
		}
	}
	v, e := preview(WorktreeIncludeLimits{})
	gitActionOK(t, e)
	if v.Count != 2 || v.Bytes != 7 {
		t.Fatalf("selection %+v", v)
	}
	write("dir/one.local", "abcd")
	if _, e = s.CreateWorktreeWithIncludes(ctx, v); !errors.Is(e, ErrIncludeStale) {
		t.Fatal(e)
	}
	if _, e = os.Lstat(dir); !errors.Is(e, os.ErrNotExist) {
		t.Fatal("created stale checkout")
	}
	v, e = preview(WorktreeIncludeLimits{})
	gitActionOK(t, e)
	row, e := s.CreateWorktreeWithIncludes(ctx, v)
	gitActionOK(t, e)
	if row.Path != dir || row.Head != v.Head {
		t.Fatal(row)
	}
	for name, expected := range map[string]string{"cache/été file": "abc", "dir/one.local": "abcd"} {
		data, e := os.ReadFile(filepath.Join(dir, name))
		gitActionOK(t, e)
		if string(data) != expected {
			t.Fatal(name)
		}
	}
	for _, name := range []string{"cache/no", "other", ".worktreeinclude"} {
		if _, e = os.Lstat(filepath.Join(dir, name)); !errors.Is(e, os.ErrNotExist) {
			t.Fatal(name)
		}
	}
}
func TestWorktreeIncludeEmpty(t *testing.T) {
	root := gitLogFixture(t)
	ctx := t.Context()
	s := New(root)
	gitLogCommit(t, root, "Ana", "2024-01-01", "first", "file")
	v, e := s.PreviewWorktreeInclude(ctx, "other", filepath.Join(root, "work tree"), WorktreeIncludeLimits{}, nil)
	gitActionOK(t, e)
	altered := v
	altered.Setup = []string{"git", "status"}
	if _, err := s.CreateWorktreeWithIncludes(ctx, altered); !errors.Is(err, ErrIncludeStale) {
		t.Fatalf("unreviewed setup accepted: %v", err)
	}
	if v.Count != 0 || len(v.Files) != 0 || v.Token == "" {
		t.Fatal(v)
	}
	_, e = s.CreateWorktreeWithIncludes(ctx, v)
	gitActionOK(t, e)
}
func TestWorktreeIncludeLinks(t *testing.T) {
	root := gitLogFixture(t)
	ctx := t.Context()
	s := New(root)
	outside := t.TempDir()
	dest := filepath.Join(t.TempDir(), "next")
	writeGitLineHistoryFile(t, root, ".gitignore", "*.local\n", "ignore")
	secret := filepath.Join(outside, "private")
	gitActionOK(t, os.WriteFile(secret, []byte("private"), 0600))
	gitActionOK(t, os.WriteFile(filepath.Join(root, ".worktreeinclude"), []byte("*.local\n"), 0600))
	if err := os.Symlink(secret, filepath.Join(root, "bad.local")); err != nil {
		t.Skip(err)
	}
	if _, err := s.PreviewWorktreeInclude(ctx, "other", dest, WorktreeIncludeLimits{}, nil); !errors.Is(err, ErrIncludePath) {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Skip(err)
	}
	r, err := os.OpenRoot(root)
	gitActionOK(t, err)
	defer r.Close()
	if _, _, err = includeParent(r, "escape/data", true); !errors.Is(err, ErrIncludePath) {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(secret); err != nil || strings.TrimSpace(string(data)) != "private" {
		t.Fatal("external data changed")
	}
}
