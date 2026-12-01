package shellport

import (
	"context"
	"crude/workspace"
	"errors"
)

// GitShelf exposes repository-scoped working-file shelves on the workspace port.
type GitShelf interface {
	PreviewGitShelf(ctx context.Context, root string, paths []string) (workspace.GitShelfPreview, error)
	CreateGitShelf(ctx context.Context, root, name string, preview workspace.GitShelfPreview) (string, error)
	ListGitShelves(ctx context.Context, root string) ([]workspace.GitShelfSummary, error)
	PreviewGitUnshelf(ctx context.Context, root, id string) (workspace.GitShelfPreview, error)
	RestoreGitShelf(ctx context.Context, root string, preview workspace.GitShelfPreview) (string, error)
}

var _ GitShelf = (*local)(nil)

func (l *local) shelfRepository(root string) (*workspace.GitService, error) {
	if root == "" {
		return nil, errors.New("Select a Git repository first.")
	}
	return l.ws.Git.Repository(root)
}

func (l *local) PreviewGitShelf(ctx context.Context, root string, paths []string) (workspace.GitShelfPreview, error) {
	git, err := l.shelfRepository(root)
	if err != nil {
		return workspace.GitShelfPreview{}, err
	}
	return workspace.PreviewGitShelfAt(ctx, git, l.ws.LocalHistory, paths)
}
func (l *local) CreateGitShelf(ctx context.Context, root, name string, preview workspace.GitShelfPreview) (string, error) {
	git, err := l.shelfRepository(root)
	if err != nil {
		return "", err
	}
	return workspace.CreateGitShelfAt(ctx, git, l.ws.LocalHistory, l.ws.LiveDocuments, name, preview)
}
func (l *local) ListGitShelves(ctx context.Context, root string) ([]workspace.GitShelfSummary, error) {
	git, err := l.shelfRepository(root)
	if err != nil {
		return nil, err
	}
	return workspace.ListGitShelvesAt(ctx, git, l.ws.LocalHistory)
}
func (l *local) PreviewGitUnshelf(ctx context.Context, root, id string) (workspace.GitShelfPreview, error) {
	git, err := l.shelfRepository(root)
	if err != nil {
		return workspace.GitShelfPreview{}, err
	}
	return workspace.PreviewGitUnshelfAt(ctx, git, l.ws.LocalHistory, id)
}
func (l *local) RestoreGitShelf(ctx context.Context, root string, preview workspace.GitShelfPreview) (string, error) {
	git, err := l.shelfRepository(root)
	if err != nil {
		return "", err
	}
	return workspace.RestoreGitShelfAt(ctx, git, l.ws.LocalHistory, l.ws.LiveDocuments, preview)
}
