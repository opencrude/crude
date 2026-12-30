package coreprotocol

import (
	"crude/workspace/gitrepo"
)

const (
	// GitPreviewIgnore reads a literal ignore rule for an untracked file.
	GitPreviewIgnore = "git.preview_ignore"
	// GitApplyIgnore appends the reviewed rule to its checked ignore file.
	GitApplyIgnore = "git.apply_ignore"

	// GitCommonLocalBranches reads shared local branch names, not snapshots.
	GitCommonLocalBranches = "git.common_local_branches"
	// GitCreateRepository creates a repository in the attached workspace.
	GitCreateRepository = "git.create_repository"
	// GitCommitMessageSeed reads the initial text for a blank commit draft.
	GitCommitMessageSeed = "git.commit_message_seed"
	// GitCreateBranch creates a local branch without checking it out.
	GitCreateBranch = "git.create_branch"
	// GitRenameBranch moves a local branch without replacing another branch.
	GitRenameBranch = "git.rename_branch"
	// GitPreviewBranchDelete reads what goes when a local branch goes.
	GitPreviewBranchDelete = "git.preview_branch_delete"
	// GitDeleteBranch deletes the exact branch that the person reviewed.
	GitDeleteBranch = "git.delete_branch"
	// GitRestoreBranch puts a deleted branch back where it was.
	GitRestoreBranch = "git.restore_branch"
	// GitTags lists local tags in the selected worktree.
	GitTags = "git.tags"
	// GitCreateTag creates an unsigned local tag.
	GitCreateTag = "git.create_tag"
	// GitDeleteTag removes a local tag.
	GitDeleteTag = "git.delete_tag"
	// GitStashes lists the repository's local stashes, newest first.
	GitStashes = "git.stashes"
	// GitCreateStash saves worktree changes in a local stash.
	GitCreateStash = "git.create_stash"
	// GitApplyStash applies the selected stash without dropping it.
	GitApplyStash = "git.apply_stash"
	// GitDropStash drops the exact reviewed stash entry.
	GitDropStash = "git.drop_stash"
)

// GitCommonBranchesRequest names the exact worktrees to compare.
type GitCommonBranchesRequest struct {
	Roots []string `json:"roots"`
}

// GitCommonBranchesResult carries names present in every selected worktree.
type GitCommonBranchesResult struct {
	Names []string `json:"names"`
}

// GitCreateRepositoryRequest identifies the destination and clone options.
type GitCreateRepositoryRequest struct {
	Setup gitrepo.Setup `json:"setup"`
}

// GitCreateRepositoryResult names the checkout that was created.
type GitCreateRepositoryResult struct {
	Root string `json:"root"`
}

// GitMessageSeedResult contains text to edit, never a prepared commit.
type GitMessageSeedResult struct {
	Message string `json:"message"`
}

// GitCreateBranchRequest supplies a local branch name and optional starting revision.
type GitCreateBranchRequest struct {
	RepositoryRoot string `json:"repository_root,omitempty"`
	Name           string `json:"name"`
	StartPoint     string `json:"start_point,omitempty"`
}

// GitRenameBranchRequest supplies the existing and new local branch names.
type GitRenameBranchRequest struct {
	RepositoryRoot string `json:"repository_root,omitempty"`
	OldName        string `json:"old_name"`
	NewName        string `json:"new_name"`
}

// GitNamedRefRequest selects a local branch or tag by name, as determined by the method.
type GitNamedRefRequest struct {
	RepositoryRoot string `json:"repository_root,omitempty"`
	Name           string `json:"name"`
}

// GitBranchDeletionRequest carries a reviewed branch deletion, to do or to undo.
type GitBranchDeletionRequest struct {
	RepositoryRoot string                 `json:"repository_root,omitempty"`
	Branch         gitrepo.BranchDeletion `json:"branch"`
}

// GitBranchDeletionResult contains what the deletion takes away.
type GitBranchDeletionResult struct {
	Branch gitrepo.BranchDeletion `json:"branch"`
}

// GitRefListRequest selects the worktree whose tags or stashes to list.
type GitRefListRequest struct {
	RepositoryRoot string `json:"repository_root,omitempty"`
}

// GitTagsResult contains local tags and their object IDs.
type GitTagsResult struct {
	Tags []gitrepo.Tag `json:"tags"`
}

// GitCreateTagRequest supplies a name, optional target revision and optional annotation.
type GitCreateTagRequest struct {
	RepositoryRoot string `json:"repository_root,omitempty"`
	Name           string `json:"name"`
	Target         string `json:"target,omitempty"`
	Message        string `json:"message,omitempty"`
}

// GitStashesResult contains the stash list and its exact selection evidence.
type GitStashesResult struct {
	Stashes []gitrepo.Stash `json:"stashes"`
}

// GitCreateStashRequest selects the worktree and which changes to save.
type GitCreateStashRequest struct {
	RepositoryRoot string                     `json:"repository_root,omitempty"`
	Options        gitrepo.StashCreateOptions `json:"options"`
}

// GitApplyStashRequest binds apply to a selected stash and controls index restoration.
type GitApplyStashRequest struct {
	RepositoryRoot string                 `json:"repository_root,omitempty"`
	Selection      gitrepo.StashSelection `json:"selection"`
	RestoreIndex   bool                   `json:"restore_index"`
	NewBranch      string                 `json:"new_branch,omitempty"`
}

// GitDropStashRequest carries the exact selection evidence from GitStashes.
type GitDropStashRequest struct {
	RepositoryRoot string                 `json:"repository_root,omitempty"`
	Selection      gitrepo.StashSelection `json:"selection"`
}

// GitIgnoreRequest carries an exact preview from the selected repository.
type GitIgnoreRequest struct {
	Preview gitrepo.IgnorePreview `json:"preview"`
}
