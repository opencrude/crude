package coreprotocol

import "crude/workspace"

// GitLineHistory reads Git history for an exact range in the owning worktree.
const GitLineHistory = "git.line_history"

// GitLineHistoryRequest selects a worktree and immutable editor range.
type GitLineHistoryRequest struct {
	RepositoryRoot string                        `json:"repository_root"`
	Query          workspace.GitLineHistoryQuery `json:"query"`
}

// GitLineHistoryResult contains the anchored history page.
type GitLineHistoryResult struct {
	History workspace.GitLineHistoryPage `json:"history"`
}
