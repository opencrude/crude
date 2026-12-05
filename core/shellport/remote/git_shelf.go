package remote

import (
	"context"

	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/workspace/gitrepo"
)

var _ shellport.GitShelf = (*Workspace)(nil)

// PreviewGitShelf checks exact selected files on the core host.
func (w *Workspace) PreviewGitShelf(ctx context.Context, root string, paths []string) (gitrepo.ShelfPreview, error) {
	var out coreprotocol.GitPreviewShelfResult
	err := w.callCancellable(ctx, coreprotocol.GitPreviewShelf, &coreprotocol.GitPreviewShelfRequest{RepositoryRoot: root, Paths: paths}, &out)
	return out.Preview, err
}

// CreateGitShelf saves and removes reviewed working changes on the core host.
func (w *Workspace) CreateGitShelf(ctx context.Context, root, name string, preview gitrepo.ShelfPreview) (string, error) {
	var out coreprotocol.GitCreateShelfResult
	err := w.call(ctx, coreprotocol.GitCreateShelf, &coreprotocol.GitCreateShelfRequest{RepositoryRoot: root, Name: name, Preview: preview}, &out)
	return out.ID, err
}

// ListGitShelves lists the selected repository's saved shelves on the core host.
func (w *Workspace) ListGitShelves(ctx context.Context, root string) ([]gitrepo.ShelfSummary, error) {
	var out coreprotocol.GitListShelvesResult
	err := w.callCancellable(ctx, coreprotocol.GitListShelves, &coreprotocol.GitListShelvesRequest{RepositoryRoot: root}, &out)
	return out.Shelves, err
}

// PreviewGitUnshelf checks a saved shelf against working files on the core host.
func (w *Workspace) PreviewGitUnshelf(ctx context.Context, root, id string) (gitrepo.ShelfPreview, error) {
	var out coreprotocol.GitPreviewShelfResult
	err := w.callCancellable(ctx, coreprotocol.GitPreviewUnshelf, &coreprotocol.GitPreviewUnshelfRequest{RepositoryRoot: root, ID: id}, &out)
	return out.Preview, err
}

// RestoreGitShelf restores reviewed shelf content on the core host.
func (w *Workspace) RestoreGitShelf(ctx context.Context, root string, preview gitrepo.ShelfPreview) (string, error) {
	var out coreprotocol.GitRestoreShelfResult
	err := w.call(ctx, coreprotocol.GitRestoreShelf, &coreprotocol.GitRestoreShelfRequest{RepositoryRoot: root, Preview: preview}, &out)
	return out.SafetyID, err
}
