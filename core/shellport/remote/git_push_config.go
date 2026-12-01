package remote

import (
	"context"

	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/workspace"
)

var _ shellport.GitPushConfig = gitService{}

func (g gitService) PreviewPushURL(ctx context.Context, remote, url string) (workspace.GitPushURLPreview, error) {
	var out coreprotocol.GitPreviewPushURLResult
	err := g.w.callCancellable(ctx, coreprotocol.GitPreviewPushURL, &coreprotocol.GitPreviewPushURLRequest{
		RepositoryRoot: g.root, Remote: remote, URL: url,
	}, &out)
	return out.Preview, err
}

func (g gitService) SetPushURLReviewed(ctx context.Context, preview workspace.GitPushURLPreview) error {
	return g.w.call(ctx, coreprotocol.GitSetPushURLReviewed, &coreprotocol.GitSetPushURLReviewedRequest{
		RepositoryRoot: g.root, Preview: preview,
	}, &coreprotocol.Empty{})
}

func (g gitService) PreviewTagPush(ctx context.Context, remote, tag string) (workspace.GitTagPushPreview, error) {
	var out coreprotocol.GitPreviewTagPushResult
	err := g.w.callCancellable(ctx, coreprotocol.GitPreviewTagPush, &coreprotocol.GitPreviewTagPushRequest{
		RepositoryRoot: g.root, Remote: remote, Tag: tag,
	}, &out)
	return out.Preview, err
}

func (g gitService) PushTagReviewed(ctx context.Context, preview workspace.GitTagPushPreview) error {
	return g.callRemoteTransfer(ctx, coreprotocol.GitPushTagReviewed, &coreprotocol.GitPushTagReviewedRequest{
		RepositoryRoot: g.root, Preview: preview,
	}, &coreprotocol.Empty{})
}
