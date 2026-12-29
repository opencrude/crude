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
// keep up, and words waited in its queue for up to 80 seconds. So a packet
// holds more sound, and a quiet microphone sends nothing.
const (
	uplinkBitrate = 24000
	uplinkFrame   = opusRate / 50 // samples of one Opus frame, 20 ms
	packetFrames  = 3
	// quietAfter is the silence that still goes out after the last sound: the
	// service hears the end of a turn in it.
	quietAfter = int(time.Second / audio.FrameDuration)
	// leadIn goes out before the next sound, so that a soft first syllable is
	// not lost.
	leadIn = int(300 * time.Millisecond / audio.FrameDuration)
	// learning is the start of a call. The detector does not know the room yet.
	learning = int(3 * time.Second / audio.FrameDuration)
)

// uplink turns the sound of the microphone into the packets of a call.
type uplink struct {
	send     func(*rtp.Packet) error
	resample *audio.Resampler
	encoder  *opus.Encoder
	sequence rtp.Sequencer
	detector audio.Detector
	quiet    int       // frames since the last sound
	pending  []int16   // samples of a frame that is not complete
	lead     [][]int16 // the newest frames of a silence that does not go out
	now      uint32    // RTP time of the next frame
	packet   rtp.Packet
	encoded  []byte
}

func newUplink(send func(*rtp.Packet) error) (*uplink, error) {
	encoder, err := opus.NewEncoder(opus.WithSampleRate(opusRate), opus.WithChannels(1), opus.WithBitrate(uplinkBitrate), opus.WithApplication(opus.ApplicationVoIP))
	return &uplink{
		send: send, encoder: encoder, resample: audio.NewResampler(audio.LinkRate, opusRate),
		sequence: rtp.NewRandomSequencer(), quiet: quietAfter - learning, encoded: make([]byte, 1500),
		packet: rtp.Packet{Header: rtp.Header{Version: 2, Marker: true}},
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
	if speech, silence := u.detector.Speech(pcm, opusRate); speech && silence == 0 {
		u.quiet = 0
	} else {
		u.quiet++
	}
	if u.quiet >= quietAfter {
		if u.quiet == quietAfter {
			u.detector.Reset()
		}
		if len(u.lead) == leadIn {
			u.lead = slices.Delete(u.lead, 0, 1)
		}
		u.lead = append(u.lead, slices.Clone(pcm))
		err := u.flush()
		u.packet.Marker = true // the next packet follows a gap
		return err
	}
	for i, frame := range u.lead {
		if err := u.add(frame, at-uint32(len(u.lead)-i)*uplinkFrame); err != nil {
			return err
		}
	}
	u.lead = nil
	return u.add(pcm, at)
}

// add puts one frame into the open packet. The frames of one packet have the
// same size and settings (RFC 6716 section 3.2.5, constant bitrate).
func (u *uplink) add(pcm []int16, at uint32) error {
	n, err := u.encoder.Encode(audio.Bytes(pcm), u.encoded)
	if err != nil {
		return fmt.Errorf("could not encode the voice call audio: %w", err)
	}
	settings, frame := u.encoded[0]|3, u.encoded[1:n]
	if data := u.packet.Payload; len(data) > 0 && (data[0] != settings || (len(data)-2) != int(data[1])*len(frame)) {
		if err := u.flush(); err != nil {
			return err
		}
	}
	if len(u.packet.Payload) == 0 {
		u.packet.Timestamp = at
		u.packet.Payload = append(make([]byte, 0, 2+packetFrames*len(frame)), settings, 0)
	}
	u.packet.Payload = append(u.packet.Payload, frame...)
	if u.packet.Payload[1]++; u.packet.Payload[1] < packetFrames {
		return nil
	}
	return u.flush()
}

// flush sends the open packet.
func (u *uplink) flush() error {
	if len(u.packet.Payload) == 0 {
		return nil
	}
	packet := u.packet
	packet.SequenceNumber = u.sequence.NextSequenceNumber()
	u.packet.Marker, u.packet.Payload = false, nil
	if err := u.send(&packet); err != nil {
		return fmt.Errorf("the voice call stopped: %w", err)
	}
	return nil
}
