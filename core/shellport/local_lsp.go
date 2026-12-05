package shellport

import "crude/workspace/langserver"

// localLSP adds the versioned diagnostic read to the in-process manager. It
// does not change client fakes or drain the shared manager's diagnostics.
type localLSP struct{ *langserver.Manager }

var _ LSPService = (*localLSP)(nil)

func (l *localLSP) DiagnosticSnapshot() LSPDiagnosticSnapshot {
	// Manager notifications may race a read: only return a version which preceded
	// these contents so the next tick always notices any concurrent publication.
	generation, version := l.DiagnosticCursor()
	return LSPDiagnosticSnapshot{Generation: generation, Version: version, Diagnostics: l.AllDiagnostics()}
}
