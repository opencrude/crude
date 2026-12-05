package shellport

import (
	"context"

	"crude/core/coreprotocol"
	"crude/workspace/livedoc"
)

// HistorySafety is native workspace retention administration. It never changes
// the original edit outcome, restores files or grants an agent a release permit.
type HistorySafety interface {
	ListHistorySafety(context.Context, livedoc.HistorySafetyListRequest) (livedoc.HistorySafetyPage, error)
	InspectHistorySafety(context.Context, string) (livedoc.HistorySafetyDetail, error)
	ChangeHistorySafetyProtection(context.Context, livedoc.HistorySafetyChangeRequest) (livedoc.HistorySafetyChangeResult, error)
	HistorySafetyReceipt(context.Context, string) (coreprotocol.Receipt, error)
}
