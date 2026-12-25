package shellport

import (
	"context"

	"crude/agent/sessionimport"
	"crude/workspace"
)

// HistoryImport reads the sessions that other agents keep on the core's
// computer and saves one, after its preview, as a new Crude session. Reading
// starts no agent and changes none of the agents' files.
type HistoryImport interface {
	HistoryPage(ctx context.Context, q sessionimport.Query) (sessionimport.Page, error)
	HistoryRead(ctx context.Context, entry sessionimport.Entry) (workspace.HistoryPreview, error)
	// ImportHistory saves the previewed session and opens it. It blocks;
	// run it off the UI thread.
	ImportHistory(request workspace.HistoryImportRequest) *workspace.NewSessionResult
}
