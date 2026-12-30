package remote

import (
	"context"

	"crude/workspace/gitrepo"

	"crude/core/coreprotocol"
	"crude/core/shellport"
)

var _ shellport.GitRefActions = gitService{}

func (g gitService) CreateBranch(ctx context.Context, name, startPoint string) error {
	return g.w.call(ctx, coreprotocol.GitCreateBranch, &coreprotocol.GitCreateBranchRequest{
		RepositoryRoot: g.root, Name: name, StartPoint: startPoint,
	}, &coreprotocol.Empty{})
}

func (g gitService) RenameBranch(ctx context.Context, oldName, newName string) error {
	return g.w.call(ctx, coreprotocol.GitRenameBranch, &coreprotocol.GitRenameBranchRequest{
		RepositoryRoot: g.root, OldName: oldName, NewName: newName,
	}, &coreprotocol.Empty{})
}

func (g gitService) PreviewBranchDelete(ctx context.Context, name string) (gitrepo.BranchDeletion, error) {
	var out coreprotocol.GitBranchDeletionResult
	err := g.w.callCancellable(ctx, coreprotocol.GitPreviewBranchDelete, &coreprotocol.GitNamedRefRequest{RepositoryRoot: g.root, Name: name}, &out)
	return out.Branch, err
}

func (g gitService) DeleteBranch(ctx context.Context, reviewed gitrepo.BranchDeletion) error {
	return g.w.call(ctx, coreprotocol.GitDeleteBranch, &coreprotocol.GitBranchDeletionRequest{RepositoryRoot: g.root, Branch: reviewed}, &coreprotocol.Empty{})
}

func (g gitService) RestoreBranch(ctx context.Context, deleted gitrepo.BranchDeletion) error {
	return g.w.call(ctx, coreprotocol.GitRestoreBranch, &coreprotocol.GitBranchDeletionRequest{RepositoryRoot: g.root, Branch: deleted}, &coreprotocol.Empty{})
}

func (g gitService) Tags(ctx context.Context) ([]gitrepo.Tag, error) {
	var out coreprotocol.GitTagsResult
	err := g.w.callCancellable(ctx, coreprotocol.GitTags, &coreprotocol.GitRefListRequest{RepositoryRoot: g.root}, &out)
	return out.Tags, err
}

func (g gitService) CreateTag(ctx context.Context, name, target, message string) error {
	return g.w.call(ctx, coreprotocol.GitCreateTag, &coreprotocol.GitCreateTagRequest{
		RepositoryRoot: g.root, Name: name, Target: target, Message: message,
	}, &coreprotocol.Empty{})
}

func (g gitService) DeleteTag(ctx context.Context, name string) error {
	return g.w.call(ctx, coreprotocol.GitDeleteTag, &coreprotocol.GitNamedRefRequest{RepositoryRoot: g.root, Name: name}, &coreprotocol.Empty{})
}

func (g gitService) Stashes(ctx context.Context) ([]gitrepo.Stash, error) {
	var out coreprotocol.GitStashesResult
	err := g.w.callCancellable(ctx, coreprotocol.GitStashes, &coreprotocol.GitRefListRequest{RepositoryRoot: g.root}, &out)
	return out.Stashes, err
}

func (g gitService) CreateStash(ctx context.Context, options gitrepo.StashCreateOptions) error {
	return g.w.call(ctx, coreprotocol.GitCreateStash, &coreprotocol.GitCreateStashRequest{
		RepositoryRoot: g.root, Options: options,
	}, &coreprotocol.Empty{})
}

func (g gitService) ApplyStash(ctx context.Context, selection gitrepo.StashSelection, restoreIndex bool) error {
	return g.w.call(ctx, coreprotocol.GitApplyStash, &coreprotocol.GitApplyStashRequest{
		RepositoryRoot: g.root, Selection: selection, RestoreIndex: restoreIndex,
	}, &coreprotocol.Empty{})
}

func (g gitService) DropStash(ctx context.Context, selection gitrepo.StashSelection) error {
	return g.w.call(ctx, coreprotocol.GitDropStash, &coreprotocol.GitDropStashRequest{
		RepositoryRoot: g.root, Selection: selection,
	}, &coreprotocol.Empty{})
}

// PreviewGitIgnore reads the core host's ignore file for a selected path.
func (w *Workspace) PreviewGitIgnore(ctx context.Context, root, name string) (gitrepo.IgnorePreview, error) {
	var out coreprotocol.GitIgnoreRequest
	err := w.callCancellable(ctx, coreprotocol.GitPreviewIgnore, &coreprotocol.GitNamedRefRequest{RepositoryRoot: root, Name: name}, &out)
	return out.Preview, err
}

// ApplyGitIgnore requests one checked append on the host that owns the files.
func (w *Workspace) ApplyGitIgnore(ctx context.Context, v gitrepo.IgnorePreview) error {
	return w.call(ctx, coreprotocol.GitApplyIgnore, &coreprotocol.GitIgnoreRequest{Preview: v}, &coreprotocol.Empty{})
}

// ApplyStashOnBranch restores a stash on a new local branch without dropping it.
func (g gitService) ApplyStashOnBranch(ctx context.Context, selection gitrepo.StashSelection, name string) error {
	if name == "" {
		return gitrepo.ErrStashSelectionStale
	}
	return g.w.call(ctx, coreprotocol.GitApplyStash, &coreprotocol.GitApplyStashRequest{RepositoryRoot: g.root, Selection: selection, NewBranch: name, RestoreIndex: true}, &coreprotocol.Empty{})
}
