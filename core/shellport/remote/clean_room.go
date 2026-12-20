package remote

import (
	"context"

	"crude/core/coreprotocol"
	"crude/core/shellport"
)

var _ shellport.CleanRoom = (*Workspace)(nil)

// CleanRoomStatus reads the state of the folder's clean room.
func (w *Workspace) CleanRoomStatus(ctx context.Context) (coreprotocol.CleanRoomStatusResult, error) {
	var out coreprotocol.CleanRoomStatusResult
	err := w.callCancellable(ctx, coreprotocol.CleanRoomStatus, &coreprotocol.Empty{}, &out)
	return out, err
}

// ReviewCleanRoomChanges asks the clean room for its changes, checked
// against the folder.
func (w *Workspace) ReviewCleanRoomChanges(ctx context.Context) (coreprotocol.CleanRoomReviewResult, error) {
	var out coreprotocol.CleanRoomReviewResult
	err := w.callCancellable(ctx, coreprotocol.CleanRoomReview, &coreprotocol.Empty{}, &out)
	return out, err
}

// ApplyCleanRoomChanges brings back the changes of a review.
func (w *Workspace) ApplyCleanRoomChanges(ctx context.Context, reviewID string, sensitive bool) (coreprotocol.CleanRoomApplyResult, error) {
	var out coreprotocol.CleanRoomApplyResult
	err := w.callCancellable(ctx, coreprotocol.CleanRoomApply, &coreprotocol.CleanRoomApplyRequest{ReviewID: reviewID, Sensitive: sensitive}, &out)
	return out, err
}

// DiscardCleanRoom deletes the folder's clean room with its changes.
func (w *Workspace) DiscardCleanRoom(ctx context.Context) error {
	var out coreprotocol.Empty
	return w.callCancellable(ctx, coreprotocol.CleanRoomDiscard, &coreprotocol.Empty{}, &out)
}
