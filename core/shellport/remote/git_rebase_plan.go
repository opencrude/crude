package remote

import (
	"context"

	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/workspace"
)

var _ shellport.GitRebasePlanner = gitService{}

func (g gitService) PreviewRebasePlan(ctx context.Context, selection workspace.GitRebaseSelection, steps []workspace.GitRebaseStep) (workspace.GitRebasePlan, error) {
	var result coreprotocol.GitPreviewRebasePlanResult
	err := g.w.callCancellable(ctx, coreprotocol.GitPreviewRebasePlan, &coreprotocol.GitPreviewRebasePlanRequest{
		RepositoryRoot: g.root, Selection: selection, Steps: steps,
	}, &result)
	return result.Plan, err
}

func (g gitService) ApplyRebasePlan(ctx context.Context, selection workspace.GitRebaseSelection, steps []workspace.GitRebaseStep, token string) (workspace.GitSyncResult, error) {
	var result coreprotocol.GitApplyRebasePlanResult
	err := g.w.callCancellable(ctx, coreprotocol.GitApplyRebasePlan, &coreprotocol.GitApplyRebasePlanRequest{
		RepositoryRoot: g.root, Selection: selection, Steps: steps, Token: token,
	}, &result)
	return workspace.GitSyncResult{Conflicts: result.Conflicts}, err
}
