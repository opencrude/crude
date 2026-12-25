package shellport

import (
	"context"

	"crude/types/openwork"
)

// OpenWork is the project's shared record of open files and agents. Only a
// shell attached to a core offers it.
type OpenWork interface {
	OpenWork(context.Context) (openwork.Record, error)
	ReportOpenWork(context.Context, openwork.Change) error
}
