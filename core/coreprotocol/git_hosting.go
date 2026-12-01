package coreprotocol

import "crude/workspace"

const (
	// GitHostingResolve identifies a project from a named fetch remote without network access.
	GitHostingResolve = "git.hosting_resolve"
	// GitHostingList reads one page of open reviews from the selected project.
	GitHostingList = "git.hosting_list"
	// GitHostingView reads a numbered review from the selected project.
	GitHostingView = "git.hosting_view"
)

// GitHostingResolveRequest selects the worktree, remote, and provider.
type GitHostingResolveRequest struct {
	RepositoryRoot string                       `json:"repository_root,omitempty"`
	Remote         string                       `json:"remote"`
	Provider       workspace.GitHostingProvider `json:"provider"`
}

// GitHostingResolveResult contains the resolved project and fetch remote identity.
type GitHostingResolveResult struct {
	Target workspace.GitHostingTarget `json:"target"`
}

// GitHostingListRequest selects a worktree and page of reviews to read.
type GitHostingListRequest struct {
	RepositoryRoot string                          `json:"repository_root,omitempty"`
	Query          workspace.GitHostingListRequest `json:"query"`
}

// GitHostingListResult contains one page of open reviews.
type GitHostingListResult struct {
	Reviews []workspace.GitHostingReview `json:"reviews"`
}

// GitHostingViewRequest selects a worktree and exact review to read.
type GitHostingViewRequest struct {
	RepositoryRoot string                          `json:"repository_root,omitempty"`
	Query          workspace.GitHostingViewRequest `json:"query"`
}

// GitHostingViewResult contains the selected review and its description.
type GitHostingViewResult struct {
	Review workspace.GitHostingReview `json:"review"`
}
