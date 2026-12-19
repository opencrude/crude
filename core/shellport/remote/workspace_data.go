package remote

import (
	"context"

	"crude/workspace/projectstore"

	"crude/core/coreprotocol"
	"crude/core/shellport"
)

var _ shellport.WorkspaceData = (*Workspace)(nil)

// WorkspaceUsage reads the model use of every session in the core.
func (w *Workspace) WorkspaceUsage(ctx context.Context) (projectstore.UsageReport, error) {
	var out coreprotocol.WorkspaceUsageResult
	err := w.callCancellable(ctx, coreprotocol.WorkspaceUsage, &coreprotocol.WorkspaceUsageRequest{}, &out)
	return out.Report, err
}

// WorkspaceStorage measures the workspace folder in the core.
func (w *Workspace) WorkspaceStorage(ctx context.Context) (projectstore.StorageReport, error) {
	var out coreprotocol.WorkspaceStorageResult
	err := w.callCancellable(ctx, coreprotocol.WorkspaceStorage, &coreprotocol.WorkspaceStorageRequest{}, &out)
	return out.Report, err
}

// AgentReport reads one saved conversation in the core.
func (w *Workspace) AgentReport(ctx context.Context, sessionID string) (projectstore.AgentReport, error) {
	var out coreprotocol.WorkspaceAgentReportResult
	err := w.callCancellable(ctx, coreprotocol.WorkspaceAgentReport, &coreprotocol.WorkspaceAgentReportRequest{SessionID: sessionID}, &out)
	return out.Report, err
}

// CleanWorkspace runs one Storage cleanup in the core.
func (w *Workspace) CleanWorkspace(ctx context.Context, kind string) (projectstore.CleanupResult, error) {
	var out coreprotocol.WorkspaceCleanupResult
	err := w.callCancellable(ctx, coreprotocol.WorkspaceCleanup, &coreprotocol.WorkspaceCleanupRequest{Kind: kind}, &out)
	return out.Result, err
}
