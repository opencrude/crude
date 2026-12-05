package gitservice

import (
	"context"

	"crude/workspace/gitrepo"

	"crude/core/coreprotocol"
)

func prepareCommitActions(request coreprotocol.Request, git *gitrepo.Service, canSelect bool) (func(context.Context) coreprotocol.Response, bool) {
	switch request.Method {
	case coreprotocol.GitPreviewCommitAction:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitPreviewCommitActionRequest) (coreprotocol.GitPreviewCommitActionResult, error) {
			service, err := ResolveRepository(ctx, git, in.RepositoryRoot, canSelect)
			if err != nil {
				return coreprotocol.GitPreviewCommitActionResult{}, err
			}
			preview, err := service.PreviewCommitAction(ctx, in.Selection)
			return coreprotocol.GitPreviewCommitActionResult{Preview: preview}, err
		})
	case coreprotocol.GitApplyCommitAction:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitApplyCommitActionRequest) (coreprotocol.GitApplyCommitActionResult, error) {
			service, err := ResolveRepository(ctx, git, in.RepositoryRoot, canSelect)
			if err != nil {
				return coreprotocol.GitApplyCommitActionResult{}, err
			}
			result, err := service.ApplyCommitAction(ctx, in.Selection, in.Token, in.Message)
			return coreprotocol.GitApplyCommitActionResult{Conflicts: result.Conflicts}, err
		})
	default:
		return nil, false
	}
}
