package remote

import (
	"context"

	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/types/openwork"
)

var _ shellport.OpenWork = (*Workspace)(nil)

// OpenWork reads what is open in the project.
func (w *Workspace) OpenWork(ctx context.Context) (openwork.Record, error) {
	var out coreprotocol.OpenWorkResult
	err := w.callCancellable(ctx, coreprotocol.OpenWork, &coreprotocol.OpenWorkRequest{}, &out)
	return out.Record, err
}

// ReportOpenWork tells the core what the user of this window did.
func (w *Workspace) ReportOpenWork(ctx context.Context, change openwork.Change) error {
	return w.callCancellable(ctx, coreprotocol.ReportOpenWork, &coreprotocol.ReportOpenWorkRequest{Change: change}, &coreprotocol.Empty{})
}
