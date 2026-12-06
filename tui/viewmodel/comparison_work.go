package viewmodel

import (
	"context"
	"sync"

	tea "charm.land/bubbletea/v2"
)

type comparisonWork struct {
	once   sync.Once
	done   chan struct{}
	cancel context.CancelFunc
	run    tea.Cmd
	result tea.Msg
}

func (w *comparisonWork) command() tea.Msg {
	w.once.Do(func() { defer close(w.done); w.result = w.run() })
	return w.result
}

// A command may still be queued when its view closes or the program stops.
// Keep its cancellation and join ownership independent of message delivery.
func (c *comparisonFeature) command(cancel context.CancelFunc, run tea.Cmd) tea.Cmd {
	for work := range c.work {
		select {
		case <-work.done:
			delete(c.work, work)
		default:
		}
	}
	if c.work == nil {
		c.work = make(map[*comparisonWork]struct{})
	}
	work := &comparisonWork{done: make(chan struct{}), cancel: cancel, run: run}
	c.work[work] = struct{}{}
	return work.command
}

func (c *comparisonFeature) stopWork() {
	for work := range c.work {
		work.cancel()
	}
	for work := range c.work {
		work.command()
		delete(c.work, work)
	}
}
