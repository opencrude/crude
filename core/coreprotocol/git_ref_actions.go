package coreprotocol

import "crude/workspace"

const (
	// GitCreateBranch creates a local branch without checking it out.
	GitCreateBranch = "git.create_branch"
	// GitRenameBranch moves a local branch without replacing another branch.
	GitRenameBranch = "git.rename_branch"
	// GitDeleteBranch requests a non-forced local branch deletion.
	GitDeleteBranch = "git.delete_branch"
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

// GitRefListRequest selects the worktree whose tags or stashes to list.
type GitRefListRequest struct {
	RepositoryRoot string `json:"repository_root,omitempty"`
}

// GitTagsResult contains local tags and their object IDs.
type GitTagsResult struct {
	Tags []workspace.GitTag `json:"tags"`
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
	Stashes []workspace.GitStash `json:"stashes"`
}

// GitCreateStashRequest selects the worktree and which changes to save.
type GitCreateStashRequest struct {
	RepositoryRoot string                          `json:"repository_root,omitempty"`
	Options        workspace.GitStashCreateOptions `json:"options"`
}

// GitApplyStashRequest binds apply to a selected stash and controls index restoration.
type GitApplyStashRequest struct {
	RepositoryRoot string                      `json:"repository_root,omitempty"`
	Selection      workspace.GitStashSelection `json:"selection"`
	RestoreIndex   bool                        `json:"restore_index"`
}

// GitDropStashRequest carries the exact selection evidence from GitStashes.
type GitDropStashRequest struct {
	RepositoryRoot string                      `json:"repository_root,omitempty"`
	Selection      workspace.GitStashSelection `json:"selection"`
}
