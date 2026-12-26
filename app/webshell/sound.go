package webshell

import (
	"errors"
	"sync"

	"crude/internal/audio"
	"crude/internal/audiodevice"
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
	v.mu.Unlock()
	if device == nil {
		return
	}
	switch in.Kind {
	case termstream.AudioFailed:
		device.failed(errors.New(in.Failure))
		return
	case termstream.AudioMicrophone:
		device.run(audio.Samples(in.PCM), in.Samples)
	case termstream.AudioTick:
		device.run(nil, in.Samples)
	}
}

// viewerChanged ends a voice activity when another viewer takes the
// session: its sound devices stayed with the old viewer.
func (v *viewerSound) viewerChanged() {
	v.mu.Lock()
	device := v.active
	v.active = nil
	v.mu.Unlock()
	if device != nil {
		device.failed(errors.New("voice stopped because another device opened this session"))
	}
}

type viewerDevice struct {
	sound   *viewerSound
	mode    audiodevice.Mode
	process func(out, in []int16)
	failed  func(error)
	out     []int16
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
	d.sound.mu.Unlock()
	if previous != nil {
		previous.failed(errors.New("another voice activity took the microphone"))
	}
	return d.sound.out.Write(termstream.KindSound, []byte{termstream.SoundOpen, modes[d.mode]})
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
			_ = d.sound.out.Write(termstream.KindSound, payload)
			return
		}
	}
}

// CancelsEcho: the page asks the browser for echo cancellation.
func (d *viewerDevice) CancelsEcho() bool { return true }

func (d *viewerDevice) Flush() {
	_ = d.sound.out.Write(termstream.KindSound, []byte{termstream.SoundFlush})
}

func (d *viewerDevice) Close() error {
	d.sound.mu.Lock()
	mine := d.sound.active == d
	if mine {
		d.sound.active = nil
	}
	d.sound.mu.Unlock()
	if mine {
		return d.sound.out.Write(termstream.KindSound, []byte{termstream.SoundClose})
	}
	return nil
}
