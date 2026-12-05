package workspace

import (
	"fmt"

	"crude/types/insight"
)

// Messages the workspace sends to the shell.
//
// These messages originate from goroutines outside the shell's event loop
// (language servers, the file watcher, background tasks). They travel through
// the event bus so all mutations happen on the main goroutine and the flow is
// traceable.

// LSPDiagnosticsMsg projects the shared fact owner's qualified publication.
// It never installs an unqualified transport callback against current text.
type LSPDiagnosticsMsg struct {
	Generation uint64
	FilePath   string
	Facts      insight.Diagnostics
}

// EventDetail summarizes the message for the event bus log.
func (m LSPDiagnosticsMsg) EventDetail() string {
	return fmt.Sprintf("file=%s fact=%s state=%s diags=%d", m.FilePath, m.Facts.ID, m.Facts.State, len(m.Facts.Diagnostics))
}

// FileWatcherMsg carries a file system watcher event. The file tree's watcher
// goroutine sends this through the event bus so the LSP notification runs as a
// command (not blocking the watcher) and the UI re-renders.
type FileWatcherMsg struct {
	FilePath   string
	ChangeType int
}

// EventDetail summarizes the message for the event bus log.
func (m FileWatcherMsg) EventDetail() string {
	return fmt.Sprintf("file=%s change=%d", m.FilePath, m.ChangeType)
}

// ProjectSearchCompletedMsg is published through the event bus after the
// search service accepts a current (non-stale) result.
type ProjectSearchCompletedMsg struct {
	Result ProjectSearchResult
}

// EventDetail summarizes the message for the event bus log.
func (m ProjectSearchCompletedMsg) EventDetail() string {
	return fmt.Sprintf("request=%d matches=%d", m.Result.RequestID, len(m.Result.Matches))
}

// StatusCenterHydratedMsg reports that initial retained notices are ready.
type StatusCenterHydratedMsg struct{}
