package coreprotocol

import "crude/workspace"

const (
	// GitRemotes lists the selected worktree's configured remotes.
	GitRemotes = "git.remotes"
	// GitAddRemote adds a named remote without transferring data.
	GitAddRemote = "git.add_remote"
	// GitEditRemote updates the fetch URL of a named remote.
	GitEditRemote = "git.edit_remote"
	// GitRemoveRemote removes a named remote and its tracking refs.
	GitRemoveRemote = "git.remove_remote"
	// GitFetchRemote fetches one named remote.
	GitFetchRemote = "git.fetch_remote"
	// GitPullRemote integrates one named remote branch.
	GitPullRemote = "git.pull_remote"
	// GitPreviewPush reads the exact local source and push destination.
	GitPreviewPush = "git.preview_push"
	// GitPushReviewed pushes the exact non-forced update the shell reviewed.
	GitPushReviewed = "git.push_reviewed"
	// GitLog reads a filtered page of committed history.
	GitLog = "git.log"
	// GitCompareBranches compares committed tips, without a checkout.
	GitCompareBranches = "git.compare_branches"
	// GitCompareRevisionFile reads a selected path from two exact commits.
	GitCompareRevisionFile = "git.compare_revision_file"
)

// GitRemotesRequest selects the worktree whose remotes to list.
type GitRemotesRequest struct {
	RepositoryRoot string `json:"repository_root,omitempty"`
}

// GitRemotesResult contains the named remotes and their display URLs.
type GitRemotesResult struct {
	Remotes []workspace.GitRemote `json:"remotes"`
}

// GitRemoteURLRequest supplies the URL to add or edit for a named remote.
type GitRemoteURLRequest struct {
	RepositoryRoot string `json:"repository_root,omitempty"`
	Remote         string `json:"remote"`
	URL            string `json:"url"`
}

// GitNamedRemoteRequest addresses an existing named remote in one worktree.
type GitNamedRemoteRequest struct {
	RepositoryRoot string `json:"repository_root,omitempty"`
	Remote         string `json:"remote"`
}

// GitPullRemoteRequest selects the upstream branch and integration strategy.
type GitPullRemoteRequest struct {
	RepositoryRoot string                    `json:"repository_root,omitempty"`
	Remote         string                    `json:"remote"`
	Branch         string                    `json:"branch"`
	Strategy       workspace.GitPullStrategy `json:"strategy"`
}

// GitPreviewPushRequest selects the proposed push destination.
type GitPreviewPushRequest struct {
	RepositoryRoot string `json:"repository_root,omitempty"`
	Remote         string `json:"remote"`
	Branch         string `json:"branch"`
	SetUpstream    bool   `json:"set_upstream"`
	WithLease      bool   `json:"with_lease,omitempty"`
}

// GitPreviewPushResult contains the workspace's review evidence.
type GitPreviewPushResult struct {
	Preview workspace.GitPushPreview `json:"preview"`
}

// GitPushReviewedRequest binds a push to its original preview.
type GitPushReviewedRequest struct {
	RepositoryRoot string                   `json:"repository_root,omitempty"`
	Preview        workspace.GitPushPreview `json:"preview"`
}

// GitLogRequest selects the worktree and bounds a single history page.
type GitLogRequest struct {
	RepositoryRoot string                `json:"repository_root,omitempty"`
	Query          workspace.GitLogQuery `json:"query"`
}

// GitLogResult contains a page of history in topological order.
type GitLogResult struct {
	Page workspace.GitLogPage `json:"page"`
}

// GitCompareBranchesRequest selects the worktree and tips to compare.
type GitCompareBranchesRequest struct {
	RepositoryRoot string                          `json:"repository_root,omitempty"`
	Query          workspace.GitBranchCompareQuery `json:"query"`
}

// GitCompareBranchesResult contains committed divergence and tree changes.
type GitCompareBranchesResult struct {
	Comparison workspace.GitBranchComparison `json:"comparison"`
}

// GitRevisionFileRequest binds a branch comparison row to its original worktree.
type GitRevisionFileRequest struct {
	RepositoryRoot string                    `json:"repository_root"`
	File           workspace.GitRevisionFile `json:"file"`
}
