package remote

import (
	"context"

	"crude/workspace/gitrepo"

	"crude/core/coreprotocol"
	"crude/core/shellport"
)

var _ shellport.GitPushConfig = gitService{}

func (g gitService) PreviewPushURL(ctx context.Context, remote, url string) (gitrepo.PushURLPreview, error) {
	var out coreprotocol.GitPreviewPushURLResult
	err := g.w.callCancellable(ctx, coreprotocol.GitPreviewPushURL, &coreprotocol.GitPreviewPushURLRequest{
		RepositoryRoot: g.root, Remote: remote, URL: url,
	}, &out)
	return out.Preview, err
}

func (g gitService) SetPushURLReviewed(ctx context.Context, preview gitrepo.PushURLPreview) error {
	return g.w.call(ctx, coreprotocol.GitSetPushURLReviewed, &coreprotocol.GitSetPushURLReviewedRequest{
		RepositoryRoot: g.root, Preview: preview,
	}, &coreprotocol.Empty{})
}

func (g gitService) PreviewTagPush(ctx context.Context, remote, tag string) (gitrepo.TagPushPreview, error) {
	var out coreprotocol.GitPreviewTagPushResult
	err := g.w.callCancellable(ctx, coreprotocol.GitPreviewTagPush, &coreprotocol.GitPreviewTagPushRequest{
		RepositoryRoot: g.root, Remote: remote, Tag: tag,
	}, &out)
	return out.Preview, err
}

func (g gitService) PushTagReviewed(ctx context.Context, preview gitrepo.TagPushPreview) error {
	return g.callRemoteTransfer(ctx, coreprotocol.GitPushTagReviewed, &coreprotocol.GitPushTagReviewedRequest{
		RepositoryRoot: g.root, Preview: preview,
	}, &coreprotocol.Empty{})
}

var _ shellport.GitRemoteTags = gitService{}

func (g gitService) PreviewRemoteTagDelete(ctx context.Context, remote, tag string) (gitrepo.RemoteTagDeletion, error) {
	var out coreprotocol.GitRemoteTagDeleteResult
	err := g.callRemoteTransfer(ctx, coreprotocol.GitPreviewRemoteTagDelete, &coreprotocol.GitPreviewTagPushRequest{RepositoryRoot: g.root, Remote: remote, Tag: tag}, &out)
	return out.Preview, err
}

func (g gitService) DeleteRemoteTag(ctx context.Context, reviewed gitrepo.RemoteTagDeletion) error {
	return g.callRemoteTransfer(ctx, coreprotocol.GitDeleteRemoteTag, &coreprotocol.GitDeleteRemoteTagRequest{RepositoryRoot: g.root, Preview: reviewed}, &coreprotocol.Empty{})
}
