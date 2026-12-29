package webshell

import (
	"crypto/rand"
	"errors"
	"sync"
	"time"

	"crude/internal/audio"
	"crude/internal/audiodevice"
	"crude/internal/callstream"
	"crude/internal/termstream"
)

// viewerSound is the viewer's microphone and speakers. The page's audio
// clock drives it: every KindAudio period runs the device callback once and
// the speech for that period goes back in a KindSound frame.
type viewerSound struct {
	out *termstream.Writer

	mu     sync.Mutex
	active *viewerDevice
}

func (v *viewerSound) open(mode audiodevice.Mode) (audiodevice.Backend, error) {
	return &viewerDevice{sound: v, mode: mode}, nil
}

// period handles one KindAudio frame.
func (v *viewerSound) period(in termstream.AudioIn) {
	v.mu.Lock()
	device := v.active
	if device != nil && device.timer != nil {
		device.last = time.Now()
	}
	v.mu.Unlock()
	if device == nil {
		return
	}
	switch in.Kind {
	case termstream.AudioFailed:
		device.failed(errors.New(in.Failure))
		return
	case termstream.AudioBack, termstream.AudioPeriod:
		if device.wire == nil {
			return
		}
		if in.Kind == termstream.AudioBack {
			// The page, not the last successful pipe write, owns the speaker cursor.
			device.sendMu.Lock()
			_, err := device.wire.Receive(in.Delivery, nil)
			device.cursor = in.Delivery.Through
			device.sendMu.Unlock()
			if err != nil {
				device.failed(err)
				return
			}
			device.returned(in.Lost)
			device.drain()
			return
		}
		_, err := device.wire.Receive(in.Delivery, func(delay time.Duration) error {
			if delay > 100*time.Millisecond {
				device.at = time.Now().Add(-delay)
			}
			device.run(audio.Samples(in.PCM), in.Samples)
			device.at = time.Time{}
			return nil
		})
		if err != nil {
			device.failed(err)
			return
		}
		device.drain()
	case termstream.AudioMicrophone:
		if device.wire != nil {
			return
		}
		device.run(audio.Samples(in.PCM), in.Samples)
	case termstream.AudioTick:
		if device.wire != nil {
			return
		}
		device.run(nil, in.Samples)
	}
}

// A second tab shares the device pairing, but never the microphone. Only
// the page still holding this call in memory can continue it.
func (v *viewerSound) rejoin(call string) {
	v.mu.Lock()
	device := v.active
	if call != "" && device != nil && device.call == call && time.Since(device.last) < callLimit {
		v.mu.Unlock()
		device.SetConnected(true)
		return
	}
	v.active = nil
	v.mu.Unlock()
	if device != nil {
		device.failed(errors.New("voice stopped because another page opened this session"))
	}
	if call != "" {
		_ = v.out.Write(termstream.KindSound, []byte{termstream.SoundClose})
	}
}

// A hosted shell can outlive a page that never returns. Its audio clock
// stops with the connection. Do not retain the voice service for the whole
// workspace grace period.
const callLimit = callstream.Limit

func (d *viewerDevice) expire() {
	d.sound.mu.Lock()
	if d.sound.active != d {
		d.sound.mu.Unlock()
		return
	}
	if left := callLimit - time.Since(d.last); left > 0 {
		d.timer.Reset(left)
		d.sound.mu.Unlock()
		return
	}
	d.sound.mu.Unlock()
	d.failed(errors.New("the connection did not return. Start Talk again"))
}

type viewerDevice struct {
	sound        *viewerSound
	mode         audiodevice.Mode
	process      func(out, in []int16)
	failed       func(error)
	out          []int16
	at           time.Time // owned by the page's audio pump
	call         string
	wire         *callstream.Window[[]byte]
	sendMu       sync.Mutex
	cursor, told uint64
	returned     func(bool)
	timer        *time.Timer // timer and last protected by sound.mu
	last         time.Time
}

func (d *viewerDevice) CapturedAt() time.Time { return d.at }

func (d *viewerDevice) OnReturn(fn func(bool)) {
	var id [termstream.CallTagSize]byte
	if _, err := rand.Read(id[:]); err != nil {
		panic(err)
	}
	d.wire = callstream.New[[]byte]()
	d.call, d.returned = string(id[:]), fn
}

// A late timer or a pending flush must never reach a newer microphone.
func (d *viewerDevice) write(payload []byte) error {
	d.sound.mu.Lock()
	defer d.sound.mu.Unlock()
	if d.sound.active != d {
		return nil
	}
	return d.sound.out.Write(termstream.KindSound, payload)
}

func (d *viewerDevice) SetConnected(connected bool) {
	payload := []byte{termstream.SoundLost}
	if connected {
		payload = termstream.SoundReceipt(d.call, d.wire.Accepted())
	}
	_ = d.write(payload)
}

var (
	_ audiodevice.EchoFree = (*viewerDevice)(nil)
	_ audiodevice.Flusher  = (*viewerDevice)(nil)
)

func (d *viewerDevice) Start(process func(out, in []int16), failed func(error)) error {
	d.process, d.failed = process, failed
	modes := map[audiodevice.Mode]byte{audiodevice.Playback: termstream.SoundSpeakers, audiodevice.Capture: termstream.SoundMicrophone, audiodevice.Both: termstream.SoundBoth}
	d.sound.mu.Lock()
	previous := d.sound.active
	d.sound.active = d
	if d.call != "" {
		d.last = time.Now()
		d.timer = time.AfterFunc(callLimit, d.expire)
	}
	d.sound.mu.Unlock()
	if previous != nil {
		previous.failed(errors.New("another voice activity took the microphone"))
	}
	return d.write(append([]byte{termstream.SoundOpen, modes[d.mode]}, d.call...))
}

func (d *viewerDevice) run(in []int16, samples int) {
	if cap(d.out) < samples {
		d.out = make([]int16, samples)
	}
	out := d.out[:samples]
	d.process(out, in)
	for _, s := range out {
		if s != 0 {
			payload := audio.AppendBytes([]byte{termstream.SoundPlay}, out)
			d.emit(payload)
			return
		}
	}
}

// CancelsEcho: the page asks the browser for echo cancellation.
func (d *viewerDevice) CancelsEcho() bool { return true }

func (d *viewerDevice) Flush() {
	d.emit([]byte{termstream.SoundFlush})
	d.drain()
}

func (d *viewerDevice) emit(p []byte) {
	if d.wire == nil {
		_ = d.write(p)
		return
	}
	if err := d.wire.Queue(p, len(p), len(p)-1); err != nil {
		d.failed(err)
	}
}

// Both the microphone pump and an interruption can have output. A lost
// attachment leaves unconfirmed speaker periods here, not in the pipe.
func (d *viewerDevice) drain() {
	if d.wire == nil {
		return
	}
	d.sendMu.Lock()
	defer d.sendMu.Unlock()
	for {
		p, h := d.wire.Next(d.cursor)
		if h.Sequence == 0 && h.Through-d.told < 25 {
			return
		}
		if err := d.write(termstream.SoundMessage(p, h)); err != nil {
			d.failed(err)
			return
		}
		d.told = h.Through
		if h.Sequence == 0 {
			return
		}
		d.cursor = h.Sequence
	}
}

func (d *viewerDevice) Close() error {
	d.sound.mu.Lock()
	if d.timer != nil {
		d.timer.Stop()
	}
	defer d.sound.mu.Unlock()
	if d.sound.active != d {
		return nil
	}
	d.sound.active = nil
	return d.sound.out.Write(termstream.KindSound, []byte{termstream.SoundClose})
}
