package gitservice

import (
	"context"

	"crude/core/coreprotocol"
	"crude/workspace/gitrepo"
)

func prepareUndo(request coreprotocol.Request, git *gitrepo.Service, canSelect bool) (func(context.Context) coreprotocol.Response, bool) {
	resolve := func(ctx context.Context, root string) (*gitrepo.Service, error) {
		return ResolveRepository(ctx, git, root, canSelect)
	}
	switch request.Method {
	case coreprotocol.GitUndoActions:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitUndoActionsRequest) (coreprotocol.GitUndoActionsResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitUndoActionsResult{}, err
			}
			value, err := service.UndoActions(ctx, in.Offset, in.Limit)
			return coreprotocol.GitUndoActionsResult{Page: value}, err
		})
	case coreprotocol.GitLostCommits:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitLostCommitsRequest) (coreprotocol.GitLostCommitsResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitLostCommitsResult{}, err
			}
			value, err := service.LostCommits(ctx, in.Offset, in.Limit, in.Deep)
			return coreprotocol.GitLostCommitsResult{Page: value}, err
		})
	case coreprotocol.GitPreviewUndo:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitPreviewUndoRequest) (coreprotocol.GitPreviewUndoResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitPreviewUndoResult{}, err
			}
			value, err := service.PreviewUndo(ctx, in.Action, in.AutoStash)
			return coreprotocol.GitPreviewUndoResult{Plan: value}, err
		})
	default:
		return nil, false
	}
}
