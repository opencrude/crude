package remote

import (
	"context"
	"errors"
	"time"

	"crude/workspace/gitrepo"

	"crude/core/coreclient"
	"crude/core/coreprotocol"
	"crude/core/shellport"
)

var (
	_ shellport.GitRemoteSelection = gitService{}
	_ shellport.GitHistory         = gitService{}
	_ shellport.GitCommitDetails   = gitService{}
	_ shellport.GitPartialPush     = gitService{}
)

func (g gitService) Remotes(ctx context.Context) ([]gitrepo.Remote, error) {
	var out coreprotocol.GitRemotesResult
	err := g.w.callCancellable(ctx, coreprotocol.GitRemotes, &coreprotocol.GitRemotesRequest{RepositoryRoot: g.root}, &out)
	return out.Remotes, err
}

func (g gitService) AddRemote(ctx context.Context, name, remoteURL string) error {
	return g.w.call(ctx, coreprotocol.GitAddRemote, &coreprotocol.GitRemoteURLRequest{RepositoryRoot: g.root, Remote: name, URL: remoteURL}, &coreprotocol.Empty{})
}

func (g gitService) EditRemote(ctx context.Context, name, remoteURL string) error {
	return g.w.call(ctx, coreprotocol.GitEditRemote, &coreprotocol.GitRemoteURLRequest{RepositoryRoot: g.root, Remote: name, URL: remoteURL}, &coreprotocol.Empty{})
}

func (g gitService) RemoveRemote(ctx context.Context, name string) error {
	return g.w.call(ctx, coreprotocol.GitRemoveRemote, &coreprotocol.GitNamedRemoteRequest{RepositoryRoot: g.root, Remote: name}, &coreprotocol.Empty{})
}

func (g gitService) FetchRemote(ctx context.Context, remote string) error {
	return g.callRemoteTransfer(ctx, coreprotocol.GitFetchRemote, &coreprotocol.GitNamedRemoteRequest{RepositoryRoot: g.root, Remote: remote}, &coreprotocol.Empty{})
}

func (g gitService) PullRemote(ctx context.Context, remote, branch string, strategy gitrepo.PullStrategy) (gitrepo.SyncResult, error) {
	var out coreprotocol.GitRemoteResult
	err := g.callRemoteTransfer(ctx, coreprotocol.GitPullRemote, &coreprotocol.GitPullRemoteRequest{
		RepositoryRoot: g.root, Remote: remote, Branch: branch, Strategy: strategy,
	}, &out)
	return out.Sync, err
}

func (g gitService) PreviewPush(ctx context.Context, remote, branch string, setUpstream bool) (gitrepo.PushPreview, error) {
	var out coreprotocol.GitPreviewPushResult
	err := g.w.callCancellable(ctx, coreprotocol.GitPreviewPush, &coreprotocol.GitPreviewPushRequest{
		RepositoryRoot: g.root, Remote: remote, Branch: branch, SetUpstream: setUpstream,
	}, &out)
	return out.Preview, err
}

func (g gitService) PushReviewed(ctx context.Context, preview gitrepo.PushPreview) error {
	return g.callRemoteTransfer(ctx, coreprotocol.GitPushReviewed, &coreprotocol.GitPushReviewedRequest{RepositoryRoot: g.root, Preview: preview}, &coreprotocol.Empty{})
}

func (g gitService) callRemoteTransfer(ctx context.Context, method string, in coreprotocol.Value, out coreprotocol.Target) error {
	// Network transfers need more time than the generic read deadline. An
	// explicit caller deadline still wins, and workspace cancellation still
	// joins the request.
	if _, bounded := ctx.Deadline(); !bounded {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 15*time.Minute)
		defer cancel()
	}
	err := g.w.callCancellable(ctx, method, in, out)
	var fault *coreprotocol.Fault
	var uncertain *coreclient.UncertainError
	if errors.As(err, &fault) && fault.Code == "cancelled" && !errors.As(err, &uncertain) {
		return context.Canceled
	}
	return err
}

func (g gitService) Log(ctx context.Context, query gitrepo.LogQuery) (gitrepo.LogPage, error) {
	var out coreprotocol.GitLogResult
	err := g.w.callCancellable(ctx, coreprotocol.GitLog, &coreprotocol.GitLogRequest{RepositoryRoot: g.root, Query: query}, &out)
	return out.Page, err
}

func (g gitService) CompareBranches(ctx context.Context, query gitrepo.BranchCompareQuery) (gitrepo.BranchComparison, error) {
	var out coreprotocol.GitCompareBranchesResult
	err := g.w.callCancellable(ctx, coreprotocol.GitCompareBranches, &coreprotocol.GitCompareBranchesRequest{RepositoryRoot: g.root, Query: query}, &out)
	return out.Comparison, err
}

// CompareRevisionFile reads the pinned objects and any requested disk side on the Git host.
func (g gitService) CompareRevisionFile(ctx context.Context, file gitrepo.RevisionFile) (gitrepo.Comparison, error) {
	var out coreprotocol.GitCompareResult
	err := g.w.callCancellable(ctx, coreprotocol.GitCompareRevisionFile, &coreprotocol.GitRevisionFileRequest{RepositoryRoot: g.root, File: file}, &out)
	return out.Comparison, err
}

// PreviewLeasePush checks the fetched tip against the exact push destination.
func (g gitService) PreviewLeasePush(ctx context.Context, remote, branch string) (gitrepo.PushPreview, error) {
	var out coreprotocol.GitPreviewPushResult
	err := g.w.callCancellable(ctx, coreprotocol.GitPreviewPush, &coreprotocol.GitPreviewPushRequest{RepositoryRoot: g.root, Remote: remote, Branch: branch, WithLease: true}, &out)
	return out.Preview, err
}

func (g gitService) PreviewPushUpTo(ctx context.Context, remote, branch, commit string) (gitrepo.PushPreview, error) {
	var out coreprotocol.GitPreviewPushResult
	err := g.w.callCancellable(ctx, coreprotocol.GitPreviewPush, &coreprotocol.GitPreviewPushRequest{RepositoryRoot: g.root, Remote: remote, Branch: branch, UpTo: commit}, &out)
	return out.Preview, err
}

func (g gitService) LogAuthors(ctx context.Context) ([]gitrepo.LogAuthor, error) {
	var out coreprotocol.GitLogAuthorsResult
	err := g.w.callCancellable(ctx, coreprotocol.GitLogAuthors, &coreprotocol.GitLogAuthorsRequest{RepositoryRoot: g.root}, &out)
	return out.Authors, err
}

func (g gitService) CommitOverview(ctx context.Context, commit string) (gitrepo.CommitOverview, error) {
	var out coreprotocol.GitCommitOverviewResult
	err := g.w.callCancellable(ctx, coreprotocol.GitCommitOverview, &coreprotocol.GitCommitRequest{RepositoryRoot: g.root, Commit: commit}, &out)
	return out.Overview, err
}

func (g gitService) RangeOverview(ctx context.Context, base, tip string) (gitrepo.CommitOverview, error) {
	var out coreprotocol.GitCommitOverviewResult
	err := g.w.callCancellable(ctx, coreprotocol.GitRangeOverview, &coreprotocol.GitRangeRequest{RepositoryRoot: g.root, Base: base, Tip: tip}, &out)
	return out.Overview, err
}

func (g gitService) Pulls(ctx context.Context) ([]gitrepo.Pull, error) {
	var out coreprotocol.GitPullsResult
	err := g.w.callCancellable(ctx, coreprotocol.GitPulls, &coreprotocol.GitPullsRequest{RepositoryRoot: g.root}, &out)
	return out.Pulls, err
}

func (g gitService) BranchFacts(ctx context.Context) ([]gitrepo.BranchFact, error) {
	var out coreprotocol.GitBranchFactsResult
	err := g.w.callCancellable(ctx, coreprotocol.GitBranchFacts, &coreprotocol.GitBranchFactsRequest{RepositoryRoot: g.root}, &out)
	return out.Facts, err
}

func (g gitService) CommitRefs(ctx context.Context, commit string) ([]string, error) {
	var out coreprotocol.GitCommitRefsResult
	err := g.w.callCancellable(ctx, coreprotocol.GitCommitRefs, &coreprotocol.GitCommitRequest{RepositoryRoot: g.root, Commit: commit}, &out)
	return out.Names, err
}

func (g gitService) CommitPatch(ctx context.Context, commit string) ([]byte, error) {
	var out coreprotocol.GitCommitPatchResult
	err := g.w.callCancellable(ctx, coreprotocol.GitCommitPatch, &coreprotocol.GitCommitRequest{RepositoryRoot: g.root, Commit: commit}, &out)
	return []byte(out.Text), err
}
