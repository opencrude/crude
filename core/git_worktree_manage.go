package core

import (
	"context"
	"crude/types/usertext"
	"errors"

	"crude/workspace/gitrepo"

	"crude/core/coreprotocol"
	"crude/core/internal/gitservice"
	"crude/core/internal/rpccall"
	"crude/workspace"
)

func gitWorktreeManageServiceReply(request coreprotocol.Request, ws *workspace.Workspace, git *gitrepo.Service, canSelect bool) (func(context.Context) coreprotocol.Response, bool) {
	if !canSelect {
		return func(context.Context) coreprotocol.Response {
			return rpccall.FaultOf(request, "ownership_blocked", usertext.InputError("Use the Git repositories menu to manage linked worktrees."))
		}, true
	}
	resolve := func(ctx context.Context, selected string) (*gitrepo.Service, error) {
		if selected == "" {
			return nil, errors.New("select a Git repository first")
		}
		return gitservice.ResolveRepository(ctx, git, selected, true)
	}
	switch request.Method {
	case coreprotocol.GitReviewWorktreeAction:
		return gitservice.Bind(request, func(ctx context.Context, in coreprotocol.GitReviewWorktreeActionRequest) (coreprotocol.GitReviewWorktreeActionResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitReviewWorktreeActionResult{}, err
			}
			review, err := ws.ReviewGitWorktreeAction(ctx, service, in.Selection)
			return coreprotocol.GitReviewWorktreeActionResult{Review: review}, err
		})
	case coreprotocol.GitApplyWorktreeAction:
		return gitservice.Bind(request, func(ctx context.Context, in coreprotocol.GitApplyWorktreeActionRequest) (coreprotocol.Empty, error) {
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
