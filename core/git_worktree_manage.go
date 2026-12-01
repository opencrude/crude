package core

import (
	"context"
	"errors"

	"crude/core/coreprotocol"
	"crude/workspace"
)

func gitWorktreeManageServiceReply(request coreprotocol.Request, ws *workspace.Workspace, git *workspace.GitService, canSelect bool) (func(context.Context) coreprotocol.Response, bool) {
	if !canSelect {
		return func(context.Context) coreprotocol.Response {
			return fault(request, "ownership_blocked", "Use the Git repositories menu to manage linked worktrees.")
		}, true
	}
	resolve := func(ctx context.Context, selected string) (*workspace.GitService, error) {
		if selected == "" {
			return nil, errors.New("Select a Git repository first.")
		}
		return resolveGitRepository(ctx, git, selected, true)
	}
	switch request.Method {
	case coreprotocol.GitReviewWorktreeAction:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitReviewWorktreeActionRequest) (coreprotocol.GitReviewWorktreeActionResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitReviewWorktreeActionResult{}, err
			}
			review, err := ws.ReviewGitWorktreeAction(ctx, service, in.Selection)
			return coreprotocol.GitReviewWorktreeActionResult{Review: review}, err
		})
	case coreprotocol.GitApplyWorktreeAction:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitApplyWorktreeActionRequest) (coreprotocol.Empty, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err == nil {
				err = ws.ApplyGitWorktreeAction(ctx, service, in.Selection, in.Token)
			}
			return coreprotocol.Empty{}, err
		})
	default:
		return nil, false
	}
}
