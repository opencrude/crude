package core

import (
	"context"

	"crude/core/coreprotocol"
	"crude/workspace"
)

func gitExtendedServiceReply(request coreprotocol.Request, git *workspace.GitService, canSelect bool) (func(context.Context) coreprotocol.Response, bool) {
	resolve := func(ctx context.Context, root string) (*workspace.GitService, error) {
		return resolveGitRepository(ctx, git, root, canSelect)
	}
	switch request.Method {
	case coreprotocol.GitRemotes:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitRemotesRequest) (coreprotocol.GitRemotesResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitRemotesResult{}, err
			}
			remotes, err := service.Remotes(ctx)
			return coreprotocol.GitRemotesResult{Remotes: remotes}, err
		})
	case coreprotocol.GitAddRemote, coreprotocol.GitEditRemote:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitRemoteURLRequest) (coreprotocol.Empty, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.Empty{}, err
			}
			if request.Method == coreprotocol.GitAddRemote {
				return coreprotocol.Empty{}, service.AddRemote(ctx, in.Remote, in.URL)
			}
			return coreprotocol.Empty{}, service.EditRemote(ctx, in.Remote, in.URL)
		})
	case coreprotocol.GitRemoveRemote, coreprotocol.GitFetchRemote:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitNamedRemoteRequest) (coreprotocol.Empty, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.Empty{}, err
			}
			if request.Method == coreprotocol.GitRemoveRemote {
				return coreprotocol.Empty{}, service.RemoveRemote(ctx, in.Remote)
			}
			return coreprotocol.Empty{}, service.FetchRemote(ctx, in.Remote)
		})
	case coreprotocol.GitPullRemote:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitPullRemoteRequest) (coreprotocol.GitRemoteResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitRemoteResult{}, err
			}
			result, err := service.PullRemote(ctx, in.Remote, in.Branch, in.Strategy)
			return coreprotocol.GitRemoteResult{Sync: result}, err
		})
	case coreprotocol.GitPreviewPush:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitPreviewPushRequest) (coreprotocol.GitPreviewPushResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitPreviewPushResult{}, err
			}
			if in.WithLease {
				v, err := service.PreviewLeasePush(ctx, in.Remote, in.Branch)
				return coreprotocol.GitPreviewPushResult{Preview: v}, err
			}
			preview, err := service.PreviewPush(ctx, in.Remote, in.Branch, in.SetUpstream)
			return coreprotocol.GitPreviewPushResult{Preview: preview}, err
		})
	case coreprotocol.GitPushReviewed:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitPushReviewedRequest) (coreprotocol.Empty, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.Empty{}, err
			}
			if in.Preview.Lease != "" && !canSelect {
				return coreprotocol.Empty{}, errGitCheckoutAuthority
			}
			return coreprotocol.Empty{}, service.PushReviewed(ctx, in.Preview)
		})
	case coreprotocol.GitLog:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitLogRequest) (coreprotocol.GitLogResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitLogResult{}, err
			}
			page, err := service.Log(ctx, in.Query)
			return coreprotocol.GitLogResult{Page: page}, err
		})
	case coreprotocol.GitCompareBranches:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitCompareBranchesRequest) (coreprotocol.GitCompareBranchesResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitCompareBranchesResult{}, err
			}
			comparison, err := service.CompareBranches(ctx, in.Query)
			return coreprotocol.GitCompareBranchesResult{Comparison: comparison}, err
		})
	case coreprotocol.GitCompareRevisionFile:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitRevisionFileRequest) (coreprotocol.GitCompareResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitCompareResult{}, err
			}
			file, err := service.CompareRevisionFile(ctx, in.File)
			return coreprotocol.GitCompareResult{Comparison: file}, err
		})
	default:
		return nil, false
	}
}
