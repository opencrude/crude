package coreprotocol

import "crude/types/openwork"

// Open work is what the project has open, shared by every window. A window
// reads it at its start and reports what its user opened and closed.
const (
	OpenWork       = "workspace.open-work"
	ReportOpenWork = "workspace.open-work.report"
)

// FaultOpenWork means that the core could not read or save the record.
const FaultOpenWork = "open_work_failed"

// OpenWorkRequest asks what a new window opens.
type OpenWorkRequest struct{}

// OpenWorkResult carries the record without files that do not exist now.
type OpenWorkResult struct{ Record openwork.Record }

// ReportOpenWorkRequest carries what a window's user did since its last report.
type ReportOpenWorkRequest struct{ Change openwork.Change }
