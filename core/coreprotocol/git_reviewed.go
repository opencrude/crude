package coreprotocol

import "crude/workspace/gitrepo"

// The reviewed Git actions: each one reads a preview first and then applies
// exactly what the person saw.
const (
	// GitPreviewBranchRebase reviews a move of the checked-out branch onto another commit.
	GitPreviewBranchRebase = "git.preview_branch_rebase"
	// GitApplyBranchRebase starts the reviewed rebase.
	GitApplyBranchRebase = "git.apply_branch_rebase"
	// GitPreviewCommitExtract reviews changes that leave a commit.
	GitPreviewCommitExtract = "git.preview_commit_extract"
	// GitApplyCommitExtract takes the reviewed changes out of the commit.
	GitApplyCommitExtract = "git.apply_commit_extract"
	// GitRemoteTags lists the tags of a server.
	GitRemoteTags = "git.remote_tags"
	// GitDeleteLocalTagReviewed deletes the exact local tag and returns what a restore needs.
	GitDeleteLocalTagReviewed = "git.delete_local_tag_reviewed"
	// GitDeleteRemoteTagRecoverable deletes the reviewed tag on a server and returns what a restore needs.
	GitDeleteRemoteTagRecoverable = "git.delete_remote_tag_recoverable"
	// GitRestoreDeletedTag puts a deleted tag back.
	GitRestoreDeletedTag = "git.restore_deleted_tag"
	// GitListRevisionDirectory lists one folder of the project at a commit.
	GitListRevisionDirectory = "git.list_revision_directory"
	// GitReadSigningSettings reads how the repository signs commits and tags.
	GitReadSigningSettings = "git.read_signing_settings"
	// GitApplySigningSettings changes the reviewed signing settings of the repository.
	GitApplySigningSettings = "git.apply_signing_settings"
	// GitPreviewSubmoduleUpdate lists the submodules that are not at the commit of their parent.
	GitPreviewSubmoduleUpdate = "git.preview_submodule_update"
	// GitApplySubmoduleUpdate moves the reviewed submodules to the commit of their parent.
	GitApplySubmoduleUpdate = "git.apply_submodule_update"
)

// GitPreviewBranchRebaseRequest selects the worktree and the action.
type GitPreviewBranchRebaseRequest struct {
	RepositoryRoot string               `json:"repository_root,omitempty"`
	Rebase         gitrepo.BranchRebase `json:"rebase"`
}

// GitPreviewBranchRebaseResult is the answer of GitPreviewBranchRebase.
type GitPreviewBranchRebaseResult struct {
	Preview gitrepo.BranchRebasePreview `json:"preview"`
}

// GitApplyBranchRebaseRequest selects the worktree and the action.
type GitApplyBranchRebaseRequest struct {
	RepositoryRoot string               `json:"repository_root,omitempty"`
	Rebase         gitrepo.BranchRebase `json:"rebase"`
	Token          string               `json:"token"`
}

// GitApplyBranchRebaseResult is the answer of GitApplyBranchRebase.
type GitApplyBranchRebaseResult struct {
	Sync gitrepo.SyncResult `json:"sync"`
}

// GitPreviewCommitExtractRequest selects the worktree and the action.
type GitPreviewCommitExtractRequest struct {
	RepositoryRoot string                `json:"repository_root,omitempty"`
	Extract        gitrepo.CommitExtract `json:"extract"`
}

// GitPreviewCommitExtractResult is the answer of GitPreviewCommitExtract.
type GitPreviewCommitExtractResult struct {
	Preview gitrepo.ExtractPreview `json:"preview"`
}

// GitApplyCommitExtractRequest selects the worktree and the action.
type GitApplyCommitExtractRequest struct {
	RepositoryRoot string                `json:"repository_root,omitempty"`
	Extract        gitrepo.CommitExtract `json:"extract"`
	Token          string                `json:"token"`
}

// GitApplyCommitExtractResult is the answer of GitApplyCommitExtract.
type GitApplyCommitExtractResult struct {
	Extracted gitrepo.ExtractResult `json:"extracted"`
}

// GitRemoteTagsRequest selects the worktree and the action.
type GitRemoteTagsRequest struct {
	RepositoryRoot string `json:"repository_root,omitempty"`
	Remote         string `json:"remote"`
}

// GitRemoteTagsResult is the answer of GitRemoteTags.
type GitRemoteTagsResult struct {
	Tags []gitrepo.Tag `json:"tags"`
}

// GitDeleteLocalTagReviewedRequest selects the worktree and the action.
type GitDeleteLocalTagReviewedRequest struct {
	RepositoryRoot string      `json:"repository_root,omitempty"`
	Tag            gitrepo.Tag `json:"tag"`
}

// GitDeleteLocalTagReviewedResult is the answer of GitDeleteLocalTagReviewed.
type GitDeleteLocalTagReviewedResult struct {
	Deleted gitrepo.DeletedTag `json:"deleted"`
}

// GitDeleteRemoteTagRecoverableRequest selects the worktree and the action.
type GitDeleteRemoteTagRecoverableRequest struct {
	RepositoryRoot string                    `json:"repository_root,omitempty"`
	Review         gitrepo.RemoteTagDeletion `json:"review"`
}

// GitDeleteRemoteTagRecoverableResult is the answer of GitDeleteRemoteTagRecoverable.
type GitDeleteRemoteTagRecoverableResult struct {
	Deleted gitrepo.DeletedTag `json:"deleted"`
}

// GitRestoreDeletedTagRequest selects the worktree and the action.
type GitRestoreDeletedTagRequest struct {
	RepositoryRoot string             `json:"repository_root,omitempty"`
	Deleted        gitrepo.DeletedTag `json:"deleted"`
}

// GitListRevisionDirectoryRequest selects the worktree and the action.
type GitListRevisionDirectoryRequest struct {
	RepositoryRoot string                    `json:"repository_root,omitempty"`
	Directory      gitrepo.RevisionDirectory `json:"directory"`
}

// GitListRevisionDirectoryResult is the answer of GitListRevisionDirectory.
type GitListRevisionDirectoryResult struct {
	Page gitrepo.RevisionPage `json:"page"`
}

// GitReadSigningSettingsRequest selects the worktree.
type GitReadSigningSettingsRequest struct {
	RepositoryRoot string `json:"repository_root,omitempty"`
}

// GitReadSigningSettingsResult is the answer of GitReadSigningSettings.
type GitReadSigningSettingsResult struct {
	Settings gitrepo.SigningSettings `json:"settings"`
}

// GitApplySigningSettingsRequest selects the worktree and the action.
type GitApplySigningSettingsRequest struct {
	RepositoryRoot string                `json:"repository_root,omitempty"`
	Token          string                `json:"token"`
	Edits          []gitrepo.SigningEdit `json:"edits"`
}

// GitPreviewSubmoduleUpdateRequest selects the worktree.
type GitPreviewSubmoduleUpdateRequest struct {
	RepositoryRoot string `json:"repository_root,omitempty"`
}

// GitPreviewSubmoduleUpdateResult is the answer of GitPreviewSubmoduleUpdate.
type GitPreviewSubmoduleUpdateResult struct {
	Plan gitrepo.SubmodulePlan `json:"plan"`
}

// GitApplySubmoduleUpdateRequest selects the worktree and the action.
type GitApplySubmoduleUpdateRequest struct {
	RepositoryRoot string                `json:"repository_root,omitempty"`
	Plan           gitrepo.SubmodulePlan `json:"plan"`
}

// GitApplySubmoduleUpdateResult is the answer of GitApplySubmoduleUpdate.
type GitApplySubmoduleUpdateResult struct {
	Plan gitrepo.SubmodulePlan `json:"plan"`
}
