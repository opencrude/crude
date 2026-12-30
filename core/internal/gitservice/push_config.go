package gitservice

import (
	"context"

	"crude/workspace/gitrepo"

	"crude/core/coreprotocol"
)

func preparePushConfig(request coreprotocol.Request, git *gitrepo.Service, canSelect bool) (func(context.Context) coreprotocol.Response, bool) {
	resolve := func(ctx context.Context, root string) (*gitrepo.Service, error) {
		return ResolveRepository(ctx, git, root, canSelect)
	}
	switch request.Method {
	case coreprotocol.GitPreviewPushURL:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitPreviewPushURLRequest) (coreprotocol.GitPreviewPushURLResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitPreviewPushURLResult{}, err
			}
			preview, err := service.PreviewPushURL(ctx, in.Remote, in.URL)
			return coreprotocol.GitPreviewPushURLResult{Preview: preview}, err
		})
	case coreprotocol.GitSetPushURLReviewed:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitSetPushURLReviewedRequest) (coreprotocol.Empty, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.Empty{}, err
			}
			return coreprotocol.Empty{}, service.SetPushURLReviewed(ctx, in.Preview)
		})
	case coreprotocol.GitPreviewRemoteTagDelete:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitPreviewTagPushRequest) (coreprotocol.GitRemoteTagDeleteResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitRemoteTagDeleteResult{}, err
			}
			preview, err := service.PreviewRemoteTagDelete(ctx, in.Remote, in.Tag)
			return coreprotocol.GitRemoteTagDeleteResult{Preview: preview}, err
		})
	case coreprotocol.GitDeleteRemoteTag:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitDeleteRemoteTagRequest) (coreprotocol.Empty, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.Empty{}, err
			}
			return coreprotocol.Empty{}, service.DeleteRemoteTag(ctx, in.Preview)
		})
	case coreprotocol.GitPreviewTagPush:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitPreviewTagPushRequest) (coreprotocol.GitPreviewTagPushResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitPreviewTagPushResult{}, err
			}
			preview, err := service.PreviewTagPush(ctx, in.Remote, in.Tag)
			return coreprotocol.GitPreviewTagPushResult{Preview: preview}, err
		})
	case coreprotocol.GitPushTagReviewed:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitPushTagReviewedRequest) (coreprotocol.Empty, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.Empty{}, err
			}
			return coreprotocol.Empty{}, service.PushTagReviewed(ctx, in.Preview)
		})
	default:
		return nil, false
	}
}
