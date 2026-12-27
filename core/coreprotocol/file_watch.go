package coreprotocol

// FileChange is a workspace-owned invalidation, not a client filesystem event.
// Resync asks readers to refresh all loaded directories after watcher overflow.
type FileChange struct {
	Path    string `json:"path,omitempty"`
	Removed bool   `json:"removed,omitempty"`
	// Created reports a new name. A change that is neither created nor removed
	// leaves every list of file names as it was.
	Created bool `json:"created,omitempty"`
	Git     bool `json:"git,omitempty"`
	Resync  bool `json:"resync,omitempty"`
	// RetiredDiagnosticIDs revoke exact old answers for Path. The shell can
	// apply this with the file event, ahead of the fuller diagnostics read.
	RetiredDiagnosticIDs [2]string `json:"retired_diagnostic_ids,omitempty"`
}
