package shellport

import (
	"context"
	"errors"

	"crude/workspace"
)

// GitWorktreeManagement is the optional host-owned linked worktree review surface.
type GitWorktreeManagement interface {
	ReviewGitWorktreeAction(ctx context.Context, root string, selection workspace.GitWorktreeSelection) (workspace.GitWorktreeReview, error)
	ApplyGitWorktreeAction(ctx context.Context, root string, selection workspace.GitWorktreeSelection, token string) error
}

var _ GitWorktreeManagement = (*local)(nil)

func (l *local) ReviewGitWorktreeAction(ctx context.Context, root string, selection workspace.GitWorktreeSelection) (workspace.GitWorktreeReview, error) {
	service, err := l.gitWorktreeRepository(root)
	if err != nil {
		return workspace.GitWorktreeReview{}, err
	}
	return l.ws.ReviewGitWorktreeAction(ctx, service, selection)
}

func (l *local) ApplyGitWorktreeAction(ctx context.Context, root string, selection workspace.GitWorktreeSelection, token string) error {
	service, err := l.gitWorktreeRepository(root)
	if err != nil {
		return err
	}
	return l.ws.ApplyGitWorktreeAction(ctx, service, selection, token)
}

func (l *local) gitWorktreeRepository(root string) (*workspace.GitService, error) {
	if root == "" {
		return nil, errors.New("Select a Git repository first.")
	}
	return l.ws.Git.Repository(root)
}
