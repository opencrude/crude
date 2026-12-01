package coreprotocol

import "crude/workspace"

const (
	// GitPreviewRebasePlan checks the exact worktree and ordered history to review.
	GitPreviewRebasePlan = "git.preview_rebase_plan"
	// GitApplyRebasePlan starts the reviewed history rewrite in the exact worktree.
	GitApplyRebasePlan = "git.apply_rebase_plan"
)

// GitPreviewRebasePlanRequest identifies a worktree and its exact rebase range.
// A nonempty Steps list asks Git to validate a new order and explicit drops.
type GitPreviewRebasePlanRequest struct {
	RepositoryRoot string                       `json:"repository_root"`
	Selection      workspace.GitRebaseSelection `json:"selection"`
	Steps          []workspace.GitRebaseStep    `json:"steps,omitempty"`
}

// GitPreviewRebasePlanResult contains the complete reviewed plan and its token.
type GitPreviewRebasePlanResult struct {
	Plan workspace.GitRebasePlan `json:"plan"`
}

// GitApplyRebasePlanRequest binds the exact review to the selected worktree.
type GitApplyRebasePlanRequest struct {
	RepositoryRoot string                       `json:"repository_root"`
	Selection      workspace.GitRebaseSelection `json:"selection"`
	Steps          []workspace.GitRebaseStep    `json:"steps"`
	Token          string                       `json:"token"`
}

// GitApplyRebasePlanResult reports conflicts left for Continue or Abort.
type GitApplyRebasePlanResult struct {
	Conflicts []string `json:"conflicts"`
}
