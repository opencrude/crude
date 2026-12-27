package core

import (
	"context"

	"crude/core/coreprotocol"
	"crude/core/internal/rpccall"
)

// Diff limits of one clean room review on the wire. A longer diff is
// omitted, and the shell says so.
const (
	maxCleanRoomDiffBytes  = 512 << 10
	maxCleanRoomDiffsBytes = 16 << 20
)

// prepareCleanRoom serves the folder's clean room commands. They belong to
// the attached workspace: an isolated execution root has no clean room.
func (a *actor) prepareCleanRoom(request coreprotocol.Request, root string) (func(context.Context) coreprotocol.Response, bool) {
	switch request.Method {
	case coreprotocol.CleanRoomStatus, coreprotocol.CleanRoomReview, coreprotocol.CleanRoomApply, coreprotocol.CleanRoomDiscard:
	default:
		return nil, false
	}
	ws := a.ws
	if root != ws.RootPath {
		return func(context.Context) coreprotocol.Response {
			return rpccall.Fault(request, "unavailable", "The clean room belongs to the attached workspace.")
		}, true
	}
	switch request.Method {
	case coreprotocol.CleanRoomStatus:
		return serviceCall(request, func(ctx context.Context, _ coreprotocol.Empty) (coreprotocol.CleanRoomStatusResult, error) {
			status := ws.CleanRoomStatus(ctx)
			return coreprotocol.CleanRoomStatusResult{Unavailable: status.Unavailable, State: status.State, Network: status.Network, AuditPath: status.AuditPath}, nil
		})
	case coreprotocol.CleanRoomReview:
		return serviceCall(request, func(ctx context.Context, _ coreprotocol.Empty) (coreprotocol.CleanRoomReviewResult, error) {
			review, err := ws.ReviewCleanRoomChanges(ctx)
			if err != nil {
				return coreprotocol.CleanRoomReviewResult{}, err
			}
			out := coreprotocol.CleanRoomReviewResult{ID: review.ID, Changes: make([]coreprotocol.CleanRoomChangeView, 0, len(review.Changes))}
			total := 0
			for _, change := range review.Changes {
				view := coreprotocol.CleanRoomChangeView{
					Path: change.Path, Kind: change.Kind, Added: change.Added, Removed: change.Removed,
					Binary: change.Binary, Conflict: change.Conflict, Sensitive: change.Sensitive,
				}
				if change.Diff != "" {
					if len(change.Diff) > maxCleanRoomDiffBytes || total+len(change.Diff) > maxCleanRoomDiffsBytes {
						view.DiffOmitted = true
					} else {
						view.Diff = change.Diff
						total += len(change.Diff)
					}
				}
				out.Changes = append(out.Changes, view)
			}
			for _, skipped := range review.Skipped {
				out.Skipped = append(out.Skipped, coreprotocol.CleanRoomSkippedView{Path: skipped.Path, Reason: skipped.Reason})
			}
			return out, nil
		})
	case coreprotocol.CleanRoomApply:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.CleanRoomApplyRequest) (coreprotocol.CleanRoomApplyResult, error) {
			applied, err := ws.ApplyCleanRoomChanges(ctx, in.ReviewID, in.Sensitive)
			return coreprotocol.CleanRoomApplyResult{
				Written: applied.Written, Removed: applied.Removed, LeftOut: applied.LeftOut,
				Snapshot: applied.Snapshot, Backup: applied.Backup,
			}, err
		})
	default:
		return serviceCall(request, func(ctx context.Context, _ coreprotocol.Empty) (coreprotocol.Empty, error) {
			return coreprotocol.Empty{}, ws.DiscardCleanRoom(ctx)
		})
	}
}
