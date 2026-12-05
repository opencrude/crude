package shellport

import (
	"context"

	"crude/workspace/gitrepo"
)

// GitIgnoreRules reviews and adds literal ignore rules in an exact worktree.
type GitIgnoreRules interface {
	PreviewGitIgnore(context.Context, string, string) (gitrepo.IgnorePreview, error)
	ApplyGitIgnore(context.Context, gitrepo.IgnorePreview) error
}

func (l *local) PreviewGitIgnore(ctx context.Context, root, name string) (gitrepo.IgnorePreview, error) {
	s, err := l.ws.Git.Repository(root)
	if err != nil {
		return gitrepo.IgnorePreview{}, err
	}
	return s.PreviewIgnore(ctx, name)
}
func (l *local) ApplyGitIgnore(ctx context.Context, v gitrepo.IgnorePreview) error {
	s, err := l.ws.Git.Repository(v.Root)
	if err != nil {
		return err
	}
	return gitrepo.ApplyIgnore(ctx, s, l.ws.LiveDocuments.HistoryMutationGuard(), v)
}
