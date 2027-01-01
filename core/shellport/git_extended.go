package shellport

import (
	"context"

	"crude/workspace/gitrepo"
)

// GitRemoteSelection exposes named remote configuration and operations on a Git service.
type GitRemoteSelection interface {
	Remotes(ctx context.Context) ([]gitrepo.Remote, error)
	AddRemote(ctx context.Context, name, remoteURL string) error
	EditRemote(ctx context.Context, name, remoteURL string) error
	RemoveRemote(ctx context.Context, name string) error
	FetchRemote(ctx context.Context, remote string) error
	PullRemote(ctx context.Context, remote, branch string, strategy gitrepo.PullStrategy) (gitrepo.SyncResult, error)
	PreviewPush(ctx context.Context, remote, branch string, setUpstream bool) (gitrepo.PushPreview, error)
	PushReviewed(ctx context.Context, preview gitrepo.PushPreview) error
}

// GitHistory reads committed history in the selected Git service without a checkout.
type GitHistory interface {
	Log(ctx context.Context, query gitrepo.LogQuery) (gitrepo.LogPage, error)
	CompareBranches(ctx context.Context, query gitrepo.BranchCompareQuery) (gitrepo.BranchComparison, error)
}

// GitCommitDetails reads what surrounds the commits of a history: who wrote
// them, which branches have one, and one as a patch.
type GitCommitDetails interface {
	LogAuthors(ctx context.Context) ([]gitrepo.LogAuthor, error)
	CommitRefs(ctx context.Context, commit string) ([]string, error)
	CommitOverview(ctx context.Context, commit string) (gitrepo.CommitOverview, error)
	CommitPatch(ctx context.Context, commit string) ([]byte, error)
}

// GitPulls reads what the server brought to the current branch: the pulls, and
// the files that each one changed.
type GitPulls interface {
	Pulls(ctx context.Context) ([]gitrepo.Pull, error)
	RangeOverview(ctx context.Context, base, tip string) (gitrepo.CommitOverview, error)
}

// GitBranchFacts reads what a list of branches says about each one.
type GitBranchFacts interface {
	BranchFacts(ctx context.Context) ([]gitrepo.BranchFact, error)
}

// GitPartialPush reviews a push of the current branch that stops at a commit.
type GitPartialPush interface {
	PreviewPushUpTo(ctx context.Context, remote, branch, commit string) (gitrepo.PushPreview, error)
}

// GitMergeOptions applies an explicit strategy to the selected revision.
type GitMergeOptions interface {
	MergeWithStrategy(context.Context, string, gitrepo.PullStrategy) (gitrepo.SyncResult, error)
}

// GitRevisionFiles compares a pinned revision with a commit or the saved file without switching branches.
type GitRevisionFiles interface {
	CompareRevisionFile(context.Context, gitrepo.RevisionFile) (gitrepo.Comparison, error)
}

var (
	_ GitRemoteSelection = (*gitrepo.Service)(nil)
	_ GitHistory         = (*gitrepo.Service)(nil)
	_ GitCommitDetails   = (*gitrepo.Service)(nil)
	_ GitPartialPush     = (*gitrepo.Service)(nil)
)

// GitLeasePush reviews a non-fast-forward push to a fetched topic branch.
type GitLeasePush interface {
	PreviewLeasePush(context.Context, string, string) (gitrepo.PushPreview, error)
}
