package coreprotocol

import "crude/workspace"

const (
	// GitReviewWorktreeAction checks one linked worktree without changing it.
	GitReviewWorktreeAction = "git.review_worktree_action"
	// GitApplyWorktreeAction applies one reviewed linked worktree action.
	GitApplyWorktreeAction = "git.apply_worktree_action"
)

// GitReviewWorktreeActionRequest selects an exact worktree and action.
type GitReviewWorktreeActionRequest struct {
	RepositoryRoot string                         `json:"repository_root"`
	Selection      workspace.GitWorktreeSelection `json:"selection"`
}

// GitReviewWorktreeActionResult includes the current review and its token.
type GitReviewWorktreeActionResult struct {
	Review workspace.GitWorktreeReview `json:"review"`
}

// GitApplyWorktreeActionRequest binds the effect to the exact review.
type GitApplyWorktreeActionRequest struct {
	RepositoryRoot string                         `json:"repository_root"`
	Selection      workspace.GitWorktreeSelection `json:"selection"`
	Token          string                         `json:"token"`
}
