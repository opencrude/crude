package shellport

import (
	"context"
	"crude/workspace"
)

// GitIgnoreRules reviews and adds literal ignore rules in an exact worktree.
type GitIgnoreRules interface {
	PreviewGitIgnore(context.Context, string, string) (workspace.GitIgnorePreview, error)
	ApplyGitIgnore(context.Context, workspace.GitIgnorePreview) error
}

func (l *local) PreviewGitIgnore(ctx context.Context, root, name string) (workspace.GitIgnorePreview, error) {
	s, err := l.ws.Git.Repository(root)
	if err != nil {
		return workspace.GitIgnorePreview{}, err
	}
	return s.PreviewIgnore(ctx, name)
}
func (l *local) ApplyGitIgnore(ctx context.Context, v workspace.GitIgnorePreview) error {
	s, err := l.ws.Git.Repository(v.Root)
	if err != nil {
		return err
	}
	return workspace.ApplyGitIgnore(ctx, s, l.ws.LiveDocuments, v)
}
