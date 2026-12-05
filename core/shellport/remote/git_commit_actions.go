package remote

import (
	"context"

	"crude/workspace/gitrepo"

	"crude/core/coreprotocol"
	"crude/core/shellport"
)

var _ shellport.GitCommitActions = gitService{}

func (g gitService) PreviewCommitAction(ctx context.Context, selection gitrepo.CommitSelection) (gitrepo.CommitActionPreview, error) {
	var result coreprotocol.GitPreviewCommitActionResult
	err := g.w.callCancellable(ctx, coreprotocol.GitPreviewCommitAction, &coreprotocol.GitPreviewCommitActionRequest{
		RepositoryRoot: g.root, Selection: selection,
	}, &result)
	return result.Preview, err
}

func (g gitService) ApplyCommitAction(ctx context.Context, selection gitrepo.CommitSelection, token, message string) (gitrepo.SyncResult, error) {
	var result coreprotocol.GitApplyCommitActionResult
	err := g.w.callCancellable(ctx, coreprotocol.GitApplyCommitAction, &coreprotocol.GitApplyCommitActionRequest{
		RepositoryRoot: g.root, Selection: selection, Token: token, Message: message,
	}, &result)
	return gitrepo.SyncResult{Conflicts: result.Conflicts}, err
}
