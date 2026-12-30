package remote

import (
	"context"

	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/workspace/gitrepo"
)

var _ shellport.GitSimpleConflicts = (*Workspace)(nil)
var _ shellport.GitChangeReview = gitService{}

// PreviewSimpleConflictsAt checks the selected repository without writing it.
func (w *Workspace) PreviewSimpleConflictsAt(ctx context.Context, root string) (gitrepo.SimpleConflicts, error) {
	var out coreprotocol.GitSimpleConflictsResult
	err := w.callCancellable(ctx, coreprotocol.GitPreviewSimpleConflicts, &coreprotocol.GitSimpleConflictsRequest{RepositoryRoot: root}, &out)
	return out.View, err
}

// ApplySimpleConflictsAt submits the exact preview to the recovery owner.
func (w *Workspace) ApplySimpleConflictsAt(ctx context.Context, root string, reviewed gitrepo.SimpleConflicts) (gitrepo.SimpleConflicts, error) {
	var out coreprotocol.GitSimpleConflictsResult
	err := w.call(ctx, coreprotocol.GitApplySimpleConflicts, &coreprotocol.GitSimpleConflictsRequest{RepositoryRoot: root, Reviewed: reviewed}, &out)
	return out.View, err
}

func (g gitService) SelectedPatch(ctx context.Context, changes []gitrepo.Change) ([]byte, error) {
	var out coreprotocol.GitSelectedPatchResult
	err := g.w.callCancellable(ctx, coreprotocol.GitSelectedPatch, &coreprotocol.GitSelectedPatchRequest{RepositoryRoot: g.root, Changes: changes}, &out)
	return out.Patch, err
}

func (g gitService) CompareWorkingTree(ctx context.Context, commit string) (gitrepo.BranchComparison, error) {
	var out coreprotocol.GitCompareBranchesResult
	err := g.w.callCancellable(ctx, coreprotocol.GitCompareWorkingTree, &coreprotocol.GitCommitRequest{RepositoryRoot: g.root, Commit: commit}, &out)
	return out.Comparison, err
}
