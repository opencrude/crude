package shellport

import (
	"context"

	"crude/workspace"
)

// GitPushConfig exposes reviewed push URL edits and single-tag pushes.
type GitPushConfig interface {
	PreviewPushURL(ctx context.Context, remote, url string) (workspace.GitPushURLPreview, error)
	SetPushURLReviewed(ctx context.Context, preview workspace.GitPushURLPreview) error
	PreviewTagPush(ctx context.Context, remote, tag string) (workspace.GitTagPushPreview, error)
	PushTagReviewed(ctx context.Context, preview workspace.GitTagPushPreview) error
}

var _ GitPushConfig = (*workspace.GitService)(nil)
