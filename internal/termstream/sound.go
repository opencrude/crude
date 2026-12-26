package termstream

import (
	"encoding/binary"
	"fmt"
)

// A shell that runs a voice activity uses the viewer's microphone and
// speakers. KindSound frames tell the viewer what to do; KindAudio frames
// carry the device's periods back. Audio is mono 16-bit little-endian PCM at
// 24 kHz. The viewer's audio clock drives the exchange: each period it sends
// the microphone (or, with speakers only, a tick) and the shell answers with
// the speech for that period.

// SoundOut operations (the first byte of a KindSound payload).
const (
	// SoundOpen opens the devices; the second byte is a SoundMode.
	SoundOpen byte = 1
	// SoundPlay queues PCM to play (the rest of the payload).
	SoundPlay byte = 2
	// SoundFlush drops speech the viewer has queued but not played.
	SoundFlush byte = 3
	// SoundClose closes the devices.
	SoundClose byte = 4
)

// Sound modes of SoundOpen.
const (
	SoundSpeakers   byte = 0 // play only
	SoundMicrophone byte = 1 // record only
	SoundBoth       byte = 2 // play and record (the viewer cancels echo)
)

// AudioIn kinds (the first byte of a KindAudio payload).
const (
	// AudioMicrophone is one period of microphone PCM.
	AudioMicrophone byte = 1
	// AudioTick is one period with speakers only: a uvarint sample count.
	AudioTick byte = 2
	// AudioFailed says the devices could not open or stopped: UTF-8 words
	// for the person, such as a refused microphone permission.
	AudioFailed byte = 3
)

// MaxAudioPeriod bounds the samples of one period (100 ms at 24 kHz).
const MaxAudioPeriod = 2400

// AudioIn is one decoded KindAudio payload.
type AudioIn struct {
	Kind    byte
	PCM     []byte
	Samples int
	Failure string
}

// DecodeAudio checks a KindAudio payload.
func DecodeAudio(p []byte) (AudioIn, error) {
	if len(p) == 0 {
		return AudioIn{}, fmt.Errorf("%w: empty audio frame", ErrFrame)
	}
	in := AudioIn{Kind: p[0]}
	switch p[0] {
	case AudioMicrophone:
		in.PCM = p[1:]
		in.Samples = len(in.PCM) / 2
		if len(in.PCM)%2 != 0 || in.Samples == 0 || in.Samples > MaxAudioPeriod {
			return AudioIn{}, fmt.Errorf("%w: microphone period of %d bytes", ErrFrame, len(in.PCM))
		}
	case AudioTick:
		n, size := binary.Uvarint(p[1:])
		if size <= 0 || size != len(p)-1 || n == 0 || n > MaxAudioPeriod {
			return AudioIn{}, fmt.Errorf("%w: audio tick", ErrFrame)
		}
		in.Samples = int(n)
	case AudioFailed:
		in.Failure = string(p[1:])
	default:
		return AudioIn{}, fmt.Errorf("%w: audio kind %d", ErrFrame, p[0])
	}
	return in, nil
}

// ValidSound checks a KindSound payload.
func ValidSound(p []byte) bool {
	if len(p) == 0 {
		return false
	}
	switch p[0] {
	case SoundOpen:
		return len(p) == 2 && p[1] <= SoundBoth
	case SoundPlay:
		return len(p) > 1 && len(p)%2 == 1
	case SoundFlush, SoundClose:
		return len(p) == 1
	}
	return false
}
