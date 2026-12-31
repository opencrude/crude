package shellport

import (
	"context"
	"errors"
	"slices"

	"crude/agent/sessionimport"
	"crude/workspace"
)

// HistoryProgress is the final outcome of one attempted selection. Index is
// zero-based in the input list. Err retains the original error and receipt.
type HistoryProgress struct {
	Index int
	Saved workspace.HistorySaved
	Err   error
}

// ImportHistoryBatch processes an explicit selection on one blocking worker.
// A definite failure affects only that item. Cancellation or an uncertain
// receipt stops before another item. Unattempted items have no result.
// Progress runs synchronously, in selection order, after each attempted item.
func ImportHistoryBatch(ctx context.Context, pickup HistoryPickup, entries []sessionimport.Entry, progress func(HistoryProgress)) []HistoryProgress {
	selections := slices.Clone(entries)
	var results []HistoryProgress
	for n, entry := range selections {
		if ctx.Err() != nil {
			break
		}
		out := HistoryProgress{Index: n}
		opened, err := pickup.HistoryLatest(ctx, entry)
		if err == nil {
			err = ctx.Err()
		}
		if err == nil {
			if opened.Version == "" || opened.Entry.Store != entry.Store || opened.Entry.Source != entry.Source || opened.Entry.ID != entry.ID || opened.Entry.Locator != entry.Locator {
				err = sessionimport.ErrSourceChanged
			} else {
				out.Saved, err = pickup.HistorySave(ctx, workspace.HistorySaveRequest{Entry: entry, Version: opened.Version})
			}
		}
		out.Err = err
		results = append(results, out)
		if progress != nil {
			progress(out)
		}
		var uncertain interface{ UncertainOutcome() bool }
		if errors.As(err, &uncertain) && uncertain.UncertainOutcome() {
			break
		}
	}
	return results
}
