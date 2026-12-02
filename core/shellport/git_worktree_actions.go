package shellport

import (
	"context"

	"crude/workspace"
)

// GitWorktreeActions is the optional host-owned worktree and patch surface.
// Paths are relative to the workspace root on the host that owns the repository,
// not to the selected Git worktree or the client process.
type GitWorktreeActions interface {
	ListWorktrees(ctx context.Context) ([]workspace.GitWorktree, error)
	CreateWorktree(ctx context.Context, branch, path string) (workspace.GitWorktree, error)
	ExportPatchFile(ctx context.Context, area workspace.GitChangeArea, path string) error
	CheckPatchSource(ctx context.Context, path, text string) (digest string, paths []string, err error)
	ApplyPatchSource(ctx context.Context, path, text, digest string) (safetyID string, err error)
}
