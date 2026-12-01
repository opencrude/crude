package remote

import (
	"context"

	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/workspace"
)

var _ shellport.GitCommitActions = gitService{}

func (g gitService) PreviewCommitAction(ctx context.Context, selection workspace.GitCommitSelection) (workspace.GitCommitActionPreview, error) {
	var result coreprotocol.GitPreviewCommitActionResult
	err := g.w.callCancellable(ctx, coreprotocol.GitPreviewCommitAction, &coreprotocol.GitPreviewCommitActionRequest{
		RepositoryRoot: g.root, Selection: selection,
	}, &result)
	return result.Preview, err
}

func (g gitService) ApplyCommitAction(ctx context.Context, selection workspace.GitCommitSelection, token, message string) (workspace.GitSyncResult, error) {
	var result coreprotocol.GitApplyCommitActionResult
	err := g.w.callCancellable(ctx, coreprotocol.GitApplyCommitAction, &coreprotocol.GitApplyCommitActionRequest{
		RepositoryRoot: g.root, Selection: selection, Token: token, Message: message,
	}, &result)
	return workspace.GitSyncResult{Conflicts: result.Conflicts}, err
}
