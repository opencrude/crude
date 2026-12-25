package docsave

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestAutosaveReplacesBlockedHandoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var waiting atomic.Int32
		release := make(chan struct{})
		defer close(release)
		s := NewScheduler(func(ctx context.Context, due Due) {
			waiting.Add(1)
			defer waiting.Add(-1)
			select {
			case <-ctx.Done():
			case <-release:
			}
		})
		for i := range 50 {
			s.Schedule("same", "source", uint64(i), time.Second)
			time.Sleep(time.Second)
			synctest.Wait()
		}
		if got := waiting.Load(); got != 1 {
			t.Errorf("%d timer callbacks still holding one buffer's delivery", got)
		}
		s.Close()
		synctest.Wait()
		if got := waiting.Load(); got != 0 {
			t.Errorf("%d handoffs survived close", got)
		}
	})
}
