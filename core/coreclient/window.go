package coreclient

import (
	"context"
	"errors"
	"sync"

	"crude/core/coreprotocol"
)

var errWindowClosed = errors.New("core client closed while a command waited for capacity")

// commandWindow mirrors the core's retained-command capacity for this
// session. A command holds its slot from its first write until the core
// confirms it holds no result (final ACK, refusal or delivered release).
// Waiting here replaces a "busy" refusal; a caller's context bounds the wait.
// The zero value is ready to use.
type commandWindow struct {
	mu      sync.Mutex
	count   int
	prompts int
	bytes   int
	changed chan struct{} // closed and replaced whenever a slot is freed
}

// acquire waits for one slot of size bytes. An oversized request may run
// alone; the core reports its own bound.
func (w *commandWindow) acquire(ctx context.Context, done <-chan struct{}, method string, size int) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		select {
		case <-done:
			return errWindowClosed
		default:
		}
		w.mu.Lock()
		count, limit := w.commandSlots(method)
		if w.count+w.prompts == 0 || *count < limit && w.bytes+size <= coreprotocol.SessionRetainedCommandBytes {
			(*count)++
			w.bytes += size
			w.mu.Unlock()
			return nil
		}
		if w.changed == nil {
			w.changed = make(chan struct{})
		}
		changed := w.changed
		w.mu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
			return ctx.Err()
		case <-done:
			return errWindowClosed
		}
	}
}

// commandSlots returns the count and limit of the command's lane. Callers hold mu.
func (w *commandWindow) commandSlots(method string) (*int, int) {
	if method == coreprotocol.SubmitInput {
		return &w.prompts, coreprotocol.SessionRetainedPrompts
	}
	return &w.count, coreprotocol.SessionRetainedCommands
}

func (w *commandWindow) release(method string, size int) {
	w.mu.Lock()
	count, _ := w.commandSlots(method)
	(*count)--
	w.bytes -= size
	if w.changed != nil {
		close(w.changed)
		w.changed = nil
	}
	w.mu.Unlock()
}
