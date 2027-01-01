package gitservice

import (
	"context"

	"crude/workspace/gitrepo"

	"crude/core/coreprotocol"
)

func prepareExtended(request coreprotocol.Request, git *gitrepo.Service, canSelect bool) (func(context.Context) coreprotocol.Response, bool) {
	resolve := func(ctx context.Context, root string) (*gitrepo.Service, error) {
		return ResolveRepository(ctx, git, root, canSelect)
	}
	switch request.Method {
	case coreprotocol.GitRemotes:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitRemotesRequest) (coreprotocol.GitRemotesResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitRemotesResult{}, err
			}
			remotes, err := service.Remotes(ctx)
			return coreprotocol.GitRemotesResult{Remotes: remotes}, err
		})
	case coreprotocol.GitAddRemote, coreprotocol.GitEditRemote:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitRemoteURLRequest) (coreprotocol.Empty, error) {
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
		return Bind(request, func(ctx context.Context, in coreprotocol.GitNamedRemoteRequest) (coreprotocol.Empty, error) {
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
		return Bind(request, func(ctx context.Context, in coreprotocol.GitPullRemoteRequest) (coreprotocol.GitRemoteResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitRemoteResult{}, err
			}
			result, err := service.PullRemote(ctx, in.Remote, in.Branch, in.Strategy)
			return coreprotocol.GitRemoteResult{Sync: result}, err
		})
	case coreprotocol.GitPreviewPush:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitPreviewPushRequest) (coreprotocol.GitPreviewPushResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitPreviewPushResult{}, err
			}
			if in.WithLease {
				v, err := service.PreviewLeasePush(ctx, in.Remote, in.Branch)
				return coreprotocol.GitPreviewPushResult{Preview: v}, err
			}
			if in.UpTo != "" {
				v, err := service.PreviewPushUpTo(ctx, in.Remote, in.Branch, in.UpTo)
				return coreprotocol.GitPreviewPushResult{Preview: v}, err
			}
			preview, err := service.PreviewPush(ctx, in.Remote, in.Branch, in.SetUpstream)
			return coreprotocol.GitPreviewPushResult{Preview: preview}, err
		})
	case coreprotocol.GitPushReviewed:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitPushReviewedRequest) (coreprotocol.Empty, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.Empty{}, err
			}
			if in.Preview.Lease != "" && !canSelect {
				return coreprotocol.Empty{}, ErrCheckoutAuthority
			}
			return coreprotocol.Empty{}, service.PushReviewed(ctx, in.Preview)
		})
	case coreprotocol.GitLog:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitLogRequest) (coreprotocol.GitLogResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitLogResult{}, err
			}
			page, err := service.Log(ctx, in.Query)
			return coreprotocol.GitLogResult{Page: page}, err
		})
	case coreprotocol.GitCompareWorkingTree:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitCommitRequest) (coreprotocol.GitCompareBranchesResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitCompareBranchesResult{}, err
			}
			v, err := service.CompareWorkingTree(ctx, in.Commit)
			return coreprotocol.GitCompareBranchesResult{Comparison: v}, err
		})
	case coreprotocol.GitSelectedPatch:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitSelectedPatchRequest) (coreprotocol.GitSelectedPatchResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitSelectedPatchResult{}, err
			}
			patch, err := service.SelectedPatch(ctx, in.Changes)
			return coreprotocol.GitSelectedPatchResult{Patch: patch}, err
		})
	case coreprotocol.GitCompareBranches:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitCompareBranchesRequest) (coreprotocol.GitCompareBranchesResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitCompareBranchesResult{}, err
			}
			comparison, err := service.CompareBranches(ctx, in.Query)
			return coreprotocol.GitCompareBranchesResult{Comparison: comparison}, err
		})
	case coreprotocol.GitCompareRevisionFile:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitRevisionFileRequest) (coreprotocol.GitCompareResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitCompareResult{}, err
			}
			file, err := service.CompareRevisionFile(ctx, in.File)
			return coreprotocol.GitCompareResult{Comparison: file}, err
		})
	case coreprotocol.GitLogAuthors:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitLogAuthorsRequest) (coreprotocol.GitLogAuthorsResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitLogAuthorsResult{}, err
			}
			authors, err := service.LogAuthors(ctx)
			return coreprotocol.GitLogAuthorsResult{Authors: authors}, err
		})
	case coreprotocol.GitCommitRefs:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitCommitRequest) (coreprotocol.GitCommitRefsResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitCommitRefsResult{}, err
			}
			names, err := service.CommitRefs(ctx, in.Commit)
			return coreprotocol.GitCommitRefsResult{Names: names}, err
		})
	case coreprotocol.GitCommitOverview:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitCommitRequest) (coreprotocol.GitCommitOverviewResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitCommitOverviewResult{}, err
			}
			view, err := service.CommitOverview(ctx, in.Commit)
			return coreprotocol.GitCommitOverviewResult{Overview: view}, err
		})
	case coreprotocol.GitRangeOverview:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitRangeRequest) (coreprotocol.GitCommitOverviewResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitCommitOverviewResult{}, err
			}
			view, err := service.RangeOverview(ctx, in.Base, in.Tip)
			return coreprotocol.GitCommitOverviewResult{Overview: view}, err
		})
	case coreprotocol.GitPulls:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitPullsRequest) (coreprotocol.GitPullsResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitPullsResult{}, err
			}
			pulls, err := service.Pulls(ctx)
			return coreprotocol.GitPullsResult{Pulls: pulls}, err
		})
	case coreprotocol.GitBranchFacts:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitBranchFactsRequest) (coreprotocol.GitBranchFactsResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitBranchFactsResult{}, err
			}
			facts, err := service.BranchFacts(ctx)
			return coreprotocol.GitBranchFactsResult{Facts: facts}, err
		})
	case coreprotocol.GitCommitPatch:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitCommitRequest) (coreprotocol.GitCommitPatchResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitCommitPatchResult{}, err
			}
			patch, err := service.CommitPatch(ctx, in.Commit)
			return coreprotocol.GitCommitPatchResult{Text: string(patch)}, err
		})
	default:
		return nil, false
	}
}
