package coreprotocol

import (
	"crude/agent/sessionimport"
	"crude/workspace"
)

// The calls that read the sessions of other agents for import. They read the
// agents' files on the core's computer and start no agent.
const (
	StartupHistoryBrowse  = "startup.history.browse"
	StartupHistoryFolders = "startup.history.folders"
	StartupHistoryRefresh = "startup.history.refresh"

	HistoryBrowse  = "settings.history.browse"
	HistoryFolders = "settings.history.folders"
	HistoryRefresh = "settings.history.refresh"

	HistoryContinuation = "settings.history.continuation"
	HistoryLatest       = "settings.history.latest"
	HistorySave         = "settings.history.save"
	HistoryPage         = "settings.history.page"
	HistoryRead         = "settings.history.read"
)

// HistoryPageRequest asks for one page of the sessions that other agents
// keep.
type HistoryPageRequest struct {
	Query sessionimport.Query `json:"query"`
}

// HistoryPageResult is one page, newest first.
type HistoryPageResult struct {
	Page sessionimport.Page `json:"page"`
}

// HistoryReadRequest reads one listed session whole, for its preview.
type HistoryReadRequest struct {
	Entry sessionimport.Entry `json:"entry"`
}

// HistoryReadResult is a session's preview.
type HistoryReadResult struct {
	Preview workspace.HistoryPreview `json:"preview"`
}

// HistoryBrowseResult carries the core's history metadata reply.
type HistoryBrowseResult struct{ Result sessionimport.IndexPage }

// HistoryFoldersResult carries the core's history metadata reply.
type HistoryFoldersResult struct{ Result sessionimport.FolderPage }

// HistoryRefreshResult carries the core's history metadata reply.
type HistoryRefreshResult struct{ Result sessionimport.RefreshResult }

// HistoryLatestResult contains a read-only opening, not an active session.
type HistoryLatestResult struct{ Opening workspace.HistoryOpening }

// HistorySaveRequest identifies a single opened revision.
type HistorySaveRequest struct{ Selection workspace.HistorySaveRequest }

// HistorySaveResult identifies a complete saved session without selecting it.
type HistorySaveResult struct{ Saved workspace.HistorySaved }

// HistoryContinuationRequest changes how a saved chat continues.
type HistoryContinuationRequest struct {
	Choice workspace.HistoryContinuationRequest
}

// HistoryContinuationResult identifies the committed route change.
type HistoryContinuationResult struct {
	Result workspace.HistoryContinuationResult
}
