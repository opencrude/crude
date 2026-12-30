package shellport

import (
	"context"

	"crude/workspace/gitrepo"
)

// GitRefActions is the optional local branch, tag and stash surface of a Git service.
// Each operation uses the same worktree as that service.
type GitRefActions interface {
	CreateBranch(ctx context.Context, name, startPoint string) error
	RenameBranch(ctx context.Context, oldName, newName string) error
	PreviewBranchDelete(ctx context.Context, name string) (gitrepo.BranchDeletion, error)
	DeleteBranch(ctx context.Context, reviewed gitrepo.BranchDeletion) error
	RestoreBranch(ctx context.Context, deleted gitrepo.BranchDeletion) error
	Tags(ctx context.Context) ([]gitrepo.Tag, error)
	CreateTag(ctx context.Context, name, target, message string) error
	DeleteTag(ctx context.Context, name string) error
	Stashes(ctx context.Context) ([]gitrepo.Stash, error)
	CreateStash(ctx context.Context, options gitrepo.StashCreateOptions) error
	ApplyStash(ctx context.Context, selection gitrepo.StashSelection, restoreIndex bool) error
	ApplyStashOnBranch(context.Context, gitrepo.StashSelection, string) error
	DropStash(ctx context.Context, selection gitrepo.StashSelection) error
}

var _ GitRefActions = (*gitrepo.Service)(nil)
