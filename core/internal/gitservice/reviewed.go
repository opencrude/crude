package gitservice

import (
	"context"

	"crude/core/coreprotocol"
	"crude/workspace/gitrepo"
)

func prepareReviewed(request coreprotocol.Request, git *gitrepo.Service, canSelect bool) (func(context.Context) coreprotocol.Response, bool) {
	resolve := func(ctx context.Context, root string) (*gitrepo.Service, error) {
		return ResolveRepository(ctx, git, root, canSelect)
	}
	switch request.Method {
	case coreprotocol.GitPreviewBranchRebase:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitPreviewBranchRebaseRequest) (coreprotocol.GitPreviewBranchRebaseResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitPreviewBranchRebaseResult{}, err
			}
			value, err := service.PreviewBranchRebase(ctx, in.Rebase)
			return coreprotocol.GitPreviewBranchRebaseResult{Preview: value}, err
		})
	case coreprotocol.GitApplyBranchRebase:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitApplyBranchRebaseRequest) (coreprotocol.GitApplyBranchRebaseResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitApplyBranchRebaseResult{}, err
			}
			value, err := service.ApplyBranchRebase(ctx, in.Rebase, in.Token)
			return coreprotocol.GitApplyBranchRebaseResult{Sync: value}, err
		})
	case coreprotocol.GitPreviewCommitExtract:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitPreviewCommitExtractRequest) (coreprotocol.GitPreviewCommitExtractResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitPreviewCommitExtractResult{}, err
			}
			value, err := service.PreviewCommitExtract(ctx, in.Extract)
			return coreprotocol.GitPreviewCommitExtractResult{Preview: value}, err
		})
	case coreprotocol.GitRemoteTags:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitRemoteTagsRequest) (coreprotocol.GitRemoteTagsResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitRemoteTagsResult{}, err
			}
			value, err := service.RemoteTags(ctx, in.Remote)
			return coreprotocol.GitRemoteTagsResult{Tags: value}, err
		})
	case coreprotocol.GitDeleteLocalTagReviewed:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitDeleteLocalTagReviewedRequest) (coreprotocol.GitDeleteLocalTagReviewedResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitDeleteLocalTagReviewedResult{}, err
			}
			value, err := service.DeleteLocalTagReviewed(ctx, in.Tag)
			return coreprotocol.GitDeleteLocalTagReviewedResult{Deleted: value}, err
		})
	case coreprotocol.GitDeleteRemoteTagRecoverable:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitDeleteRemoteTagRecoverableRequest) (coreprotocol.GitDeleteRemoteTagRecoverableResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitDeleteRemoteTagRecoverableResult{}, err
			}
			value, err := service.DeleteRemoteTagRecoverable(ctx, in.Review)
			return coreprotocol.GitDeleteRemoteTagRecoverableResult{Deleted: value}, err
		})
	case coreprotocol.GitRestoreDeletedTag:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitRestoreDeletedTagRequest) (coreprotocol.Empty, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.Empty{}, err
			}
			return coreprotocol.Empty{}, service.RestoreDeletedTag(ctx, in.Deleted)
		})
	case coreprotocol.GitListRevisionDirectory:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitListRevisionDirectoryRequest) (coreprotocol.GitListRevisionDirectoryResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitListRevisionDirectoryResult{}, err
			}
			value, err := service.ListRevisionDirectory(ctx, in.Directory)
			return coreprotocol.GitListRevisionDirectoryResult{Page: value}, err
		})
	case coreprotocol.GitReadSigningSettings:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitReadSigningSettingsRequest) (coreprotocol.GitReadSigningSettingsResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitReadSigningSettingsResult{}, err
			}
			value, err := service.ReadSigningSettings(ctx)
			return coreprotocol.GitReadSigningSettingsResult{Settings: value}, err
		})
	case coreprotocol.GitApplySigningSettings:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitApplySigningSettingsRequest) (coreprotocol.Empty, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.Empty{}, err
			}
			return coreprotocol.Empty{}, service.ApplySigningSettings(ctx, in.Token, in.Edits)
		})
	case coreprotocol.GitPreviewSubmoduleUpdate:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitPreviewSubmoduleUpdateRequest) (coreprotocol.GitPreviewSubmoduleUpdateResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitPreviewSubmoduleUpdateResult{}, err
			}
			value, err := service.PreviewSubmoduleUpdate(ctx)
			return coreprotocol.GitPreviewSubmoduleUpdateResult{Plan: value}, err
		})
	default:
		return nil, false
	}
}
