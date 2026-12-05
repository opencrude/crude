package remote

import (
	"context"

	"crude/workspace/gitrepo"

	"crude/core/coreprotocol"
	"crude/core/shellport"
)

var _ shellport.GitRebasePlanner = gitService{}

func (g gitService) PreviewRebasePlan(ctx context.Context, selection gitrepo.RebaseSelection, steps []gitrepo.RebaseStep) (gitrepo.RebasePlan, error) {
	var result coreprotocol.GitPreviewRebasePlanResult
	err := g.w.callCancellable(ctx, coreprotocol.GitPreviewRebasePlan, &coreprotocol.GitPreviewRebasePlanRequest{
		RepositoryRoot: g.root, Selection: selection, Steps: steps,
	}, &result)
	return result.Plan, err
}

func (g gitService) ApplyRebasePlan(ctx context.Context, selection gitrepo.RebaseSelection, steps []gitrepo.RebaseStep, token string) (gitrepo.SyncResult, error) {
	var result coreprotocol.GitApplyRebasePlanResult
	err := g.w.callCancellable(ctx, coreprotocol.GitApplyRebasePlan, &coreprotocol.GitApplyRebasePlanRequest{
		RepositoryRoot: g.root, Selection: selection, Steps: steps, Token: token,
	}, &result)
	return gitrepo.SyncResult{Conflicts: result.Conflicts}, err
}
