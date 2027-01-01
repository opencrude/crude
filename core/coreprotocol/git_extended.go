package coreprotocol

import (
	"crude/workspace/gitrepo"
)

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
	// GitCompareRevisionFile compares a commit with another commit or the saved file.
	GitCompareRevisionFile = "git.compare_revision_file"
	// GitLogAuthors lists the people in the recent history.
	GitLogAuthors = "git.log_authors"
	// GitCommitRefs names the branches and tags that have a commit.
	GitCommitRefs = "git.commit_refs"
	// GitCommitOverview reads the message and the changed files of a commit.
	GitCommitOverview = "git.commit_overview"
	// GitRangeOverview reads the changed files between two commits.
	GitRangeOverview = "git.range_overview"
	// GitPulls lists what the server brought to the current branch.
	GitPulls = "git.pulls"
	// GitBranchFacts reads the last commit and the distance of each branch.
	GitBranchFacts = "git.branch_facts"
	// GitCommitPatch returns one commit as patch text.
	GitCommitPatch = "git.commit_patch"
)

// GitLogAuthorsRequest selects the worktree whose history to read.
type GitLogAuthorsRequest struct {
	RepositoryRoot string `json:"repository_root,omitempty"`
}

// GitLogAuthorsResult lists the people, the one who works here first.
type GitLogAuthorsResult struct {
	Authors []gitrepo.LogAuthor `json:"authors"`
}

// GitCommitRequest selects one commit by its full hash.
type GitCommitRequest struct {
	RepositoryRoot string `json:"repository_root,omitempty"`
	Commit         string `json:"commit"`
}

// GitCommitRefsResult names the branches and tags, the local branches first.
type GitCommitRefsResult struct {
	Names []string `json:"names"`
}

// GitCommitOverviewResult has no file text.
type GitCommitOverviewResult struct {
	Overview gitrepo.CommitOverview `json:"overview"`
}

// GitRangeRequest selects two commits by their full hashes.
type GitRangeRequest struct {
	RepositoryRoot string `json:"repository_root,omitempty"`
	Base           string `json:"base"`
	Tip            string `json:"tip"`
}

// GitPullsRequest selects the worktree whose branch to read.
type GitPullsRequest struct {
	RepositoryRoot string `json:"repository_root,omitempty"`
}

// GitPullsResult lists the pulls, the newest first.
type GitPullsResult struct {
	Pulls []gitrepo.Pull `json:"pulls"`
}

// GitBranchFactsRequest selects the worktree whose branches to read.
type GitBranchFactsRequest struct {
	RepositoryRoot string `json:"repository_root,omitempty"`
}

// GitBranchFactsResult has one entry for each local and remote branch.
type GitBranchFactsResult struct {
	Facts []gitrepo.BranchFact `json:"facts"`
}

// GitCommitPatchResult contains a mail patch.
type GitCommitPatchResult struct {
	Text string `json:"text"`
}

// GitRemotesRequest selects the worktree whose remotes to list.
type GitRemotesRequest struct {
	RepositoryRoot string `json:"repository_root,omitempty"`
}

// GitRemotesResult contains the named remotes and their display URLs.
type GitRemotesResult struct {
	Remotes []gitrepo.Remote `json:"remotes"`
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
	RepositoryRoot string               `json:"repository_root,omitempty"`
	Remote         string               `json:"remote"`
	Branch         string               `json:"branch"`
	Strategy       gitrepo.PullStrategy `json:"strategy"`
}

// GitPreviewPushRequest selects the proposed push destination.
type GitPreviewPushRequest struct {
	RepositoryRoot string `json:"repository_root,omitempty"`
	Remote         string `json:"remote"`
	Branch         string `json:"branch"`
	SetUpstream    bool   `json:"set_upstream"`
	WithLease      bool   `json:"with_lease,omitempty"`
	UpTo           string `json:"up_to,omitempty"` // stop at this commit
}

// GitPreviewPushResult contains the workspace's review evidence.
type GitPreviewPushResult struct {
	Preview gitrepo.PushPreview `json:"preview"`
}

// GitPushReviewedRequest binds a push to its original preview.
type GitPushReviewedRequest struct {
	RepositoryRoot string              `json:"repository_root,omitempty"`
	Preview        gitrepo.PushPreview `json:"preview"`
}

// GitLogRequest selects the worktree and bounds a single history page.
type GitLogRequest struct {
	RepositoryRoot string           `json:"repository_root,omitempty"`
	Query          gitrepo.LogQuery `json:"query"`
}

// GitLogResult contains a page of history in topological order.
type GitLogResult struct {
	Page gitrepo.LogPage `json:"page"`
}

// GitCompareBranchesRequest selects the worktree and tips to compare.
type GitCompareBranchesRequest struct {
	RepositoryRoot string                     `json:"repository_root,omitempty"`
	Query          gitrepo.BranchCompareQuery `json:"query"`
}

// GitCompareBranchesResult contains committed divergence and tree changes.
type GitCompareBranchesResult struct {
	Comparison gitrepo.BranchComparison `json:"comparison"`
}

// GitRevisionFileRequest binds a revision comparison to its original worktree.
type GitRevisionFileRequest struct {
	RepositoryRoot string               `json:"repository_root"`
	File           gitrepo.RevisionFile `json:"file"`
}
