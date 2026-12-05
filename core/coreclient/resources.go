package coreclient

import (
	"context"
	"errors"
	"fmt"

	"crude/workspace/docsave"

	"crude/workspace/terminalruntime"

	"crude/core/coreprotocol"
	"crude/internal/terminalvt"
	"crude/workspace/document"
)

func (v *WorkspaceView) OpenDocument(ctx context.Context, path string) (document.Snapshot, error) {
	var out document.Snapshot
	err := v.Client.Call(ctx, v.ID, coreprotocol.DocumentOpen, coreprotocol.DocumentOpenRequest{Path: path}, &out)
	return out, err
}
func (v *WorkspaceView) ReadDocument(ctx context.Context, id string) (document.Snapshot, error) {
	var out document.Snapshot
	err := v.Client.Call(ctx, v.ID, coreprotocol.DocumentRead, coreprotocol.DocumentReadRequest{ID: id}, &out)
	return out, err
}
func (v *WorkspaceView) EditDocument(ctx context.Context, input coreprotocol.DocumentEditRequest) (document.Receipt, error) {
	var out document.Receipt
	err := v.Client.Call(ctx, v.ID, coreprotocol.DocumentEdit, &input, &out)
	return out, err
}

// SaveDocument asks the core to save the exact revision of an open document.
func (v *WorkspaceView) SaveDocument(ctx context.Context, id string, revision uint64, reason docsave.Reason) (document.Snapshot, error) {
	var out document.Snapshot
	err := v.Client.Call(ctx, v.ID, coreprotocol.DocumentSave, &coreprotocol.DocumentRevisionRequest{ID: id, Revision: revision, Reason: reason}, &out)
	return out, err
}

// TerminalRows reads a bounded terminal grid page from the core.
func (v *WorkspaceView) TerminalRows(ctx context.Context, id string, request terminalvt.RowRequest) (terminalruntime.Projection, error) {
	var out terminalruntime.Projection
	err := v.Client.Call(ctx, v.ID, coreprotocol.TerminalRows, &coreprotocol.TerminalRowsRequest{ID: id, Start: request.Start, Count: request.Count, ViewportStart: request.ViewportStart, HistoryEpoch: request.HistoryEpoch, HistoryBase: request.HistoryBase}, &out)
	return out, err
}

// CreateTerminal asks the core to start and retain a terminal.
func (v *WorkspaceView) CreateTerminal(ctx context.Context, opts terminalruntime.CreateOptions) (terminalruntime.Info, error) {
	var out terminalruntime.Info
	err := v.Client.Call(ctx, v.ID, coreprotocol.TerminalCreate, &opts, &out)
	return out, err
}

// ControlTerminal acquires input control as claim allows; refusal unwraps to
// terminalruntime.ErrControl.
func (v *WorkspaceView) ControlTerminal(ctx context.Context, id string, claim terminalruntime.Claim) (terminalruntime.Lease, error) {
	var out terminalruntime.Lease
	request := coreprotocol.TerminalIDRequest{ID: id, TakeOver: claim == terminalruntime.ClaimTakeOver, FromAbsent: claim == terminalruntime.ClaimFromAbsent}
	err := v.Client.Call(ctx, v.ID, coreprotocol.TerminalControl, request, &out)
	var fault *coreprotocol.Fault
	if errors.As(err, &fault) && fault.Code == coreprotocol.FaultTerminalControl {
		err = fmt.Errorf("%w: %s", terminalruntime.ErrControl, fault.Message)
	}
	return out, err
}
