package kernelruntime

import "encoding/json"

const (
	defaultMaxEvents     = 8192
	defaultMaxEventBytes = 32 << 20
	eventOverhead        = 96
)

// eventRing retains the newest events of one kernel, bounded by count and by
// bytes. The newest event is always retained; an event larger than the byte
// budget keeps a marker instead of its content.
type eventRing struct {
	events   []Event
	head     int
	bytes    int
	next     uint64 // sequence of the next event, starting at 1
	dropped  uint64 // highest evicted sequence
	maxCount int
	maxBytes int
}

func newEventRing(maxCount, maxBytes int) eventRing {
	if maxCount <= 0 {
		maxCount = defaultMaxEvents
	}
	if maxBytes <= 0 {
		maxBytes = defaultMaxEventBytes
	}
	return eventRing{next: 1, maxCount: maxCount, maxBytes: maxBytes}
}

func eventSize(e Event) int {
	return eventOverhead + len(e.Content) + len(e.RunID) + len(e.CellID) + len(e.MsgType) + len(e.State)
}

// add assigns the event its sequence and retains it.
func (r *eventRing) add(e Event) Event {
	e.Seq = r.next
	r.next++
	if eventSize(e) > r.maxBytes {
		marker, _ := json.Marshal(map[string]any{"crude_dropped": true, "original_bytes": len(e.Content)})
		e.Content = marker
	}
	r.events = append(r.events, e)
	r.bytes += eventSize(e)
	for r.len() > 1 && (r.len() > r.maxCount || r.bytes > r.maxBytes) {
		old := r.events[r.head]
		r.events[r.head] = Event{}
		r.head++
		r.bytes -= eventSize(old)
		r.dropped = old.Seq
	}
	if r.head > 1024 && r.head*2 > len(r.events) {
		r.events = append([]Event(nil), r.events[r.head:]...)
		r.head = 0
	}
	return e
}

func (r *eventRing) len() int { return len(r.events) - r.head }

// last is the sequence of the newest event, or 0.
func (r *eventRing) last() uint64 { return r.next - 1 }

// after returns up to limit events with Seq > after, and whether events with
// Seq > after were evicted.
func (r *eventRing) after(after uint64, limit int) ([]Event, bool) {
	truncated := r.dropped > after
	live := r.events[r.head:]
	// Sequences are contiguous within the retained window.
	if len(live) == 0 || after >= live[len(live)-1].Seq {
		// Also covers an After far past the newest event, such as the
		// maximum value a caller sends to learn the newest sequence.
		return nil, truncated
	}
	start := 0
	if after >= live[0].Seq {
		start = int(after - live[0].Seq + 1)
	}
	end := min(len(live), start+limit)
	return append([]Event(nil), live[start:end]...), truncated
}
