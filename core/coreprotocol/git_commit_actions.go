package coreprotocol

import "crude/workspace"

const (
	// GitPreviewCommitAction checks the selected commit and destination without changing them.
	GitPreviewCommitAction = "git.preview_commit_action"
	// GitApplyCommitAction starts the reviewed native Git action in the selected worktree.
	GitApplyCommitAction = "git.apply_commit_action"
)

// GitPreviewCommitActionRequest selects the worktree and exact commit action.
type GitPreviewCommitActionRequest struct {
	RepositoryRoot string                       `json:"repository_root,omitempty"`
	Selection      workspace.GitCommitSelection `json:"selection"`
}

// GitPreviewCommitActionResult contains the preimage evidence and review data.
type GitPreviewCommitActionResult struct {
	Preview workspace.GitCommitActionPreview `json:"preview"`
}

// GitApplyCommitActionRequest includes the preimage token and an amend message, if needed.
type GitApplyCommitActionRequest struct {
	RepositoryRoot string                       `json:"repository_root,omitempty"`
	Selection      workspace.GitCommitSelection `json:"selection"`
	Token          string                       `json:"token"`
	Message        string                       `json:"message,omitempty"`
}

// GitApplyCommitActionResult reports completion or a stopped operation with conflicts.
type GitApplyCommitActionResult struct {
	Conflicts []string `json:"conflicts"`
}
