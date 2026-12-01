package workspace

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"crude/workspace/document"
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
	writeFile(t, isolated, "base\n")
	writeFile(t, binaryFile, "\x00\x01original\n")
	gitMust(t, root, "add", "--", binaryName, "isolated.txt")
	gitMust(t, root, "commit", "-m", "add other paths")
	writeFile(t, file, "first\nstaged\nlast\n")
	gitMust(t, root, "add", "--", name)
	writeFile(t, file, "first\nworking\nlast\n")
	writeFile(t, binaryFile, "\x00\xffworking\n")
	writeFile(t, isolated, "unselected\n")
	untracked := filepath.Join(root, "untracked.txt")
	writeFile(t, untracked, "untouched\n")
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
	view, err := PreviewGitShelfAt(ctx, git, store, []string{name, binaryName})
	if err != nil || !slices.Equal(view.Paths, []string{binaryName, name}) {
		t.Fatalf("preview = %+v, %v", view, err)
	}
	id, err := CreateGitShelfAt(ctx, git, store, nil, "Working edits", view)
	if err != nil || id == "" {
		t.Fatalf("create = %q, %v", id, err)
	}
	assertNativeGitFile(t, file, "first\nstaged\nlast\n")
	assertNativeGitFile(t, binaryFile, "\x00\x01original\n")
	assertNativeGitFile(t, isolated, "unselected\n")
	assertNativeGitFile(t, untracked, "untouched\n")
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
	shelves, err := ListGitShelvesAt(ctx, git, reopened)
	if err != nil || len(shelves) != 1 || shelves[0].ID != id || shelves[0].Name != "Working edits" {
		t.Fatalf("reopened shelves = %+v, %v", shelves, err)
	}
	nested := filepath.Join(root, "nested")
	if err := os.Mkdir(nested, 0700); err != nil {
		t.Fatal(err)
	}
	gitMust(t, nested, "init", "-b", "main")
	other, err := git.Repository(nested)
	if err != nil {
		t.Fatal(err)
	}
	if shelves, err := ListGitShelvesAt(ctx, other, reopened); err != nil || len(shelves) != 0 {
		t.Fatalf("other shelves = %+v, %v", shelves, err)
	}
	if _, err := PreviewGitUnshelfAt(ctx, other, reopened, id); err == nil {
		t.Fatal("other repository accepted shelf")
	}
	restore, err := PreviewGitUnshelfAt(ctx, git, reopened, id)
	if err != nil {
		t.Fatal(err)
	}
	if safety, err := RestoreGitShelfAt(ctx, git, reopened, nil, restore); err != nil || safety == "" {
		t.Fatalf("restore = %q, %v", safety, err)
	}
	assertNativeGitFile(t, file, "first\nworking\nlast\n")
	assertNativeGitFile(t, binaryFile, "\x00\xffworking\n")
	if !bytes.Equal(index, readIndex()) {
		t.Fatal("restore rewrote index")
	}
	if shelves, err := ListGitShelvesAt(ctx, git, reopened); err != nil || len(shelves) != 1 || shelves[0].ID != id {
		t.Fatalf("restore consumed shelf: %+v, %v", shelves, err)
	}
	if _, err := PreviewGitUnshelfAt(ctx, git, reopened, id); err == nil {
		t.Fatal("restore would overwrite working edits")
	}
}

func TestGitShelfLeavesDiskAloneWhenSaveOrDocumentCheckFails(t *testing.T) {
	root, git := nativeGitFixture(t)
	ctx := t.Context()
	name := "file with space.txt"
	path := filepath.Join(root, name)
	writeFile(t, path, "working edit\n")
	store, err := localhistory.Open(filepath.Join(t.TempDir(), "history"), root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	view, err := PreviewGitShelfAt(ctx, git, store, []string{name})
	if err != nil {
		t.Fatal(err)
	}
	saves, lsp := NewDocumentSaveService(), NewLSPManager(nil)
	documents := NewDocumentService(root, saves, lsp)
	t.Cleanup(func() { documents.Close(); lsp.Close(); saves.Close() })
	owner := document.Owner{ClientID: "reader", Epoch: 1}
	snap, err := documents.Open(owner, name)
	if err != nil {
		t.Fatal(err)
	}
	edit := documentEdit(t, documents, owner, snap.ID, "unsaved", snap.Revision, 0, 0, "unsaved\n")
	if id, err := CreateGitShelfAt(ctx, git, store, documents, "Dirty document", view); err == nil || id != "" {
		t.Fatalf("shelf with unsaved edits = %q, %v", id, err)
	}
	documentText(t, documents, snap.ID, "unsaved\nworking edit\n")
	assertNativeGitFile(t, path, "working edit\n")
	if _, err := documents.Undo(owner, snap.ID, "undo", edit.Revision); err != nil {
		t.Fatal(err)
	}
	blocked := filepath.Dir(gitShelfFolder(store, root))
	writeFile(t, blocked, "not a directory")
	if id, err := CreateGitShelfAt(ctx, git, store, documents, "Unavailable shelf storage", view); err == nil || id != "" {
		t.Fatalf("shelf on storage failure = %q, %v", id, err)
	}
	assertNativeGitFile(t, path, "working edit\n")
	documentText(t, documents, snap.ID, "working edit\n")
}

func TestGitShelfRejectsStaleAndUnsafeSelections(t *testing.T) {
	root, git := nativeGitFixture(t)
	ctx := t.Context()
	name := "file with space.txt"
	file := filepath.Join(root, name)
	writeFile(t, file, "reviewed change\n")
	store, err := localhistory.Open(filepath.Join(t.TempDir(), "history"), root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	writeFile(t, filepath.Join(root, "untracked.txt"), "untracked\n")
	for _, selection := range [][]string{nil, {name, name}, {"untracked.txt"}, {".git/config"}, {"../outside"}, {":"}} {
		if _, err := PreviewGitShelfAt(ctx, git, store, selection); err == nil {
			t.Fatalf("accepted %q", selection)
		}
	}
	view, err := PreviewGitShelfAt(ctx, git, store, []string{name})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, file, "later change\n")
	if id, err := CreateGitShelfAt(ctx, git, store, nil, "Stale", view); !errors.Is(err, ErrGitReviewStale) || id != "" {
		t.Fatalf("stale shelf = %q, %v", id, err)
	}
	assertNativeGitFile(t, file, "later change\n")
	if shelves, err := ListGitShelvesAt(ctx, git, store); err != nil || len(shelves) != 0 {
		t.Fatalf("stale request saved shelf: %+v, %v", shelves, err)
	}
	if _, err := PreviewGitShelfAt(ctx, git, nil, []string{name}); err == nil {
		t.Fatal("shelving without Local History accepted")
	}
	writeFile(t, filepath.Join(root, ".gitattributes"), "*.txt filter=shelf\n")
	gitMust(t, root, "config", "filter.shelf.smudge", "must-not-run")
	if _, err := PreviewGitShelfAt(ctx, git, store, []string{name}); err == nil {
		t.Fatal("external filter accepted")
	}
}
