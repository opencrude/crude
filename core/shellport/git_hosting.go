package shellport

import (
	"context"

	"crude/workspace"
)

// GitHosting is the optional read-only surface for reviews on an explicitly selected remote.
type GitHosting interface {
	HostingTarget(ctx context.Context, remote string, provider workspace.GitHostingProvider) (workspace.GitHostingTarget, error)
	ListHostingReviews(ctx context.Context, request workspace.GitHostingListRequest) ([]workspace.GitHostingReview, error)
	ViewHostingReview(ctx context.Context, request workspace.GitHostingViewRequest) (workspace.GitHostingReview, error)
}

var _ GitHosting = (*workspace.GitService)(nil)
