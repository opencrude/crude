package shellport

import (
	"context"

	"crude/workspace/gitrepo"
)

// GitRebasePlanner is the optional reviewed interactive rebase surface.
type GitRebasePlanner interface {
	PreviewRebasePlan(context.Context, gitrepo.RebaseSelection, []gitrepo.RebaseStep) (gitrepo.RebasePlan, error)
	ApplyRebasePlan(context.Context, gitrepo.RebaseSelection, []gitrepo.RebaseStep, string) (gitrepo.SyncResult, error)
}

var _ GitRebasePlanner = (*gitrepo.Service)(nil)
