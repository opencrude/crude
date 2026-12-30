package shellport

import (
	"context"

	"crude/workspace/gitrepo"
)

// GitPushConfig exposes reviewed push URL edits and single-tag pushes.
type GitPushConfig interface {
	PreviewPushURL(ctx context.Context, remote, url string) (gitrepo.PushURLPreview, error)
	SetPushURLReviewed(ctx context.Context, preview gitrepo.PushURLPreview) error
	PreviewTagPush(ctx context.Context, remote, tag string) (gitrepo.TagPushPreview, error)
	PushTagReviewed(ctx context.Context, preview gitrepo.TagPushPreview) error
}

var _ GitPushConfig = (*gitrepo.Service)(nil)

// GitRemoteTags reviews and deletes a single remote tag, not its local copy.
type GitRemoteTags interface {
	PreviewRemoteTagDelete(ctx context.Context, remote, tag string) (gitrepo.RemoteTagDeletion, error)
	DeleteRemoteTag(ctx context.Context, reviewed gitrepo.RemoteTagDeletion) error
}

var _ GitRemoteTags = (*gitrepo.Service)(nil)
