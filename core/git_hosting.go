package core

import (
	"context"

	"crude/core/coreprotocol"
	"crude/workspace"
)

func gitHostingServiceReply(request coreprotocol.Request, git *workspace.GitService, canSelect bool) (func(context.Context) coreprotocol.Response, bool) {
	switch request.Method {
	case coreprotocol.GitHostingResolve:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitHostingResolveRequest) (coreprotocol.GitHostingResolveResult, error) {
			service, err := resolveGitRepository(ctx, git, in.RepositoryRoot, canSelect)
			if err != nil {
				return coreprotocol.GitHostingResolveResult{}, err
			}
			target, err := service.HostingTarget(ctx, in.Remote, in.Provider)
			return coreprotocol.GitHostingResolveResult{Target: target}, err
		})
	case coreprotocol.GitHostingList:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitHostingListRequest) (coreprotocol.GitHostingListResult, error) {
			service, err := resolveGitRepository(ctx, git, in.RepositoryRoot, canSelect)
			if err != nil {
				return coreprotocol.GitHostingListResult{}, err
			}
			reviews, err := service.ListHostingReviews(ctx, in.Query)
			return coreprotocol.GitHostingListResult{Reviews: reviews}, err
		})
	case coreprotocol.GitHostingView:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitHostingViewRequest) (coreprotocol.GitHostingViewResult, error) {
			service, err := resolveGitRepository(ctx, git, in.RepositoryRoot, canSelect)
			if err != nil {
				return coreprotocol.GitHostingViewResult{}, err
			}
			review, err := service.ViewHostingReview(ctx, in.Query)
			return coreprotocol.GitHostingViewResult{Review: review}, err
		})
	default:
		return nil, false
	}
}
