package viewmodel

import (
	"context"
	"testing"
	"testing/synctest"

	tea "charm.land/bubbletea/v2"
	"crude/workspace/eventbus"
)

func TestProducerCancellationReleasesStalledProgram(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		program := tea.NewProgram(nil, tea.WithoutSignalHandler())
		bus := eventbus.New()
		bus.SetSink(programMessageSink{program: program})
		ctx, cancel := context.WithCancel(t.Context())
		delivered := make(chan bool, 1)
		go func() { delivered <- bus.SendContext(ctx, "obsolete") }()
		synctest.Wait()
		if len(delivered) != 0 {
			t.Fatal("message did not wait for the UI")
		}
		cancel()
		synctest.Wait()
		select {
		case ok := <-delivered:
			if ok {
				t.Fatal("reported a cancelled handoff as delivered")
			}
		default:
			t.Fatal("stopped producer still waits for the UI")
		}
	})
}
