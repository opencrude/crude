package gitservice

import (
	"context"

	"crude/workspace/gitrepo"

	"crude/core/coreprotocol"
)

func prepareRefActions(request coreprotocol.Request, git *gitrepo.Service, canSelect bool) (func(context.Context) coreprotocol.Response, bool) {
	resolve := func(ctx context.Context, root string) (*gitrepo.Service, error) {
		return ResolveRepository(ctx, git, root, canSelect)
	}
	switch request.Method {
	case coreprotocol.GitCreateBranch:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitCreateBranchRequest) (coreprotocol.Empty, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.Empty{}, err
			}
			return coreprotocol.Empty{}, service.CreateBranch(ctx, in.Name, in.StartPoint)
		})
	case coreprotocol.GitRenameBranch:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitRenameBranchRequest) (coreprotocol.Empty, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.Empty{}, err
			}
			return coreprotocol.Empty{}, service.RenameBranch(ctx, in.OldName, in.NewName)
		})
	case coreprotocol.GitPreviewBranchDelete:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitNamedRefRequest) (coreprotocol.GitBranchDeletionResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitBranchDeletionResult{}, err
			}
			branch, err := service.PreviewBranchDelete(ctx, in.Name)
			return coreprotocol.GitBranchDeletionResult{Branch: branch}, err
		})
	case coreprotocol.GitDeleteBranch, coreprotocol.GitRestoreBranch:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitBranchDeletionRequest) (coreprotocol.Empty, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.Empty{}, err
			}
			if request.Method == coreprotocol.GitRestoreBranch {
				return coreprotocol.Empty{}, service.RestoreBranch(ctx, in.Branch)
			}
			return coreprotocol.Empty{}, service.DeleteBranch(ctx, in.Branch)
		})
	case coreprotocol.GitDeleteTag:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitNamedRefRequest) (coreprotocol.Empty, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.Empty{}, err
			}
			return coreprotocol.Empty{}, service.DeleteTag(ctx, in.Name)
		})
	case coreprotocol.GitTags:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitRefListRequest) (coreprotocol.GitTagsResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitTagsResult{}, err
			}
			tags, err := service.Tags(ctx)
			return coreprotocol.GitTagsResult{Tags: tags}, err
		})
	case coreprotocol.GitCreateTag:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitCreateTagRequest) (coreprotocol.Empty, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.Empty{}, err
			}
			return coreprotocol.Empty{}, service.CreateTag(ctx, in.Name, in.Target, in.Message)
		})
	case coreprotocol.GitStashes:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitRefListRequest) (coreprotocol.GitStashesResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitStashesResult{}, err
			}
			stashes, err := service.Stashes(ctx)
			return coreprotocol.GitStashesResult{Stashes: stashes}, err
		})
	case coreprotocol.GitCreateStash:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitCreateStashRequest) (coreprotocol.Empty, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.Empty{}, err
			}
			return coreprotocol.Empty{}, service.CreateStash(ctx, in.Options)
		})
	case coreprotocol.GitApplyStash:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitApplyStashRequest) (coreprotocol.Empty, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.Empty{}, err
			}
			if in.NewBranch != "" {
				return coreprotocol.Empty{}, service.ApplyStashOnBranch(ctx, in.Selection, in.NewBranch)
			}
			return coreprotocol.Empty{}, service.ApplyStash(ctx, in.Selection, in.RestoreIndex)
		})
	case coreprotocol.GitDropStash:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitDropStashRequest) (coreprotocol.Empty, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.Empty{}, err
			}
			return coreprotocol.Empty{}, service.DropStash(ctx, in.Selection)
		})
	default:
		return nil, false
	}
}
