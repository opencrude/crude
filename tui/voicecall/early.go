package voicecall

import (
	"slices"
	"time"

	"crude/internal/audio"
	"crude/types/voicelink"
)

// earlyLead is the sound from before the first word that is kept. The detector
// needs a moment to be sure of speech.
const earlyLead = int(200 * time.Millisecond / audio.FrameDuration)

// openEarly opens the microphone while the service still connects. That takes
// up to six seconds, and a person speaks as soon as they start a call. Their
// words wait in out. If the devices do not open, Ready opens them again and
// reports the reason.
func (c *Call) openEarly() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.stopped && c.ctx.Err() == nil {
		_ = c.openDevices(true)
	}
}

// waitsForWords drops the silence before the first word, so that the call does
// not begin late. It runs under c.mu, before Ready.
func (c *Call) waitsForWords(frame []int16) {
	if c.begun {
		return
	}
	if c.begun, _ = c.early.Speech(frame, audio.LinkRate); !c.begun && c.queued >= earlyLead {
		first := slices.IndexFunc(c.out, func(m voicelink.Up) bool { return len(m.Audio) > 0 })
		c.out = slices.Delete(c.out, first, first+1)
		c.queued--
	}
}

// release gives the core what waited for Ready, with the age of its sound. The
// core sends old sound at normal speed. It runs under c.mu.
func (c *Call) release() {
	c.ready = true
	var age time.Duration
	for i := len(c.out) - 1; i >= 0; i-- {
		if m := &c.out[i]; len(m.Audio) > 0 {
			age += audio.FrameDuration
			m.Age = max(m.Age, age)
		}
	}
	select {
	case c.wake <- struct{}{}:
	default:
	}
}
