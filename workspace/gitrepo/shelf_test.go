package gitrepo

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"crude/internal/testgit"

	"crude/workspace/localhistory"
)

func TestGitShelfRoundTripPreservesIndexAndOtherChanges(t *testing.T) {
	root, git := nativeGitFixture(t)
	ctx := t.Context()
	name := "file with space.txt"
	file := filepath.Join(root, name)
	binaryName := "data.bin"
	binaryFile := filepath.Join(root, binaryName)
	isolated := filepath.Join(root, "isolated.txt")
	testgit.Write(t, isolated, "base\n")
	testgit.Write(t, binaryFile, "\x00\x01original\n")
	testgit.Must(t, root, "add", "--", binaryName, "isolated.txt")
	testgit.Must(t, root, "commit", "-m", "add other paths")
	testgit.Write(t, file, "first\nstaged\nlast\n")
	testgit.Must(t, root, "add", "--", name)
	testgit.Write(t, file, "first\nworking\nlast\n")
	testgit.Write(t, binaryFile, "\x00\xffworking\n")
	testgit.Write(t, isolated, "unselected\n")
	untracked := filepath.Join(root, "untracked.txt")
	testgit.Write(t, untracked, "untouched\n")
	indexPath := filepath.Join(root, ".git", "index")
	readIndex := func() []byte {
		t.Helper()
		data, err := os.ReadFile(indexPath)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	index := readIndex()
	history := filepath.Join(t.TempDir(), "history")
	store, err := localhistory.Open(history, root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	view, err := PreviewShelf(ctx, git, store, []string{name, binaryName})
	if err != nil || !slices.Equal(view.Paths, []string{binaryName, name}) {
		t.Fatalf("preview = %+v, %v", view, err)
	}
	id, err := CreateShelf(ctx, git, store, nil, "Working edits", view)
	if err != nil || id == "" {
		t.Fatalf("create = %q, %v", id, err)
	}
	testgit.AssertFile(t, file, "first\nstaged\nlast\n")
	testgit.AssertFile(t, binaryFile, "\x00\x01original\n")
	testgit.AssertFile(t, isolated, "unselected\n")
	testgit.AssertFile(t, untracked, "untouched\n")
	if !bytes.Equal(index, readIndex()) {
		t.Fatal("shelving rewrote index")
	}
	retained, err := store.LoadRetainedSnapshot(ctx, "git-shelf-"+id)
	if err != nil || !slices.Equal(retained.ScopePaths, view.Paths) {
		t.Fatalf("retained paths = %v, %v", retained.ScopePaths, err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := localhistory.Open(history, root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	shelves, err := ListShelves(ctx, git, reopened)
	if err != nil || len(shelves) != 1 || shelves[0].ID != id || shelves[0].Name != "Working edits" {
		t.Fatalf("reopened shelves = %+v, %v", shelves, err)
	}
	nested := filepath.Join(root, "nested")
	if err := os.Mkdir(nested, 0700); err != nil {
		t.Fatal(err)
	}
	testgit.Must(t, nested, "init", "-b", "main")
	other, err := git.Repository(nested)
	if err != nil {
		t.Fatal(err)
	}
	if shelves, err := ListShelves(ctx, other, reopened); err != nil || len(shelves) != 0 {
		t.Fatalf("other shelves = %+v, %v", shelves, err)
	}
	if _, err := PreviewUnshelf(ctx, other, reopened, id); err == nil {
		t.Fatal("other repository accepted shelf")
	}
	restore, err := PreviewUnshelf(ctx, git, reopened, id)
	if err != nil {
		t.Fatal(err)
	}
	if safety, err := RestoreShelf(ctx, git, reopened, nil, restore); err != nil || safety == "" {
		t.Fatalf("restore = %q, %v", safety, err)
	}
	testgit.AssertFile(t, file, "first\nworking\nlast\n")
	testgit.AssertFile(t, binaryFile, "\x00\xffworking\n")
	if !bytes.Equal(index, readIndex()) {
		t.Fatal("restore rewrote index")
	}
	if shelves, err := ListShelves(ctx, git, reopened); err != nil || len(shelves) != 1 || shelves[0].ID != id {
		t.Fatalf("restore consumed shelf: %+v, %v", shelves, err)
	}
	if _, err := PreviewUnshelf(ctx, git, reopened, id); err == nil {
		t.Fatal("restore would overwrite working edits")
	}
}

func TestGitShelfRejectsStaleAndUnsafeSelections(t *testing.T) {
	root, git := nativeGitFixture(t)
	ctx := t.Context()
	name := "file with space.txt"
	file := filepath.Join(root, name)
	testgit.Write(t, file, "reviewed change\n")
	store, err := localhistory.Open(filepath.Join(t.TempDir(), "history"), root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	testgit.Write(t, filepath.Join(root, "untracked.txt"), "untracked\n")
	for _, selection := range [][]string{nil, {name, name}, {"untracked.txt"}, {".git/config"}, {"../outside"}, {":"}} {
		if _, err := PreviewShelf(ctx, git, store, selection); err == nil {
			t.Fatalf("accepted %q", selection)
		}
	}
	view, err := PreviewShelf(ctx, git, store, []string{name})
	if err != nil {
		t.Fatal(err)
	}
	testgit.Write(t, file, "later change\n")
	if id, err := CreateShelf(ctx, git, store, nil, "Stale", view); !errors.Is(err, ErrReviewStale) || id != "" {
		t.Fatalf("stale shelf = %q, %v", id, err)
	}
	testgit.AssertFile(t, file, "later change\n")
	if shelves, err := ListShelves(ctx, git, store); err != nil || len(shelves) != 0 {
		t.Fatalf("stale request saved shelf: %+v, %v", shelves, err)
	}
	if _, err := PreviewShelf(ctx, git, nil, []string{name}); err == nil {
		t.Fatal("shelving without Local History accepted")
	}
	testgit.Write(t, filepath.Join(root, ".gitattributes"), "*.txt filter=shelf\n")
	testgit.Must(t, root, "config", "filter.shelf.smudge", "must-not-run")
	if _, err := PreviewShelf(ctx, git, store, []string{name}); err == nil {
		t.Fatal("external filter accepted")
	}
}

func TestGitShelfLeavesDiskAloneWhenStorageFails(t *testing.T) {
	root, git := nativeGitFixture(t)
	ctx := t.Context()
	name := "file with space.txt"
	path := filepath.Join(root, name)
	testgit.Write(t, path, "working edit\n")
	store, err := localhistory.Open(filepath.Join(t.TempDir(), "history"), root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	view, err := PreviewShelf(ctx, git, store, []string{name})
	if err != nil {
		t.Fatal(err)
	}
	blocked := filepath.Dir(gitShelfFolder(store, root))
	testgit.Write(t, blocked, "not a directory")
	if id, err := CreateShelf(ctx, git, store, nil, "Unavailable shelf storage", view); err == nil || id != "" {
		t.Fatalf("shelf on storage failure = %q, %v", id, err)
	}
	testgit.AssertFile(t, path, "working edit\n")
}
