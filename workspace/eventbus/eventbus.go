// Package eventbus delivers messages from background goroutines (language
// servers, file watchers, terminals, background tasks) to the one consumer
// that owns the shell's event loop, and keeps a short log of what passed.
package eventbus

import (
	"context"
	"fmt"
	"sync"
	"time"
)

const logCapacity = 200

// Sink owns delivery of external messages to their consumer. Send is
// synchronous; the sink is responsible for its own dispatch and lifecycle.
type Sink interface {
	Send(any)
}

// Detailer is implemented by messages that add a short, human-readable detail
// to the bus log, such as a file path or a request number.
type Detailer interface {
	EventDetail() string
}

// logEntry records a single message that passed through the bus.
type logEntry struct {
	time    time.Time
	msgType string
	detail  string
}

// Bus is a single-sink ingress point for external messages. It records a
// bounded log even when no sink is attached, in which case delivery is dropped.
// It does not queue messages or own the consumer's execution context.
type Bus struct {
	sink Sink
	log  []logEntry
	mu   sync.Mutex
}

// New creates a Bus with no sink attached.
func New() *Bus {
	return &Bus{
		log: make([]logEntry, 0, logCapacity),
	}
}

// SetSink replaces the delivery target. A nil sink clears the target. A Send
// already in progress may still deliver to the sink it captured before replacement.
func (b *Bus) SetSink(sink Sink) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sink = sink
}

// Send logs a message and synchronously delivers it to the captured sink, if
// attached. Delivery happens outside the bus lock so sinks may reenter the bus.
func (b *Bus) Send(msg any) {
	b.SendContext(context.Background(), msg)
}

// SendContext lets a producer retire a pending handoff to a cancellable
// sink. A synchronous sink without SendContext must finish its own Send.
// The return value reports whether a sink accepted the message.
func (b *Bus) SendContext(ctx context.Context, msg any) bool {
	if ctx.Err() != nil {
		return false
	}
	b.mu.Lock()
	sink := b.sink
	b.appendLog(msg)
	b.mu.Unlock()

	if sink == nil {
		return false
	}
	if s, ok := sink.(interface {
		SendContext(context.Context, any) bool
	}); ok {
		return s.SendContext(ctx, msg)
	}
	sink.Send(msg)
	return true
}

// RecentEvents returns a summary of the last n messages that passed through
// the bus, newest first. For debugging: when a signal doesn't reach its
// handler, RecentEvents shows whether the message was even sent.
func (b *Bus) RecentEvents(n int) []string {
	b.mu.Lock()
	defer b.mu.Unlock()

	n = min(n, len(b.log))
	out := make([]string, 0, n)
	start := len(b.log) - n
	for i := len(b.log) - 1; i >= start; i-- {
		e := b.log[i]
		out = append(out, fmt.Sprintf("[%s] %s %s",
			e.time.Format("15:04:05.000"), e.msgType, e.detail))
	}
	return out
}

// appendLog records a message in the ring buffer. Caller must hold b.mu.
func (b *Bus) appendLog(msg any) {
	entry := logEntry{
		time:    time.Now(),
		msgType: fmt.Sprintf("%T", msg),
	}
	if d, ok := msg.(Detailer); ok {
		entry.detail = d.EventDetail()
	}
	if len(b.log) >= logCapacity {
		copy(b.log, b.log[1:])
		b.log[len(b.log)-1] = entry
	} else {
		b.log = append(b.log, entry)
	}
}
