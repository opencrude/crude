package shellport

import (
	"context"

	"crude/workspace"
)

// GitRefActions is the optional local branch, tag and stash surface of a Git service.
// Each operation uses the same worktree as that service.
type GitRefActions interface {
	CreateBranch(ctx context.Context, name, startPoint string) error
	RenameBranch(ctx context.Context, oldName, newName string) error
	DeleteBranch(ctx context.Context, name string) error
	Tags(ctx context.Context) ([]workspace.GitTag, error)
	CreateTag(ctx context.Context, name, target, message string) error
	DeleteTag(ctx context.Context, name string) error
	Stashes(ctx context.Context) ([]workspace.GitStash, error)
	CreateStash(ctx context.Context, options workspace.GitStashCreateOptions) error
	ApplyStash(ctx context.Context, selection workspace.GitStashSelection, restoreIndex bool) error
	ApplyStashOnBranch(context.Context, workspace.GitStashSelection, string) error
	DropStash(ctx context.Context, selection workspace.GitStashSelection) error
}

var _ GitRefActions = (*workspace.GitService)(nil)
