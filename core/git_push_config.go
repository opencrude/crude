package core

import (
	"context"

	"crude/core/coreprotocol"
	"crude/workspace"
)

func gitPushConfigServiceReply(request coreprotocol.Request, git *workspace.GitService, canSelect bool) (func(context.Context) coreprotocol.Response, bool) {
	resolve := func(ctx context.Context, root string) (*workspace.GitService, error) {
		return resolveGitRepository(ctx, git, root, canSelect)
	}
	switch request.Method {
	case coreprotocol.GitPreviewPushURL:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitPreviewPushURLRequest) (coreprotocol.GitPreviewPushURLResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitPreviewPushURLResult{}, err
			}
			preview, err := service.PreviewPushURL(ctx, in.Remote, in.URL)
			return coreprotocol.GitPreviewPushURLResult{Preview: preview}, err
		})
	case coreprotocol.GitSetPushURLReviewed:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitSetPushURLReviewedRequest) (coreprotocol.Empty, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.Empty{}, err
			}
			return coreprotocol.Empty{}, service.SetPushURLReviewed(ctx, in.Preview)
		})
	case coreprotocol.GitPreviewTagPush:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitPreviewTagPushRequest) (coreprotocol.GitPreviewTagPushResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitPreviewTagPushResult{}, err
			}
			preview, err := service.PreviewTagPush(ctx, in.Remote, in.Tag)
			return coreprotocol.GitPreviewTagPushResult{Preview: preview}, err
		})
	case coreprotocol.GitPushTagReviewed:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.GitPushTagReviewedRequest) (coreprotocol.Empty, error) {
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
