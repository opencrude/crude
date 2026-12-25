package workspace

import (
	"context"
	"testing"
	"time"

	"crude/workspace/eventbus"
	"crude/workspace/fileio"
)

type searchDelivery struct {
	entered chan uint64
	stopped chan uint64
	release chan struct{}
}

func (d searchDelivery) Send(msg any) { d.SendContext(context.Background(), msg) }
func (d searchDelivery) SendContext(ctx context.Context, msg any) bool {
	id := msg.(ProjectSearchCompletedMsg).Result.RequestID
	d.entered <- id
	select {
	case <-ctx.Done():
		d.stopped <- id
		return false
	case <-d.release:
		return true
	}
}

func TestSearchReplacementRetiresBlockedHandoff(t *testing.T) {
	d := searchDelivery{make(chan uint64, 16), make(chan uint64, 16), make(chan struct{})}
	defer close(d.release)
	bus := eventbus.New()
	bus.SetSink(d)
	ws := &Workspace{RootPath: t.TempDir(), ProjectSearch: NewProjectSearchService(), eventBus: bus}
	await := func(ch <-chan uint64, want uint64) {
		t.Helper()
		select {
		case id := <-ch:
			if id != want {
				t.Fatalf("received search %d, want %d", id, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("stalled handoff for search %d: %d unread starts, %d pending cancellations", want, len(d.entered), len(d.stopped))
		}
	}
	for range 16 {
		id := ws.StartProjectSearch("needle", fileio.ProjectSearchOptions{})
		await(d.entered, id)
	}
	ws.ProjectSearch.Close()
	seen := map[uint64]bool{}
	for len(d.stopped) > 0 {
		seen[<-d.stopped] = true
	}
	if len(seen) != 16 {
		t.Fatalf("only %d of 16 blocked searches retired", len(seen))
	}
	if ws.StartProjectSearch("more", fileio.ProjectSearchOptions{}) != 0 {
		t.Fatal("started a search after Close")
	}
}
