// Package callstream tracks delivery in both directions of an open conversation.
// A carrier can go away while its last successful writes are still in flight.
package callstream

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"sync"
	"time"

	"crude/internal/audio"
	"crude/types/voicelink"
)

// Start, Return and End name the allowed transitions of a browser call.
const (
	Start  = "talk"
	Return = "return"
	End    = "end"
)

const (
	// Limit is the longest time an unattached conversation can stay open.
	Limit    = 2 * time.Minute
	maxSound = 30 * audio.LinkRate * 2
	maxBytes = 4 << 20
	maxItems = 2048
	// Never assign the whole window to a socket that is no longer delivering.
	// Previously offered positions cannot move, even if a receipt was lost.
	inFlight = 128
)

// ErrOrder means that at least one message would be skipped or repeated.
var ErrOrder = errors.New("the call lost its place. Start Talk again")

type item[T any] struct {
	value        T
	bytes, sound int
	elapsed      time.Duration
}

// Window belongs to the call, never to the carrier. Its reader accepts and
// confirms messages while one writer at a time drains the remaining prefix.
type Window[T any] struct {
	mu                           sync.Mutex
	pending                      []item[T]
	bytes, sound                 int
	accepted, confirmed, offered uint64
	wake                         chan struct{}
	start, origin, progress      time.Time
}

// New starts empty. No buffers of the maximum size are reserved.
func New[T any]() *Window[T] { return &Window[T]{start: time.Now(), wake: make(chan struct{}, 1)} }

func (w *Window[T]) signal() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// Queue takes ownership of m until the peer confirms its sequence.
func (w *Window[T]) Queue(m T, bytes, sound int) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.queue(m, bytes, sound)
}

func (w *Window[T]) fits(bytes, sound int) bool {
	return len(w.pending) < maxItems && bytes <= maxBytes-w.bytes && sound <= maxSound-w.sound
}

func (w *Window[T]) queue(m T, bytes, sound int) error {
	if bytes < 0 || sound < 0 || !w.fits(bytes, sound) {
		return errors.New("the connection was too slow to keep the call. Start Talk again")
	}
	w.pending = append(w.pending, item[T]{m, bytes, sound, time.Since(w.start)})
	w.bytes += bytes
	w.sound += sound
	w.signal()
	return nil
}

// DiscardQuiet removes any idle sound accepted by the old socket before
// the network loss was known. Do not shift positions the peer may have seen.
func DiscardQuiet(w *Window[voicelink.Down]) {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := w.pending[:0]
	for i, p := range w.pending {
		if p.sound > 0 && quiet(p.value.Audio) {
			w.bytes -= p.bytes
			w.sound -= p.sound
			if stripSound(&p.value) && uint64(i) >= w.offered-w.confirmed {
				continue
			}
			p.bytes, p.sound = p.value.Msgsize(), 0
			w.bytes += p.bytes
		}
		out = append(out, p)
	}
	clear(w.pending[len(out):])
	w.pending = out
}

func quiet(pcm []byte) bool { return audio.Level(audio.Samples(pcm)) <= audio.AudibleLevel }

// QueueReply keeps controls and captions even when their sound expires.
// A live track can send silence all the time. Never spend the missing
// speaker's replay budget on it. Microphone input has no such policy.
func QueueReply(w *Window[voicelink.Down], m voicelink.Down, away bool) error {
	if away && len(m.Audio) > 0 && quiet(m.Audio) {
		if stripSound(&m) {
			return nil
		}
	}
	if len(m.Audio) > maxSound {
		m.Audio = slices.Clone(m.Audio[len(m.Audio)-maxSound:])
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	size := m.Msgsize()
	for i := 0; !w.fits(size, len(m.Audio)) && i < len(w.pending); {
		p := &w.pending[i]
		if p.sound == 0 {
			i++
			continue
		}
		w.bytes -= p.bytes
		w.sound -= p.sound
		empty := stripSound(&p.value)
		if empty && uint64(i) >= w.offered-w.confirmed {
			// These frames have never had a number. Only this suffix can move.
			w.pending = slices.Delete(w.pending, i, i+1)
			continue
		}
		p.bytes, p.sound = p.value.Msgsize(), 0
		w.bytes += p.bytes
		i++
	}
	return w.queue(m, size, len(m.Audio))
}

// stripSound reports whether the message carried only a speaker period.
// Keep even a future non-audio field, without a second list of the fields.
func stripSound(m *voicelink.Down) bool {
	m.Audio = nil
	if m.State == voicelink.StateSpeaking {
		m.State = ""
	}
	return reflect.ValueOf(m).Elem().IsZero()
}

// Accepted is the last incoming number delivered on any of the carriers.
func (w *Window[T]) Accepted() uint64 { w.mu.Lock(); defer w.mu.Unlock(); return w.accepted }

// Stalled reports a backlog with no delivery progress for at least d.
// This only pauses the microphone. The carrier owns failure and retries.
func (w *Window[T]) Stalled(d time.Duration) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.pending) > 0 && time.Since(w.progress) >= d && time.Since(w.start)-w.pending[0].elapsed >= d
}

func (w *Window[T]) confirm(through uint64) error {
	if through > w.offered {
		return ErrOrder
	}
	if w.confirmed < through {
		w.progress = time.Now()
		if w.offered-w.confirmed >= inFlight {
			w.signal()
		}
	}
	for w.confirmed < through {
		first := &w.pending[0]
		w.bytes -= first.bytes
		w.sound -= first.sound
		*first = item[T]{}
		w.pending = w.pending[1:]
		w.confirmed++
	}
	return nil
}

// Receive is called in order by one reader. It commits the sequence only
// after admit has handed it to its owner. No lock crosses admission.
// A control frame has sequence zero. A duplicate can confirm delivery
// but must never reach the application.
// Delay uses the least transit time observed, not synchronized wall clocks.
func (w *Window[T]) Receive(h voicelink.Delivery, admit func(time.Duration) error) (bool, error) {
	ok, delay, err := w.inspect(h)
	if !ok {
		return false, err
	}
	if admit != nil {
		if err := admit(delay); err != nil {
			return false, err
		}
	}
	w.mu.Lock()
	w.accepted++
	if w.accepted%25 == 0 {
		w.signal()
	}
	w.mu.Unlock()
	return true, nil
}

func (w *Window[T]) inspect(h voicelink.Delivery) (bool, time.Duration, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.confirm(h.Through); err != nil {
		return false, 0, err
	}
	if h.Sequence == 0 || h.Sequence <= w.accepted {
		return false, 0, nil
	}
	if h.Sequence != w.accepted+1 || h.Elapsed < 0 {
		return false, 0, ErrOrder
	}
	now := time.Now()
	origin := now.Add(-h.Elapsed)
	if w.origin.IsZero() || origin.Before(w.origin) {
		w.origin = origin
	}
	return true, min(Limit, origin.Sub(w.origin)), nil
}

// Next offers one pending message, or just a receipt when caught up. The
// browser sound device pulls on its own clock instead of running a writer.
func (w *Window[T]) Next(since uint64) (T, voicelink.Delivery) {
	w.mu.Lock()
	defer w.mu.Unlock()
	h := voicelink.Delivery{Through: w.accepted}
	var m T
	since = max(since, w.confirmed)
	if i := since - w.confirmed; i < inFlight && i < uint64(len(w.pending)) {
		p := w.pending[i]
		h.Sequence, h.Elapsed, m = since+1, p.elapsed, p.value
		w.offered = max(w.offered, h.Sequence)
	}
	return m, h
}

// Write sends each pending item once on this carrier. A fresh writer starts
// at the peer's acknowledged position, even after an uncertain final write.
// Acknowledgments ride with outgoing traffic. Idle peers still confirm tails.
func (w *Window[T]) Write(ctx context.Context, since uint64, send func(T, voicelink.Delivery) error) error {
	w.mu.Lock()
	if since < w.confirmed {
		w.mu.Unlock()
		return ErrOrder
	}
	// Do not mistake the age of the old backlog for another outage.
	w.progress = time.Now()
	err := w.confirm(since)
	w.mu.Unlock()
	if err != nil {
		return err
	}
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	var told uint64
	var due bool
	for ctx.Err() == nil {
		m, h := w.Next(since)
		if h.Sequence != 0 {
			since = h.Sequence
		}
		if h.Sequence != 0 || h.Through > told && (due || h.Through-told >= 25) {
			if err := send(m, h); err != nil {
				return err
			}
			told = h.Through
			due = false
			continue
		}
		select {
		case <-ctx.Done():
		case <-w.wake:
		case <-tick.C:
			due = true
		}
	}
	return ctx.Err()
}
