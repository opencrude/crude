package shellport

import (
	"context"

	"crude/workspace/gitrepo"
)

// GitWorktreeActions is the optional host-owned worktree and patch surface.
// Paths are relative to the workspace root on the host that owns the repository,
// not to the selected Git worktree or the client process.
type GitWorktreeActions interface {
	ListWorktrees(ctx context.Context) ([]gitrepo.Worktree, error)
	CreateWorktree(ctx context.Context, branch, path string) (gitrepo.Worktree, error)
	ExportPatchFile(ctx context.Context, area gitrepo.ChangeArea, path string) error
	// ExportCommitPatchFile writes one commit as a mail patch.
	ExportCommitPatchFile(ctx context.Context, commit, path string) error
	// ExportSelectedPatchFile writes exact change rows as one patch.
	ExportSelectedPatchFile(ctx context.Context, changes []gitrepo.Change, path string) error
	CheckPatchSource(ctx context.Context, path, text string) (digest string, paths []string, err error)
	ApplyPatchSource(ctx context.Context, path, text, digest string) (safetyID string, err error)
}
