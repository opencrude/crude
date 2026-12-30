package shellport

import (
	"context"

	"crude/workspace/gitrepo"
)

// GitSimpleConflicts uses the workspace's document and Local History owners.
type GitSimpleConflicts interface {
	PreviewSimpleConflictsAt(ctx context.Context, root string) (gitrepo.SimpleConflicts, error)
	ApplySimpleConflictsAt(ctx context.Context, root string, reviewed gitrepo.SimpleConflicts) (gitrepo.SimpleConflicts, error)
}

// GitChangeReview exposes read-only patch and working tree comparisons.
type GitChangeReview interface {
	SelectedPatch(ctx context.Context, changes []gitrepo.Change) ([]byte, error)
	CompareWorkingTree(ctx context.Context, commit string) (gitrepo.BranchComparison, error)
}

var _ GitSimpleConflicts = (*local)(nil)
var _ GitChangeReview = (*gitrepo.Service)(nil)

func (l *local) conflictRepository(root string) (*gitrepo.Service, error) {
	if root == "" {
		return l.ws.Git, nil
	}
	return l.ws.Git.Repository(root)
}

func (l *local) PreviewSimpleConflictsAt(ctx context.Context, root string) (gitrepo.SimpleConflicts, error) {
	s, err := l.conflictRepository(root)
	if err != nil {
		return gitrepo.SimpleConflicts{}, err
	}
	return s.PreviewSimpleConflicts(ctx)
}

func (l *local) ApplySimpleConflictsAt(ctx context.Context, root string, reviewed gitrepo.SimpleConflicts) (gitrepo.SimpleConflicts, error) {
	s, err := l.conflictRepository(root)
	if err != nil {
		return gitrepo.SimpleConflicts{}, err
	}
	return s.ApplySimpleConflicts(ctx, l.ws.LocalHistory, l.ws.LiveDocuments.HistoryMutationGuard(), reviewed)
}
