package coreprotocol

import (
	"crude/workspace/gitrepo"
)

const (
	// GitListWorktrees lists the worktrees registered with the selected repository.
	GitListWorktrees = "git.list_worktrees"
	// GitPreviewWorktree reviews a new worktree and the ignored files it copies.
	GitPreviewWorktree = "git.preview_worktree"
	// GitCreateWorktree creates a new local branch and checkout in or beside the workspace.
	GitCreateWorktree = "git.create_worktree"
	// GitExportPatch writes selected changes to a new file on the core host.
	GitExportPatch = "git.export_patch"
	// GitCheckPatch checks a host patch file without editing the worktree.
	GitCheckPatch = "git.check_patch"
	// GitApplyPatch applies a checked host patch without staging changes.
	GitApplyPatch = "git.apply_patch"
)

// GitListWorktreesRequest selects the repository whose worktrees to list.
type GitListWorktreesRequest struct {
	RepositoryRoot string `json:"repository_root"`
}

// GitListWorktreesResult contains the registered worktrees.
type GitListWorktreesResult struct {
	Worktrees []gitrepo.Worktree `json:"worktrees"`
}

// GitPreviewWorktreeRequest names the new branch and folder.
type GitPreviewWorktreeRequest struct {
	Setup          []string `json:"setup,omitempty"`
	RepositoryRoot string   `json:"repository_root"`
	Path           string   `json:"path"`
	Branch         string   `json:"branch"`
}

// GitPreviewWorktreeResult lists the ignored files that come along.
type GitPreviewWorktreeResult struct {
	Preview gitrepo.WorktreeIncludePreview `json:"preview"`
}

// GitCreateWorktreeRequest selects a source and a new workspace-relative folder
// and branch. Without the token of a preview no ignored file comes along.
type GitCreateWorktreeRequest struct {
	RepositoryRoot string   `json:"repository_root"`
	Path           string   `json:"path"`
	Branch         string   `json:"branch"`
	Token          string   `json:"token,omitempty"`
	Setup          []string `json:"setup,omitempty"`
}

// GitCreateWorktreeResult identifies the created worktree.
type GitCreateWorktreeResult struct {
	SetupProblem *Fault           `json:"setup_problem,omitempty"`
	Worktree     gitrepo.Worktree `json:"worktree"`
}

// GitExportPatchRequest selects a change area, exact change rows or one
// commit, and a new workspace-relative file.
type GitExportPatchRequest struct {
	RepositoryRoot string             `json:"repository_root"`
	Path           string             `json:"path"`
	Area           gitrepo.ChangeArea `json:"area"`
	Commit         string             `json:"commit,omitempty"`
	Changes        []gitrepo.Change   `json:"changes,omitempty"`
}

// GitCheckPatchRequest selects a host file or supplies clipboard text, never both.
type GitCheckPatchRequest struct {
	RepositoryRoot string `json:"repository_root"`
	Path           string `json:"path"`
	Text           string `json:"text,omitempty"`
}

// GitCheckPatchResult names the checked files and identifies the original patch bytes.
type GitCheckPatchResult struct {
	Digest string   `json:"digest"`
	Paths  []string `json:"paths"`
}

// GitApplyPatchRequest binds a file or pasted patch to the reviewed digest.
type GitApplyPatchRequest struct {
	RepositoryRoot string `json:"repository_root"`
	Path           string `json:"path"`
	Text           string `json:"text,omitempty"`
	Digest         string `json:"digest"`
}

// GitApplyPatchResult identifies the Local History safety copy.
type GitApplyPatchResult struct {
	SafetyID string `json:"safety_id"`
}
