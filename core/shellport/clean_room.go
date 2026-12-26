package shellport

import (
	"context"

	"crude/core/coreprotocol"
)

// CleanRoom is the optional, blocking service of the workspace folder's
// clean room. Call it from a worker, never from the UI update or paint path.
type CleanRoom interface {
	CleanRoomStatus(context.Context) (coreprotocol.CleanRoomStatusResult, error)
	ReviewCleanRoomChanges(context.Context) (coreprotocol.CleanRoomReviewResult, error)
	ApplyCleanRoomChanges(ctx context.Context, reviewID string, sensitive bool) (coreprotocol.CleanRoomApplyResult, error)
	DiscardCleanRoom(context.Context) error
}
