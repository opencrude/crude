package viewmodel

import (
	"fmt"
	"sync"
	"testing"

	"crude/workspace"
	"crude/workspace/eventbus"
)

// TestEventBusConcurrentSendAndRecentEventsDuringTeardown mirrors the
// workspace ingress path used by App callbacks while SetSink toggles.
func TestEventBusConcurrentSendAndRecentEventsDuringTeardown(t *testing.T) {
	bus := eventbus.New()
	const workers = 24
	const perWorker = 40

	var wg sync.WaitGroup
	wg.Add(workers + 1)
	go func() {
		defer wg.Done()
		for range perWorker {
			bus.SetSink(nil)
		}
	}()
	for w := range workers {
		go func(id int) {
			defer wg.Done()
			for i := range perWorker {
				bus.Send(workspace.FileWatcherMsg{
					FilePath:   fmt.Sprintf("/tmp/vm-%d-%d.go", id, i),
					ChangeType: i % 3,
				})
				_ = bus.RecentEvents(16)
			}
		}(w)
	}
	wg.Wait()

	if events := bus.RecentEvents(32); len(events) == 0 {
		t.Fatal("expected logged events after concurrent Send during SetSink toggles")
	}
}
