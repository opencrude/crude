//go:build !js

package voice

import (
	"fmt"
	"slices"
	"time"

	"github.com/pion/opus"
	"github.com/pion/rtp"

	"crude/internal/audio"
)

// A call shares the upload with everything else on the network. With a packet
// each 20 ms, also in silence, the upload of one real connection could not
// keep up, and words waited in its queue for up to 80 seconds. So a quiet
// microphone sends nothing. Never put more frames into one packet: with three,
// the live service understood loud English and lost a quiet voice and Persian.
const (
	uplinkBitrate = 24000
	uplinkFrame   = opusRate / 50 // samples of one Opus frame, 20 ms
	// quietAfter is the silence that still goes out after the last sound: the
	// service hears the end of a turn in it.
	quietAfter = int(time.Second / audio.FrameDuration)
	// leadIn goes out before the next sound, so that a soft first syllable is
	// not lost.
	leadIn = int(300 * time.Millisecond / audio.FrameDuration)
	// learning is the start of a call. The gate does not know the room yet.
	learning = int(3 * time.Second / audio.FrameDuration)
)

// uplink turns the sound of the microphone into the packets of a call.
type uplink struct {
	send     func(*rtp.Packet) error
	resample *audio.Resampler
	encoder  *opus.Encoder
	sequence rtp.Sequencer
	gate     audio.Gate
	quiet    int       // frames since the last sound
	pending  []int16   // samples of a frame that is not complete
	lead     [][]int16 // the newest frames of a silence that does not go out
	now      uint32    // RTP time of the next frame
	gap      bool      // the next packet follows a silence that did not go out
	encoded  []byte
}

func newUplink(send func(*rtp.Packet) error) (*uplink, error) {
	encoder, err := opus.NewEncoder(opus.WithSampleRate(opusRate), opus.WithChannels(1), opus.WithBitrate(uplinkBitrate), opus.WithApplication(opus.ApplicationVoIP))
	return &uplink{
		send: send, encoder: encoder, resample: audio.NewResampler(audio.LinkRate, opusRate),
		sequence: rtp.NewRandomSequencer(), quiet: quietAfter - learning, encoded: make([]byte, 1500), gap: true,
	}, err
}

// push takes sound at the rate of the link. The RTP clock also counts the
// silence that does not go out.
func (u *uplink) push(samples []int16) error {
	u.pending = append(u.pending, u.resample.Process(samples)...)
	for len(u.pending) >= uplinkFrame {
		if err := u.frame(u.pending[:uplinkFrame]); err != nil {
			return err
		}
		u.pending = u.pending[uplinkFrame:]
	}
	return nil
}

func (u *uplink) frame(pcm []int16) error {
	at := u.now
	u.now += uplinkFrame
	if u.gate.Sound(pcm, opusRate) {
		u.quiet = 0
	} else {
		u.quiet++
	}
	if u.quiet >= quietAfter {
		if len(u.lead) == leadIn {
			u.lead = slices.Delete(u.lead, 0, 1)
		}
		u.lead = append(u.lead, slices.Clone(pcm))
		u.gap = true
		return nil
	}
	for i, frame := range u.lead {
		if err := u.add(frame, at-uint32(len(u.lead)-i)*uplinkFrame); err != nil {
			return err
		}
	}
	u.lead = nil
	return u.add(pcm, at)
}

// add sends one frame of sound that starts at the RTP time at.
func (u *uplink) add(pcm []int16, at uint32) error {
	n, err := u.encoder.Encode(audio.Bytes(pcm), u.encoded)
	if err != nil {
		return fmt.Errorf("could not encode the voice call audio: %w", err)
	}
	packet := rtp.Packet{Version: 2, Marker: u.gap, SequenceNumber: u.sequence.NextSequenceNumber(), Timestamp: at, Payload: slices.Clone(u.encoded[:n])}
	u.gap = false
	if err := u.send(&packet); err != nil {
		return fmt.Errorf("the voice call stopped: %w", err)
	}
	return nil
}
