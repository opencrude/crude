package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"crude/workspace/docsave"
	"crude/workspace/langserver"
	"crude/workspace/livedoc"

	"crude/internal/testgit"
	"crude/workspace/document"
	"crude/workspace/gitrepo"
	"crude/workspace/localhistory"
)

func documentRepositoryFixture(t *testing.T) (string, *gitrepo.Service) {
	t.Helper()
	root := testgit.Seed(t)
	return root, gitrepo.New(root)
}

func TestGitNativePatchPreservesAcceptedUnsavedText(t *testing.T) {
	root, service := documentRepositoryFixture(t)
	name := "file with space.txt"
	path := filepath.Join(root, name)
	testgit.Write(t, path, "first\nnew\nlast\n")
	patch, err := service.ExportPatch(t.Context(), gitrepo.AreaWorking)
	if err != nil {
		t.Fatal(err)
	}
	testgit.Write(t, path, "first\nold\nlast\n")
	saves, lsp := docsave.New(), langserver.New(nil)
	documents := livedoc.New(root, saves, lsp)
	t.Cleanup(func() { documents.Close(); lsp.Close(); saves.Close() })
	owner := document.Owner{ClientID: "reader", Epoch: 1}
	snap, err := documents.Open(owner, name)
	if err != nil {
		t.Fatal(err)
	}
	edit := documentEdit(t, documents, owner, snap.ID, "unsaved", snap.Revision, 0, 0, "unsaved\n")
	store, err := localhistory.Open(filepath.Join(t.TempDir(), "history"), root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if id, err := gitrepo.ApplyPatch(t.Context(), service, store, documents.HistoryMutationGuard(), patch); err == nil || id != "" {
		t.Fatalf("apply with accepted unsaved text = %q, %v", id, err)
	}
	documentText(t, documents, snap.ID, "unsaved\nfirst\nold\nlast\n")
	testgit.AssertFile(t, path, "first\nold\nlast\n")
	if _, err := documents.Undo(owner, snap.ID, "undo", edit.Revision); err != nil {
		t.Fatal(err)
	}
	if _, err := gitrepo.ApplyPatch(t.Context(), service, store, documents.HistoryMutationGuard(), patch); err != nil {
		t.Fatal(err)
	}
	documentText(t, documents, snap.ID, "first\nnew\nlast\n")
}

func TestGitShelfLeavesDiskAloneWhenDocumentCheckFails(t *testing.T) {
	root, git := documentRepositoryFixture(t)
	ctx := t.Context()
	name := "file with space.txt"
	path := filepath.Join(root, name)
	testgit.Write(t, path, "working edit\n")
	store, err := localhistory.Open(filepath.Join(t.TempDir(), "history"), root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	view, err := gitrepo.PreviewShelf(ctx, git, store, []string{name})
	if err != nil {
		t.Fatal(err)
	}
	saves, lsp := docsave.New(), langserver.New(nil)
	documents := livedoc.New(root, saves, lsp)
	t.Cleanup(func() { documents.Close(); lsp.Close(); saves.Close() })
	owner := document.Owner{ClientID: "reader", Epoch: 1}
	snap, err := documents.Open(owner, name)
	if err != nil {
		t.Fatal(err)
	}
	edit := documentEdit(t, documents, owner, snap.ID, "unsaved", snap.Revision, 0, 0, "unsaved\n")
	if id, err := gitrepo.CreateShelf(ctx, git, store, documents.HistoryMutationGuard(), "Dirty document", view); err == nil || id != "" {
		t.Fatalf("shelf with unsaved edits = %q, %v", id, err)
	}
	documentText(t, documents, snap.ID, "unsaved\nworking edit\n")
	testgit.AssertFile(t, path, "working edit\n")
	if _, err := documents.Undo(owner, snap.ID, "undo", edit.Revision); err != nil {
		t.Fatal(err)
	}
	if _, err := gitrepo.CreateShelf(ctx, git, store, documents.HistoryMutationGuard(), "Saved document", view); err != nil {
		t.Fatal(err)
	}
	documentText(t, documents, snap.ID, "first\nold\nlast\n")
}

func TestGitWorktreeApplyRejectsADocumentOpenedAfterReview(t *testing.T) {
	root, service := documentRepositoryFixture(t)
	ctx := t.Context()
	row, err := service.CreateWorktree(ctx, "topic", filepath.Join(root, "checkout"))
	if err != nil {
		t.Fatal(err)
	}
	lsp, saves := langserver.New(nil), docsave.New()
	docs := livedoc.New(root, saves, lsp)
	t.Cleanup(func() { docs.Close(); lsp.Close(); saves.Close() })
	ws := &Workspace{RootPath: root, LiveDocuments: docs}
	selection := gitrepo.WorktreeSelection{Action: gitrepo.WorktreeMove, Path: row.Path, Destination: "new checkout"}
	review, err := ws.ReviewGitWorktreeAction(ctx, service, selection)
	if err != nil {
		t.Fatal(err)
	}
	owner := document.Owner{ClientID: "editor", Epoch: 1}
	path := filepath.Join("checkout", "file with space.txt")
	snap, err := docs.Open(owner, path)
	if err != nil {
		t.Fatal(err)
	}
	if err := ws.ApplyGitWorktreeAction(ctx, service, selection, review.Token); err == nil || !strings.Contains(err.Error(), "close open files") {
		t.Fatalf("apply must reject an opened file: %v", err)
	}
	testgit.AssertFile(t, filepath.Join(root, path), "first\nold\nlast\n")
	if _, err := os.Stat(review.Destination); !os.IsNotExist(err) {
		t.Fatalf("rejected apply created its destination: %v", err)
	}
	if err := docs.CloseView(owner, snap.ID); err != nil {
		t.Fatal(err)
	}
	if err := ws.ApplyGitWorktreeAction(ctx, service, selection, review.Token); err != nil {
		t.Fatal(err)
	}
	testgit.AssertFile(t, filepath.Join(review.Destination, filepath.Base(path)), "first\nold\nlast\n")
}
