//go:build cgo && !js

package audiodevice

import (
	"errors"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/gen2brain/malgo"

	"crude/internal/audio"
)

// The miniaudio context is shared by every device of the process.
var (
	contextOnce sync.Once
	soundSystem *malgo.AllocatedContext
	contextErr  error
)

func platform(mode Mode) (Backend, error) {
	contextOnce.Do(func() {
		soundSystem, contextErr = malgo.InitContext(nil, malgo.ContextConfig{}, nil)
	})
	if contextErr != nil {
		return nil, ErrUnavailable
	}
	kind := malgo.Duplex
	switch mode {
	case Playback:
		kind = malgo.Playback
	case Capture:
		kind = malgo.Capture
	}
	return &native{kind: kind}, nil
}

type native struct {
	kind    malgo.DeviceType
	device  *malgo.Device
	closing atomic.Bool
}

func (n *native) Start(process func(out, in []int16), failed func(error)) error {
	config := malgo.DefaultDeviceConfig(n.kind)
	config.SampleRate = audio.LinkRate
	config.PeriodSizeInMilliseconds = 10
	config.Playback.Format, config.Playback.Channels = malgo.FormatS16, 1
	config.Capture.Format, config.Capture.Channels = malgo.FormatS16, 1
	var silence []int16
	callbacks := malgo.DeviceCallbacks{Data: func(output, input []byte, frames uint32) {
		out := samplesOf(output)
		if out == nil { // capture only
			if cap(silence) < int(frames) {
				silence = make([]int16, frames)
			}
			out = silence[:frames]
		}
		process(out, samplesOf(input))
	}, Stop: func() {
		if n.closing.Load() {
			return
		}
		failed(errors.New("the sound device stopped. Check that it is still connected"))
	}}
	device, err := malgo.InitDevice(soundSystem.Context, config, callbacks)
	if err != nil {
		return err
	}
	n.device = device
	return device.Start()
}

func (n *native) Close() error {
	n.closing.Store(true)
	if n.device != nil {
		n.device.Uninit()
		n.device = nil
	}
	return nil
}

// samplesOf views 16-bit PCM bytes as samples without a copy.
func samplesOf(b []byte) []int16 {
	if len(b) < 2 {
		return nil
	}
	return unsafe.Slice((*int16)(unsafe.Pointer(&b[0])), len(b)/2)
}
