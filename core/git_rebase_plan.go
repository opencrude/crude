package core

import (
	"context"
	"errors"

	"crude/core/coreprotocol"
	"crude/workspace"
)

func gitRebasePlanServiceReply(request coreprotocol.Request, git *workspace.GitService, canSelect bool) (func(context.Context) coreprotocol.Response, bool) {
	resolve := func(ctx context.Context, root string) (*workspace.GitService, error) {
		if root == "" {
			return nil, errors.New("Select a Git repository before starting an interactive rebase.")
		}
		return resolveGitRepository(ctx, git, root, canSelect)
	}
	switch request.Method {
	case coreprotocol.GitPreviewRebasePlan:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitPreviewRebasePlanRequest) (coreprotocol.GitPreviewRebasePlanResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitPreviewRebasePlanResult{}, err
			}
			plan, err := service.PreviewRebasePlan(ctx, in.Selection, in.Steps)
			return coreprotocol.GitPreviewRebasePlanResult{Plan: plan}, err
		})
	case coreprotocol.GitApplyRebasePlan:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitApplyRebasePlanRequest) (coreprotocol.GitApplyRebasePlanResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitApplyRebasePlanResult{}, err
			}
			result, err := service.ApplyRebasePlan(ctx, in.Selection, in.Steps, in.Token)
			return coreprotocol.GitApplyRebasePlanResult{Conflicts: result.Conflicts}, err
		})
	}
	return nil, false
}
