package shellport

import (
	"context"

	"crude/workspace/gitrepo"
)

// GitCommitActions is the optional reviewed commit-action surface of a Git service.
type GitCommitActions interface {
	PreviewCommitAction(context.Context, gitrepo.CommitSelection) (gitrepo.CommitActionPreview, error)
	ApplyCommitAction(ctx context.Context, selection gitrepo.CommitSelection, token, message string) (gitrepo.SyncResult, error)
}

var _ GitCommitActions = (*gitrepo.Service)(nil)
