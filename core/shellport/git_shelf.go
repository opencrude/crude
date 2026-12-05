package shellport

import (
	"context"
	"errors"

	"crude/workspace/gitrepo"
)

// GitShelf exposes repository-scoped working-file shelves on the workspace port.
type GitShelf interface {
	PreviewGitShelf(ctx context.Context, root string, paths []string) (gitrepo.ShelfPreview, error)
	CreateGitShelf(ctx context.Context, root, name string, preview gitrepo.ShelfPreview) (string, error)
	ListGitShelves(ctx context.Context, root string) ([]gitrepo.ShelfSummary, error)
	PreviewGitUnshelf(ctx context.Context, root, id string) (gitrepo.ShelfPreview, error)
	RestoreGitShelf(ctx context.Context, root string, preview gitrepo.ShelfPreview) (string, error)
}

var _ GitShelf = (*local)(nil)

func (l *local) shelfRepository(root string) (*gitrepo.Service, error) {
	if root == "" {
		return nil, errors.New("select a Git repository first")
	}
	return l.ws.Git.Repository(root)
}

func (l *local) PreviewGitShelf(ctx context.Context, root string, paths []string) (gitrepo.ShelfPreview, error) {
	git, err := l.shelfRepository(root)
	if err != nil {
		return gitrepo.ShelfPreview{}, err
	}
	return gitrepo.PreviewShelf(ctx, git, l.ws.LocalHistory, paths)
}
func (l *local) CreateGitShelf(ctx context.Context, root, name string, preview gitrepo.ShelfPreview) (string, error) {
	git, err := l.shelfRepository(root)
	if err != nil {
		return "", err
	}
	return gitrepo.CreateShelf(ctx, git, l.ws.LocalHistory, l.ws.LiveDocuments.HistoryMutationGuard(), name, preview)
}
func (l *local) ListGitShelves(ctx context.Context, root string) ([]gitrepo.ShelfSummary, error) {
	git, err := l.shelfRepository(root)
	if err != nil {
		return nil, err
	}
	return gitrepo.ListShelves(ctx, git, l.ws.LocalHistory)
}
func (l *local) PreviewGitUnshelf(ctx context.Context, root, id string) (gitrepo.ShelfPreview, error) {
	git, err := l.shelfRepository(root)
	if err != nil {
		return gitrepo.ShelfPreview{}, err
	}
	return gitrepo.PreviewUnshelf(ctx, git, l.ws.LocalHistory, id)
}
func (l *local) RestoreGitShelf(ctx context.Context, root string, preview gitrepo.ShelfPreview) (string, error) {
	git, err := l.shelfRepository(root)
	if err != nil {
		return "", err
	}
	return gitrepo.RestoreShelf(ctx, git, l.ws.LocalHistory, l.ws.LiveDocuments.HistoryMutationGuard(), preview)
}
