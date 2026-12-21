package remote

import (
	"context"

	"crude/core/coreprotocol"
	"crude/core/shellport"
)

var _ shellport.Updates = (*Workspace)(nil)

// UpdateStatus is the attached core's update status from the last status
// publication. Call it on the shell's Update goroutine.
func (w *Workspace) UpdateStatus() (coreprotocol.UpdateStatus, bool) {
	if w.status == nil || w.status.core.Update == nil {
		return coreprotocol.UpdateStatus{}, false
	}
	return *w.status.core.Update, true
}

// UpdateAction asks the core to check, install, restart or cancel a
// restart. It does I/O: call it off the Update goroutine.
func (w *Workspace) UpdateAction(ctx context.Context, method string) (coreprotocol.UpdateStatus, error) {
	client, _ := w.conn()
	if client == nil {
		return coreprotocol.UpdateStatus{}, errDisconnected
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	var out coreprotocol.UpdateStatus
	err := client.Call(ctx, "", method, &coreprotocol.Empty{}, &out)
	return out, err
}

func updateEqual(a, b *coreprotocol.UpdateStatus) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(*b)
}
