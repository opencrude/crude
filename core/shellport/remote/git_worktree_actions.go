package remote

import (
	"context"

	"crude/workspace/gitrepo"

	"crude/core/coreprotocol"
	"crude/core/shellport"
)

var _ shellport.GitWorktreeActions = gitService{}

func (g gitService) ListWorktrees(ctx context.Context) ([]gitrepo.Worktree, error) {
	var out coreprotocol.GitListWorktreesResult
	err := g.w.callCancellable(ctx, coreprotocol.GitListWorktrees, &coreprotocol.GitListWorktreesRequest{RepositoryRoot: g.root}, &out)
	return out.Worktrees, err
}

func (g gitService) CreateWorktree(ctx context.Context, branch, path string) (gitrepo.Worktree, error) {
	var out coreprotocol.GitCreateWorktreeResult
	err := g.w.call(ctx, coreprotocol.GitCreateWorktree, &coreprotocol.GitCreateWorktreeRequest{RepositoryRoot: g.root, Path: path, Branch: branch}, &out)
	return out.Worktree, err
}

func (g gitService) ExportPatchFile(ctx context.Context, area gitrepo.ChangeArea, path string) error {
	return g.w.call(ctx, coreprotocol.GitExportPatch, &coreprotocol.GitExportPatchRequest{RepositoryRoot: g.root, Path: path, Area: area}, &coreprotocol.Empty{})
}

func (g gitService) ExportCommitPatchFile(ctx context.Context, commit, path string) error {
	return g.w.call(ctx, coreprotocol.GitExportPatch, &coreprotocol.GitExportPatchRequest{RepositoryRoot: g.root, Path: path, Commit: commit}, &coreprotocol.Empty{})
}

func (g gitService) ExportSelectedPatchFile(ctx context.Context, changes []gitrepo.Change, path string) error {
	return g.w.call(ctx, coreprotocol.GitExportPatch, &coreprotocol.GitExportPatchRequest{RepositoryRoot: g.root, Path: path, Changes: changes}, &coreprotocol.Empty{})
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
