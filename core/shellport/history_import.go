package shellport

import (
	"context"

	"crude/agent/sessionimport"
	"crude/workspace"
)

// HistoryIndex reads cached session and folder metadata. Only an explicit
// refresh examines foreign stores. Calls block and run on a worker.
type HistoryIndex interface {
	HistoryBrowse(ctx context.Context, q sessionimport.Query) (sessionimport.IndexPage, error)
	HistoryFolders(ctx context.Context, q sessionimport.Query) (sessionimport.FolderPage, error)
	HistoryRefresh(ctx context.Context) (sessionimport.RefreshResult, error)
}

// HistoryPickup opens a read-only selection and saves its complete source
// revision. Wait for a saved ID and normal session admission before submitting
// any input. The originating draft remains with its owner until then.
type HistoryPickup interface {
	HistoryIndex
	HistoryLatest(context.Context, sessionimport.Entry) (workspace.HistoryOpening, error)
	HistorySave(context.Context, workspace.HistorySaveRequest) (workspace.HistorySaved, error)
}

// HistoryContinuation switches a picked-up session between turns, never by
// replaying input or by creating a second session.
type HistoryContinuation interface {
	SetHistoryContinuation(context.Context, workspace.HistoryContinuationRequest) (workspace.HistoryContinuationResult, error)
}
