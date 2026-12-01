package shellport

import (
	"context"

	"crude/workspace"
)

// GitCommitActions is the optional reviewed commit-action surface of a Git service.
type GitCommitActions interface {
	PreviewCommitAction(context.Context, workspace.GitCommitSelection) (workspace.GitCommitActionPreview, error)
	ApplyCommitAction(ctx context.Context, selection workspace.GitCommitSelection, token, message string) (workspace.GitSyncResult, error)
}

var _ GitCommitActions = (*workspace.GitService)(nil)
