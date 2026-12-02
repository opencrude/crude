package core

import (
	"context"

	"crude/core/coreprotocol"
	"crude/workspace"
)

func gitRefActionsServiceReply(request coreprotocol.Request, git *workspace.GitService, canSelect bool) (func(context.Context) coreprotocol.Response, bool) {
	resolve := func(ctx context.Context, root string) (*workspace.GitService, error) {
		return resolveGitRepository(ctx, git, root, canSelect)
	}
	switch request.Method {
	case coreprotocol.GitCreateBranch:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitCreateBranchRequest) (coreprotocol.Empty, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.Empty{}, err
			}
			return coreprotocol.Empty{}, service.CreateBranch(ctx, in.Name, in.StartPoint)
		})
	case coreprotocol.GitRenameBranch:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitRenameBranchRequest) (coreprotocol.Empty, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.Empty{}, err
			}
			return coreprotocol.Empty{}, service.RenameBranch(ctx, in.OldName, in.NewName)
		})
	case coreprotocol.GitDeleteBranch, coreprotocol.GitDeleteTag:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitNamedRefRequest) (coreprotocol.Empty, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.Empty{}, err
			}
			if request.Method == coreprotocol.GitDeleteBranch {
				return coreprotocol.Empty{}, service.DeleteBranch(ctx, in.Name)
			}
			return coreprotocol.Empty{}, service.DeleteTag(ctx, in.Name)
		})
	case coreprotocol.GitTags:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitRefListRequest) (coreprotocol.GitTagsResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitTagsResult{}, err
			}
			tags, err := service.Tags(ctx)
			return coreprotocol.GitTagsResult{Tags: tags}, err
		})
	case coreprotocol.GitCreateTag:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitCreateTagRequest) (coreprotocol.Empty, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.Empty{}, err
			}
			return coreprotocol.Empty{}, service.CreateTag(ctx, in.Name, in.Target, in.Message)
		})
	case coreprotocol.GitStashes:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitRefListRequest) (coreprotocol.GitStashesResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitStashesResult{}, err
			}
			stashes, err := service.Stashes(ctx)
			return coreprotocol.GitStashesResult{Stashes: stashes}, err
		})
	case coreprotocol.GitCreateStash:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitCreateStashRequest) (coreprotocol.Empty, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.Empty{}, err
			}
			return coreprotocol.Empty{}, service.CreateStash(ctx, in.Options)
		})
	case coreprotocol.GitApplyStash:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitApplyStashRequest) (coreprotocol.Empty, error) {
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
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitDropStashRequest) (coreprotocol.Empty, error) {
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
