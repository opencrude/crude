package remote

import (
	"context"

	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/workspace"
)

var _ shellport.GitWorktreeManagement = (*Workspace)(nil)

// ReviewGitWorktreeAction checks this linked worktree on the workspace host.
func (w *Workspace) ReviewGitWorktreeAction(ctx context.Context, root string, selection workspace.GitWorktreeSelection) (workspace.GitWorktreeReview, error) {
	var out coreprotocol.GitReviewWorktreeActionResult
	err := w.callCancellable(ctx, coreprotocol.GitReviewWorktreeAction, &coreprotocol.GitReviewWorktreeActionRequest{RepositoryRoot: root, Selection: selection}, &out)
	return out.Review, err
}

// ApplyGitWorktreeAction applies the exact reviewed linked worktree action.
func (w *Workspace) ApplyGitWorktreeAction(ctx context.Context, root string, selection workspace.GitWorktreeSelection, token string) error {
	return w.call(ctx, coreprotocol.GitApplyWorktreeAction, &coreprotocol.GitApplyWorktreeActionRequest{RepositoryRoot: root, Selection: selection, Token: token}, &coreprotocol.Empty{})
}
