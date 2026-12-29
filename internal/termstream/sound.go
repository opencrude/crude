package termstream

import (
	"encoding/binary"
	"fmt"
	"time"

	"crude/types/voicelink"
)

// A shell that runs a voice activity uses the viewer's microphone and
// speakers. KindSound frames tell the viewer what to do; KindAudio frames
// carry the device's periods back. Audio is mono 16-bit little-endian PCM at
// 24 kHz. The viewer's audio clock drives the exchange: each period it sends
// the microphone (or, with speakers only, a tick) and the shell answers with
// the speech for that period.

// CallTagSize is the length of the opaque label of one open microphone.
// The page keeps it only in memory. It grants no access to a shell.
const CallTagSize = 16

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
	// SoundLost tells a device-hosted page to hold the open conversation.
	SoundLost byte = 5
	// SoundBack acknowledges a still-open conversation by its label.
	SoundBack byte = 6
	// SoundPacket encloses one sequenced speaker command or a receipt.
	SoundPacket byte = 7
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
	// AudioPeriod is one numbered microphone period in Talk. Its receipt
	// and elapsed milliseconds precede exactly 20 ms of PCM.
	AudioPeriod byte = 4
	// AudioBack confirms the page has the same microphone. A set byte
	// reports that the page could not keep the whole interruption.
	AudioBack byte = 5
)

// MaxAudioPeriod bounds the samples of one period (100 ms at 24 kHz).
const MaxAudioPeriod = 2400

// AudioIn is one decoded KindAudio payload.
type AudioIn struct {
	Kind     byte
	PCM      []byte
	Samples  int
	Failure  string
	Delivery voicelink.Delivery
	Lost     bool
}

// DecodeAudio checks a KindAudio payload.
func DecodeAudio(p []byte) (AudioIn, error) {
	if len(p) == 0 {
		return AudioIn{}, fmt.Errorf("%w: empty audio frame", ErrFrame)
	}
	in := AudioIn{Kind: p[0]}
	switch p[0] {
	case AudioBack:
		if len(p) != 6 || p[1] > 1 {
			return AudioIn{}, ErrFrame
		}
		in.Lost = p[1] != 0
		in.Delivery.Through = uint64(binary.LittleEndian.Uint32(p[2:]))
	case AudioPeriod:
		if len(p) != 13+960 {
			return AudioIn{}, ErrFrame
		}
		in.Delivery.Sequence = uint64(binary.LittleEndian.Uint32(p[1:]))
		in.Delivery.Through = uint64(binary.LittleEndian.Uint32(p[5:]))
		in.Delivery.Elapsed = time.Duration(binary.LittleEndian.Uint32(p[9:])) * time.Millisecond
		if in.Delivery.Sequence == 0 {
			return AudioIn{}, ErrFrame
		}
		p = p[12:]
		fallthrough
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
		return (len(p) == 2 || len(p) == 2+CallTagSize && p[1] != SoundSpeakers) && p[1] <= SoundBoth
	case SoundBack:
		return len(p) == 1+CallTagSize+4
	case SoundPacket:
		if len(p) < 9 {
			return false
		}
		if binary.LittleEndian.Uint32(p[1:]) == 0 {
			return len(p) == 9
		}
		return len(p) > 9 && (p[9] == SoundPlay || p[9] == SoundFlush) && ValidSound(p[9:])
	case SoundPlay:
		return len(p) > 1 && len(p)%2 == 1
	case SoundFlush, SoundClose, SoundLost:
		return len(p) == 1
	}
	return false
}

// SoundReceipt confirms the last microphone period admitted by this shell.
func SoundReceipt(call string, through uint64) []byte {
	return binary.LittleEndian.AppendUint32(append([]byte{SoundBack}, call...), uint32(through))
}

// SoundMessage frames speaker delivery in the same order as the audio clock.
func SoundMessage(m []byte, h voicelink.Delivery) []byte {
	p := make([]byte, 9, 9+len(m))
	p[0] = SoundPacket
	binary.LittleEndian.PutUint32(p[1:], uint32(h.Sequence))
	binary.LittleEndian.PutUint32(p[5:], uint32(h.Through))
	return append(p, m...)
}
