package shellport

import (
	"context"

	"crude/workspace/projectstore"
)

// WorkspaceData reads the workspace's model use and disk use and runs the
// Storage cleanups. Only a shell attached to a core offers it.
type WorkspaceData interface {
	WorkspaceUsage(context.Context) (projectstore.UsageReport, error)
	WorkspaceStorage(context.Context) (projectstore.StorageReport, error)
	CleanWorkspace(ctx context.Context, kind string) (projectstore.CleanupResult, error)
	AgentReport(ctx context.Context, sessionID string) (projectstore.AgentReport, error)
}
