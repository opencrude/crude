package shellport

import (
	"context"

	"crude/workspace/gitrepo"
)

// GitCommitActions reviews a single action or an exact set of commits.
// A multi-commit preview returns execution order; apply rechecks the entire
// selection and uses the existing Continue/Abort flow on conflict.
type GitCommitActions interface {
	PreviewCommitAction(context.Context, gitrepo.CommitSelection) (gitrepo.CommitActionPreview, error)
	ApplyCommitAction(ctx context.Context, selection gitrepo.CommitSelection, token, message string) (gitrepo.SyncResult, error)
}

var _ GitCommitActions = (*gitrepo.Service)(nil)
