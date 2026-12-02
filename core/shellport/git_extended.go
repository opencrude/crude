package shellport

import (
	"context"

	"crude/workspace"
)

// GitRemoteSelection exposes named remote configuration and operations on a Git service.
type GitRemoteSelection interface {
	Remotes(ctx context.Context) ([]workspace.GitRemote, error)
	AddRemote(ctx context.Context, name, remoteURL string) error
	EditRemote(ctx context.Context, name, remoteURL string) error
	RemoveRemote(ctx context.Context, name string) error
	FetchRemote(ctx context.Context, remote string) error
	PullRemote(ctx context.Context, remote, branch string, strategy workspace.GitPullStrategy) (workspace.GitSyncResult, error)
	PreviewPush(ctx context.Context, remote, branch string, setUpstream bool) (workspace.GitPushPreview, error)
	PushReviewed(ctx context.Context, preview workspace.GitPushPreview) error
}

// GitHistory reads committed history in the selected Git service without a checkout.
type GitHistory interface {
	Log(ctx context.Context, query workspace.GitLogQuery) (workspace.GitLogPage, error)
	CompareBranches(ctx context.Context, query workspace.GitBranchCompareQuery) (workspace.GitBranchComparison, error)
}

// GitMergeOptions applies an explicit strategy to the selected revision.
type GitMergeOptions interface {
	MergeWithStrategy(context.Context, string, workspace.GitPullStrategy) (workspace.GitSyncResult, error)
}

// GitRevisionFiles reads historical file comparisons without a checkout.
type GitRevisionFiles interface {
	CompareRevisionFile(context.Context, workspace.GitRevisionFile) (workspace.GitComparison, error)
}

var (
	_ GitRemoteSelection = (*workspace.GitService)(nil)
	_ GitHistory         = (*workspace.GitService)(nil)
)

// GitLeasePush reviews a non-fast-forward push to a fetched topic branch.
type GitLeasePush interface {
	PreviewLeasePush(context.Context, string, string) (workspace.GitPushPreview, error)
}
