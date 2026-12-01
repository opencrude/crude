package remote

import (
	"context"

	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/workspace"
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

func (g gitService) DeleteBranch(ctx context.Context, name string) error {
	return g.w.call(ctx, coreprotocol.GitDeleteBranch, &coreprotocol.GitNamedRefRequest{RepositoryRoot: g.root, Name: name}, &coreprotocol.Empty{})
}

func (g gitService) Tags(ctx context.Context) ([]workspace.GitTag, error) {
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

func (g gitService) Stashes(ctx context.Context) ([]workspace.GitStash, error) {
	var out coreprotocol.GitStashesResult
	err := g.w.callCancellable(ctx, coreprotocol.GitStashes, &coreprotocol.GitRefListRequest{RepositoryRoot: g.root}, &out)
	return out.Stashes, err
}

func (g gitService) CreateStash(ctx context.Context, options workspace.GitStashCreateOptions) error {
	return g.w.call(ctx, coreprotocol.GitCreateStash, &coreprotocol.GitCreateStashRequest{
		RepositoryRoot: g.root, Options: options,
	}, &coreprotocol.Empty{})
}

func (g gitService) ApplyStash(ctx context.Context, selection workspace.GitStashSelection, restoreIndex bool) error {
	return g.w.call(ctx, coreprotocol.GitApplyStash, &coreprotocol.GitApplyStashRequest{
		RepositoryRoot: g.root, Selection: selection, RestoreIndex: restoreIndex,
	}, &coreprotocol.Empty{})
}

func (g gitService) DropStash(ctx context.Context, selection workspace.GitStashSelection) error {
	return g.w.call(ctx, coreprotocol.GitDropStash, &coreprotocol.GitDropStashRequest{
		RepositoryRoot: g.root, Selection: selection,
	}, &coreprotocol.Empty{})
}
