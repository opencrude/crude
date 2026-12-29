// Package audiodevice plays speech and captures the microphone for a voice
// activity, at audio.LinkRate mono, and removes the speakers' echo from the
// microphone so a person can talk over the speech. Backends are the native
// sound system (miniaudio) and, in a browser, the page's Web Audio.
package audiodevice

import (
	"errors"
	"math"
	"sync"
	"sync/atomic"
	"time"

	"crude/internal/audio"
)

// ErrUnavailable means this build or platform has no sound devices.
var ErrUnavailable = errors.New("this build of Crude has no sound devices")

// Backend is a sound device pair. process runs on the device's own thread
// for every period: it fills out with speech and receives the microphone in
// in (nil without a microphone). Both are mono at audio.LinkRate. failed
// reports a device that stopped by itself, in words for the person.
type Backend interface {
	Start(process func(out, in []int16), failed func(error)) error
	Close() error
}

// EchoFree is a backend whose microphone already has the speakers' echo
// removed (a browser's echo cancellation).
type EchoFree interface{ CancelsEcho() bool }

// Flusher is a backend that holds speech of its own (a remote viewer's
// buffer) and can drop it.
type Flusher interface{ Flush() }

// Conversation is an open page device that can wait for its own link.
// OnReturn is installed before Start, only for Talk. A return reports
// whether more sound was lost than the page could retain.
type Conversation interface {
	OnReturn(func(lost bool))
	SetConnected(bool)
	// CapturedAt is valid during process. Zero means live sound.
	CapturedAt() time.Time
}

// Mode is what an activity needs from the devices.
type Mode int

const (
	// Playback plays speech only (read aloud); no microphone is opened.
	Playback Mode = iota
	// Capture records only (dictation).
	Capture
	// Both plays and records at once (a conversation).
	Both
)

// Opener opens the platform's backend for a mode.
type Opener func(Mode) (Backend, error)

// Duplex is an open device pair with a speech queue.
type Duplex struct {
	backend Backend
	listen  bool
	capture func([]int16, int64, time.Time)
	frames  chan frame
	done    chan struct{}
	failed  chan error
	closeMu sync.Once

	mu       sync.Mutex
	queue    []int16
	held     bool  // tentative interruption; keep queued sound and capture the microphone
	captured int64 // microphone samples admitted to the cleaner
	audible  int   // queued samples through the last audible frame
	played   int   // samples of the current reply that reached the speakers

	level, spoken meter // of the microphone, and of the speech, in the last period
}

// meter is a level that the shell reads without waiting for the device.
type meter struct{ bits atomic.Uint64 }

func (m *meter) set(level float64) { m.bits.Store(math.Float64bits(level)) }
func (m *meter) get() float64      { return math.Float64frombits(m.bits.Load()) }

type frame struct {
	near, far  []int16
	capturedAt time.Time
}

// Open opens the devices for mode with the platform backend. capture
// receives echo-free audio and its first sample position on a worker.
// The last argument is the capture time of restored sound, zero for live input.
// Filter priming precedes position zero. Playback does not call capture.
func Open(mode Mode, capture func([]int16, int64, time.Time)) (*Duplex, error) {
	return New(platform, mode, capture)
}

// New opens the devices with open; tests pass a simulated backend.
func New(open Opener, mode Mode, capture func([]int16, int64, time.Time)) (*Duplex, error) {
	backend, err := open(mode)
	if err != nil {
		return nil, err
	}
	d := &Duplex{backend: backend, listen: mode != Playback, capture: capture, frames: make(chan frame, 64), done: make(chan struct{}), failed: make(chan error, 1)}
	d.level.set(audio.Silence)
	d.spoken.set(audio.Silence)
	if mode != Playback {
		echoFree := false
		if e, ok := backend.(EchoFree); ok {
			echoFree = e.CancelsEcho()
		}
		go d.clean(mode == Both && !echoFree)
	}
	fail := func(err error) {
		select {
		case d.failed <- err:
		default:
		}
	}
	if err := backend.Start(d.process, fail); err != nil {
		d.Close()
		return nil, err
	}
	return d, nil
}

// process runs on the device thread: it must not block or allocate much.
func (d *Duplex) process(out, in []int16) {
	d.mu.Lock()
	n := 0
	if !d.held {
		n = copy(out, d.queue)
	}
	d.queue = d.queue[n:]
	if len(d.queue) == 0 {
		d.queue = nil
	}
	d.played += n
	d.audible = max(0, d.audible-n)
	clear(out[n:])
	// Publish the capture position and speaker progress together. A turn
	// opened at this point must exclude the input paired with this output.
	if in != nil && d.listen {
		f := frame{near: append([]int16(nil), in...), far: append([]int16(nil), out...)}
		if page, ok := d.backend.(Conversation); ok {
			f.capturedAt = page.CapturedAt()
		}
		select {
		case d.frames <- f:
			d.captured += int64(len(in))
		default:
			// A native callback cannot wait. A numbered browser period, however,
			// is about to be acknowledged. Its serial pump can yield to the cleaner.
			if _, page := d.backend.(Conversation); page {
				d.captured += int64(len(in))
				d.mu.Unlock()
				select {
				case d.frames <- f:
				case <-d.done:
				}
				d.spoken.set(audio.Level(out[:n]))
				return
			}
		}
	}
	d.mu.Unlock()
	d.spoken.set(audio.Level(out[:n]))
}

// clean removes the echo and hands the microphone to capture.
func (d *Duplex) clean(echo bool) {
	var first int64
	var canceller *audio.EchoCanceller
	if echo {
		canceller = audio.NewEchoCanceller()
		first = -audio.EchoDelay
	}
	for {
		select {
		case f := <-d.frames:
			samples := f.near
			if canceller != nil {
				samples = canceller.Process(f.near, f.far)
			}
			if len(samples) > 0 {
				d.level.set(audio.Level(samples))
				if d.capture != nil {
					d.capture(samples, first, f.capturedAt)
					first += int64(len(samples))
				}
			}
		case <-d.done:
			return
		}
	}
}

// Failed delivers the error of a device that stopped by itself.
func (d *Duplex) Failed() <-chan error { return d.failed }

// Play queues speech.
func (d *Duplex) Play(samples []int16) {
	audible := audio.Level(samples) > audio.AudibleLevel
	d.mu.Lock()
	d.queue = append(d.queue, samples...)
	if audible {
		d.audible = len(d.queue)
	}
	d.mu.Unlock()
}

// CaptureBoundary returns the next microphone sample position and whether
// all queued speech has played. A live stream may still be sending silence.
func (d *Duplex) CaptureBoundary() (first int64, quiet bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.captured, d.audible == 0
}

// Pending is how much queued speech has not played yet.
func (d *Duplex) Pending() time.Duration {
	d.mu.Lock()
	defer d.mu.Unlock()
	return audio.Duration(len(d.queue), audio.LinkRate)
}

// BeginReply places the playback counter at the next sample to enqueue.
// A cue, silence or the tail of an earlier answer does not count toward it.
func (d *Duplex) BeginReply() {
	d.mu.Lock()
	d.played = -len(d.queue)
	d.mu.Unlock()
}

// Hold pauses or resumes only the speaker. A confirmed interruption uses
// Stop instead, which also clears the hold for the next reply.
func (d *Duplex) Hold(held bool) {
	d.mu.Lock()
	d.held = held
	d.mu.Unlock()
}

// Stop drops the queued speech and returns how much of the current reply
// reached the speakers. The next reply counts from zero.
func (d *Duplex) Stop() time.Duration {
	d.mu.Lock()
	played := audio.Duration(max(0, d.played), audio.LinkRate)
	d.queue, d.played, d.audible, d.held = nil, 0, 0, false
	d.mu.Unlock()
	if f, ok := d.backend.(Flusher); ok {
		f.Flush() // can wait for a remote viewer
	}
	return played
}

// Levels are the last levels of the microphone and of the speech in dBFS, for
// a level meter.
func (d *Duplex) Levels() (microphone, speech float64) {
	return d.level.get(), d.spoken.get()
}

// Close stops the devices.
func (d *Duplex) Close() error {
	var err error
	d.closeMu.Do(func() {
		err = d.backend.Close()
		close(d.done)
	})
	return err
}
