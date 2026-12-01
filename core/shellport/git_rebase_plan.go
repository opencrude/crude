package shellport

import (
	"context"

	"crude/workspace"
)

// GitRebasePlanner is the optional reviewed interactive rebase surface.
type GitRebasePlanner interface {
	PreviewRebasePlan(context.Context, workspace.GitRebaseSelection, []workspace.GitRebaseStep) (workspace.GitRebasePlan, error)
	ApplyRebasePlan(context.Context, workspace.GitRebaseSelection, []workspace.GitRebaseStep, string) (workspace.GitSyncResult, error)
}

var _ GitRebasePlanner = (*workspace.GitService)(nil)
