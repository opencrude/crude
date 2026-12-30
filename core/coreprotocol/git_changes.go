package coreprotocol

import "crude/workspace/gitrepo"

const (
	// GitPreviewSimpleConflicts reads the conflicts Crude can resolve.
	GitPreviewSimpleConflicts = "git.preview_simple_conflicts"
	// GitApplySimpleConflicts applies only reviewed automatic resolutions.
	GitApplySimpleConflicts = "git.apply_simple_conflicts"
	// GitSelectedPatch builds a patch for selected change rows.
	GitSelectedPatch = "git.selected_patch"
	// GitCompareWorkingTree compares a pinned commit with disk.
	GitCompareWorkingTree = "git.compare_working_tree"
)

// GitSimpleConflictsRequest selects the worktree and, for apply, its review.
type GitSimpleConflictsRequest struct {
	RepositoryRoot string                  `json:"repository_root,omitempty"`
	Reviewed       gitrepo.SimpleConflicts `json:"reviewed"`
}

// GitSimpleConflictsResult returns a decision for each conflicted file.
type GitSimpleConflictsResult struct {
	View gitrepo.SimpleConflicts `json:"view"`
}

// GitSelectedPatchRequest preserves the chosen area for every path.
type GitSelectedPatchRequest struct {
	RepositoryRoot string           `json:"repository_root,omitempty"`
	Changes        []gitrepo.Change `json:"changes"`
}

// GitSelectedPatchResult preserves the patch bytes across the transport.
type GitSelectedPatchResult struct {
	Patch []byte `json:"patch"`
}
