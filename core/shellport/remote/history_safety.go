package remote

import (
	"context"
	"errors"

	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/workspace/livedoc"
)

var _ shellport.HistorySafety = (*Workspace)(nil)

// ListHistorySafety reads one cursor page of review safety references.
func (w *Workspace) ListHistorySafety(ctx context.Context, in livedoc.HistorySafetyListRequest) (livedoc.HistorySafetyPage, error) {
	var out coreprotocol.HistorySafetyReply
	err := w.callCancellable(ctx, coreprotocol.HistorySafetyList, &coreprotocol.HistorySafetyListRequest{
		Cursor: in.Cursor, Limit: in.Limit,
	}, &out)
	return out.Page, err
}

// InspectHistorySafety reads the evidence and protection for one review safety reference.
func (w *Workspace) InspectHistorySafety(ctx context.Context, reference string) (livedoc.HistorySafetyDetail, error) {
	var out coreprotocol.HistorySafetyReply
	err := w.callCancellable(ctx, coreprotocol.HistorySafetyInspect, &coreprotocol.HistorySafetyInspectRequest{Reference: reference}, &out)
	return out.Detail, err
}

// ChangeHistorySafetyProtection submits the reviewed protection change to the core.
func (w *Workspace) ChangeHistorySafetyProtection(ctx context.Context, in livedoc.HistorySafetyChangeRequest) (livedoc.HistorySafetyChangeResult, error) {
	var out coreprotocol.HistorySafetyReply
	err := w.callCancellable(ctx, coreprotocol.HistorySafetyChange, &coreprotocol.HistorySafetyChangeRequest{Consent: in}, &out)
	return out.Result, err
}

func (w *Workspace) HistorySafetyReceipt(ctx context.Context, id string) (coreprotocol.Receipt, error) {
	var out coreprotocol.Receipt
	err := w.callCancellable(ctx, coreprotocol.GetReceipt, &coreprotocol.ReceiptRequest{RequestID: id}, &out)
	if err == nil && (out.RequestID != id || out.WorkspaceID != w.WorkspaceID() || out.Method != coreprotocol.HistorySafetyChange) {
		err = errors.New("original safety disposition receipt identity does not match this workspace")
	}
	return out, err
}
