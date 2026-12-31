package shellport

import (
	"context"
	"errors"
	"slices"
	"testing"

	"crude/agent/sessionimport"
	"crude/workspace"
)

type batchPickup struct {
	HistoryIndex
	opened, saved []string
	cancel        context.CancelFunc
}

func (p *batchPickup) HistoryLatest(ctx context.Context, e sessionimport.Entry) (workspace.HistoryOpening, error) {
	p.opened = append(p.opened, e.ID)
	if e.ID == "missing" {
		return workspace.HistoryOpening{}, sessionimport.ErrSourceChanged
	}
	if e.ID == "cancel" {
		p.cancel()
	}
	if e.ID == "different" {
		e.Store = "wrong"
	}
	return workspace.HistoryOpening{Entry: e, Version: "v-" + e.ID, Partial: true}, nil
}
func (p *batchPickup) HistorySave(ctx context.Context, in workspace.HistorySaveRequest) (workspace.HistorySaved, error) {
	id := in.Entry.ID
	p.saved = append(p.saved, id)
	if in.Version != "v-"+id {
		return workspace.HistorySaved{}, sessionimport.ErrSourceChanged
	}
	if id == "failed" {
		return workspace.HistorySaved{}, errors.New("save failed")
	}
	if id == "unknown" {
		return workspace.HistorySaved{}, unknownBatchOutcome{}
	}
	return workspace.HistorySaved{SessionID: "saved-" + id}, nil
}

type unknownBatchOutcome struct{}

func (unknownBatchOutcome) Error() string          { return "unknown" }
func (unknownBatchOutcome) UncertainOutcome() bool { return true }
func TestImportHistoryBatchIndependentResults(t *testing.T) {
	p := &batchPickup{}
	entries := []sessionimport.Entry{{ID: "first"}, {ID: "missing"}, {ID: "different"}, {ID: "failed"}, {ID: "last"}}
	var progress []int
	got := ImportHistoryBatch(t.Context(), p, entries, func(r HistoryProgress) { progress = append(progress, r.Index); entries[4].ID = "other" })
	if len(got) != 5 || !slices.Equal(progress, []int{0, 1, 2, 3, 4}) || !slices.Equal(p.saved, []string{"first", "failed", "last"}) || got[0].Saved.SessionID != "saved-first" || got[4].Saved.SessionID != "saved-last" || got[1].Err == nil || got[2].Err == nil || got[3].Err == nil {
		t.Fatal(got, progress, p.saved)
	}
}
func TestImportHistoryBatchStopsWithoutReplaying(t *testing.T) {
	for _, stop := range []string{"cancel", "unknown", "progress"} {
		t.Run(stop, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			p := &batchPickup{cancel: cancel}
			got := ImportHistoryBatch(ctx, p, []sessionimport.Entry{{ID: stop}, {ID: "never"}}, func(HistoryProgress) {
				if stop == "progress" {
					cancel()
				}
			})
			if len(got) != 1 || len(p.opened) != 1 || stop == "cancel" && (len(p.saved) != 0 || !errors.Is(got[0].Err, context.Canceled)) || stop != "cancel" && len(p.saved) != 1 {
				t.Fatal(got, p.opened, p.saved)
			}
		})
	}
}
