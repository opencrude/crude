package core

import (
	"context"

	"crude/core/coreprotocol"
	"crude/workspace"
)

func gitCommitActionsServiceReply(request coreprotocol.Request, git *workspace.GitService, canSelect bool) (func(context.Context) coreprotocol.Response, bool) {
	switch request.Method {
	case coreprotocol.GitPreviewCommitAction:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitPreviewCommitActionRequest) (coreprotocol.GitPreviewCommitActionResult, error) {
			service, err := resolveGitRepository(ctx, git, in.RepositoryRoot, canSelect)
			if err != nil {
				return coreprotocol.GitPreviewCommitActionResult{}, err
			}
			preview, err := service.PreviewCommitAction(ctx, in.Selection)
			return coreprotocol.GitPreviewCommitActionResult{Preview: preview}, err
		})
	case coreprotocol.GitApplyCommitAction:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitApplyCommitActionRequest) (coreprotocol.GitApplyCommitActionResult, error) {
			service, err := resolveGitRepository(ctx, git, in.RepositoryRoot, canSelect)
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
