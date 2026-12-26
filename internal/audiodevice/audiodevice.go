// Package audiodevice plays speech and captures the microphone for a voice
// activity, at audio.LinkRate mono, and removes the speakers' echo from the
// microphone so a person can talk over the speech. Backends are the native
// sound system (miniaudio) and, in a browser, the page's Web Audio.
package audiodevice

import (
	"errors"
	"sync"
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

// echoTail is the echo path the canceller models: output latency plus the
// room's reverberation.
const echoTail = 250 * time.Millisecond

// Duplex is an open device pair with a speech queue.
type Duplex struct {
	backend Backend
	listen  bool
	capture func([]int16)
	frames  chan frame
	done    chan struct{}
	failed  chan error
	closeMu sync.Once

	mu     sync.Mutex
	queue  []int16
	played int // samples of the current reply that reached the speakers
	level  float64
}

type frame struct{ near, far []int16 }

// Open opens the devices for mode with the platform backend. capture
// receives echo-free microphone audio on a worker goroutine; it is unused
// for Playback.
func Open(mode Mode, capture func([]int16)) (*Duplex, error) {
	return New(platform, mode, capture)
}

// New opens the devices with open; tests pass a simulated backend.
func New(open Opener, mode Mode, capture func([]int16)) (*Duplex, error) {
	backend, err := open(mode)
	if err != nil {
		return nil, err
	}
	d := &Duplex{backend: backend, listen: mode != Playback, capture: capture, frames: make(chan frame, 64), done: make(chan struct{}), failed: make(chan error, 1)}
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
	n := copy(out, d.queue)
	d.queue = d.queue[n:]
	if len(d.queue) == 0 {
		d.queue = nil
	}
	d.played += n
	d.mu.Unlock()
	clear(out[n:])
	if in == nil || !d.listen {
		return
	}
	f := frame{near: append([]int16(nil), in...), far: append([]int16(nil), out...)}
	select {
	case d.frames <- f:
	default: // the worker is behind; drop rather than stall the device
	}
}

// clean removes the echo and hands the microphone to capture.
func (d *Duplex) clean(echo bool) {
	var canceller *audio.EchoCanceller
	if echo {
		canceller = audio.NewEchoCanceller(audio.LinkRate, echoTail)
	}
	for {
		select {
		case f := <-d.frames:
			samples := f.near
			if canceller != nil {
				samples = canceller.Process(f.near, f.far)
			}
			if len(samples) > 0 {
				d.mu.Lock()
				d.level = audio.Level(samples)
				d.mu.Unlock()
				if d.capture != nil {
					d.capture(samples)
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
	d.mu.Lock()
	d.queue = append(d.queue, samples...)
	d.mu.Unlock()
}

// Pending is how much queued speech has not played yet.
func (d *Duplex) Pending() time.Duration {
	d.mu.Lock()
	defer d.mu.Unlock()
	return audio.Duration(len(d.queue), audio.LinkRate)
}

// Stop drops the queued speech and returns how much of the current reply
// reached the speakers. The next reply counts from zero.
func (d *Duplex) Stop() time.Duration {
	d.mu.Lock()
	defer d.mu.Unlock()
	played := audio.Duration(d.played, audio.LinkRate)
	d.queue, d.played = nil, 0
	if f, ok := d.backend.(Flusher); ok {
		f.Flush()
	}
	return played
}

// Level is the microphone's last level in dBFS, for a level meter.
func (d *Duplex) Level() float64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.level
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
