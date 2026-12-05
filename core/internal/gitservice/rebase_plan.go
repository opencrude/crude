package gitservice

import (
	"context"
	"errors"

	"crude/workspace/gitrepo"

	"crude/core/coreprotocol"
)

func prepareRebasePlan(request coreprotocol.Request, git *gitrepo.Service, canSelect bool) (func(context.Context) coreprotocol.Response, bool) {
	resolve := func(ctx context.Context, root string) (*gitrepo.Service, error) {
		if root == "" {
			return nil, errors.New("select a Git repository before starting an interactive rebase")
		}
		return ResolveRepository(ctx, git, root, canSelect)
	}
	switch request.Method {
	case coreprotocol.GitPreviewRebasePlan:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitPreviewRebasePlanRequest) (coreprotocol.GitPreviewRebasePlanResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitPreviewRebasePlanResult{}, err
			}
			plan, err := service.PreviewRebasePlan(ctx, in.Selection, in.Steps)
			return coreprotocol.GitPreviewRebasePlanResult{Plan: plan}, err
		})
	case coreprotocol.GitApplyRebasePlan:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitApplyRebasePlanRequest) (coreprotocol.GitApplyRebasePlanResult, error) {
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
