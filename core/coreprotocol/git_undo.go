package coreprotocol

import "crude/workspace/gitrepo"

// The reviewed Git actions: each one reads a preview first and then applies
// exactly what the person saw.
const (
	// GitUndoActions lists changes to the branch and checkout.
	GitUndoActions = "git.undo_actions"
	// GitLostCommits lists commits that no reference names.
	GitLostCommits = "git.lost_commits"
	// GitPreviewUndo checks which commits would leave or return.
	GitPreviewUndo = "git.preview_undo"
	// GitApplyUndo restores a reviewed branch or checkout.
	GitApplyUndo = "git.apply_undo"
)

// GitUndoActionsRequest selects the worktree and the action.
type GitUndoActionsRequest struct {
	RepositoryRoot string `json:"repository_root,omitempty"`
	Offset         int    `json:"offset"`
	Limit          int    `json:"limit"`
}

// GitUndoActionsResult is the answer of GitUndoActions.
type GitUndoActionsResult struct {
	Page gitrepo.UndoPage `json:"page"`
}

// GitLostCommitsRequest selects the worktree and the action.
type GitLostCommitsRequest struct {
	RepositoryRoot string `json:"repository_root,omitempty"`
	Offset         int    `json:"offset"`
	Limit          int    `json:"limit"`
	Deep           bool   `json:"deep"`
}

// GitLostCommitsResult is the answer of GitLostCommits.
type GitLostCommitsResult struct {
	Page gitrepo.LogPage `json:"page"`
}

// GitPreviewUndoRequest selects the worktree and the action.
type GitPreviewUndoRequest struct {
	RepositoryRoot string             `json:"repository_root,omitempty"`
	Action         gitrepo.UndoAction `json:"action"`
	AutoStash      bool               `json:"auto_stash"`
}

// GitPreviewUndoResult is the answer of GitPreviewUndo.
type GitPreviewUndoResult struct {
	Plan gitrepo.UndoPreview `json:"plan"`
}

// GitApplyUndoRequest selects the worktree and the action.
type GitApplyUndoRequest struct {
	RepositoryRoot string             `json:"repository_root,omitempty"`
	Action         gitrepo.UndoAction `json:"action"`
	AutoStash      bool               `json:"auto_stash"`
	Token          string             `json:"token"`
}

// GitApplyUndoResult is the answer of GitApplyUndo.
type GitApplyUndoResult struct {
	Outcome gitrepo.UndoResult `json:"outcome"`
}
