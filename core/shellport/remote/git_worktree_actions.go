package remote

import (
	"context"

	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/workspace"
)

var _ shellport.GitWorktreeActions = gitService{}

func (g gitService) ListWorktrees(ctx context.Context) ([]workspace.GitWorktree, error) {
	var out coreprotocol.GitListWorktreesResult
	err := g.w.callCancellable(ctx, coreprotocol.GitListWorktrees, &coreprotocol.GitListWorktreesRequest{RepositoryRoot: g.root}, &out)
	return out.Worktrees, err
}

func (g gitService) CreateWorktree(ctx context.Context, branch, path string) (workspace.GitWorktree, error) {
	var out coreprotocol.GitCreateWorktreeResult
	err := g.w.call(ctx, coreprotocol.GitCreateWorktree, &coreprotocol.GitCreateWorktreeRequest{RepositoryRoot: g.root, Path: path, Branch: branch}, &out)
	return out.Worktree, err
}

func (g gitService) ExportPatchFile(ctx context.Context, area workspace.GitChangeArea, path string) error {
	return g.w.call(ctx, coreprotocol.GitExportPatch, &coreprotocol.GitExportPatchRequest{RepositoryRoot: g.root, Path: path, Area: area}, &coreprotocol.Empty{})
}

func (g gitService) CheckPatchSource(ctx context.Context, path, text string) (string, []string, error) {
	var out coreprotocol.GitCheckPatchResult
	err := g.w.callCancellable(ctx, coreprotocol.GitCheckPatch, &coreprotocol.GitCheckPatchRequest{RepositoryRoot: g.root, Path: path, Text: text}, &out)
	return out.Digest, out.Paths, err
}

func (g gitService) ApplyPatchSource(ctx context.Context, path, text, digest string) (string, error) {
	var out coreprotocol.GitApplyPatchResult
	err := g.w.call(ctx, coreprotocol.GitApplyPatch, &coreprotocol.GitApplyPatchRequest{RepositoryRoot: g.root, Path: path, Text: text, Digest: digest}, &out)
	return out.SafetyID, err
}
