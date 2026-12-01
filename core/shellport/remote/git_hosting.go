package remote

import (
	"context"

	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/workspace"
)

var _ shellport.GitHosting = gitService{}

func (g gitService) HostingTarget(ctx context.Context, remote string, provider workspace.GitHostingProvider) (workspace.GitHostingTarget, error) {
	var out coreprotocol.GitHostingResolveResult
	err := g.w.callCancellable(ctx, coreprotocol.GitHostingResolve, &coreprotocol.GitHostingResolveRequest{
		RepositoryRoot: g.root, Remote: remote, Provider: provider,
	}, &out)
	return out.Target, err
}

func (g gitService) ListHostingReviews(ctx context.Context, request workspace.GitHostingListRequest) ([]workspace.GitHostingReview, error) {
	var out coreprotocol.GitHostingListResult
	err := g.w.callCancellable(ctx, coreprotocol.GitHostingList, &coreprotocol.GitHostingListRequest{
		RepositoryRoot: g.root, Query: request,
	}, &out)
	return out.Reviews, err
}

func (g gitService) ViewHostingReview(ctx context.Context, request workspace.GitHostingViewRequest) (workspace.GitHostingReview, error) {
	var out coreprotocol.GitHostingViewResult
	err := g.w.callCancellable(ctx, coreprotocol.GitHostingView, &coreprotocol.GitHostingViewRequest{
		RepositoryRoot: g.root, Query: request,
	}, &out)
	return out.Review, err
}
