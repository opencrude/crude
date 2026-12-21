package coreprotocol

import (
	"crude/workspace/projectstore"
)

// Workspace data methods serve the Workspace panel's Overview and Storage
// tabs. Reads walk the workspace folder in the core; cleanup uses the owner
// of each kind of data.
const (
	WorkspaceUsage   = "workspace.usage"
	WorkspaceStorage = "workspace.storage"
	WorkspaceCleanup = "workspace.cleanup"
	// WorkspaceAgentReport reads one saved conversation for the Agents
	// page's details.
	WorkspaceAgentReport = "workspace.agent-report"
)

// WorkspaceUsageRequest asks for the model use of every session.
type WorkspaceUsageRequest struct{}

// WorkspaceUsageResult carries the summed report.
type WorkspaceUsageResult struct{ Report projectstore.UsageReport }

// WorkspaceStorageRequest asks for the size of the workspace folder.
type WorkspaceStorageRequest struct{}

// WorkspaceStorageResult carries the measured categories.
type WorkspaceStorageResult struct{ Report projectstore.StorageReport }

// WorkspaceAgentReportRequest names the conversation to read.
type WorkspaceAgentReportRequest struct{ SessionID string }

// WorkspaceAgentReportResult carries the conversation's report.
type WorkspaceAgentReportResult struct{ Report projectstore.AgentReport }

// WorkspaceCleanupRequest removes one kind of data: projectstore.StorageTemporary,
// projectstore.StorageHistory or projectstore.StorageWorktrees.
type WorkspaceCleanupRequest struct{ Kind string }

// WorkspaceCleanupResult reports what the cleanup removed and kept.
type WorkspaceCleanupResult struct{ Result projectstore.CleanupResult }
