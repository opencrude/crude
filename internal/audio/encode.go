package audio

import (
	"bytes"
	"fmt"

	"github.com/pion/opus"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4/pkg/media/oggwriter"
)

// speechBitrate keeps speech clear for a person and for a model.
const speechBitrate = 24000

// OggOpus writes speech as an Ogg Opus file, about a tenth of the size of the
// same speech as a 16 kHz WAVE file.
func OggOpus(clip Clip) ([]byte, error) {
	encoder, err := opus.NewEncoder(opus.WithSampleRate(opusRate), opus.WithBitrate(speechBitrate), opus.WithApplication(opus.ApplicationVoIP), opus.WithVBR(true))
	if err != nil {
		return nil, err
	}
	var file bytes.Buffer
	w, err := oggwriter.NewWriter(&file, oggwriter.WithChannelCount(1))
	if err != nil {
		return nil, err
	}
	track, err := w.NewTrack(0)
	if err != nil {
		return nil, err
	}
	// A player skips the first 80 ms of the file, in which the decoder settles.
	// The encoder holds back a few milliseconds, so one frame more brings the
	// end of a word that was cut off.
	const skip, frame = 80 * opusRate / 1000, 20 * opusRate / 1000
	samples := append(append(make([]int16, skip), clip.At(opusRate).Samples...), make([]int16, frame)...)
	packet, next := make([]byte, 1500), make([]int16, frame)
	for i := 0; i < len(samples); i += frame {
		clear(next[copy(next, samples[i:]):])
		n, err := encoder.Encode(Bytes(next), packet)
		if err != nil {
			return nil, fmt.Errorf("could not encode the recording: %w", err)
		}
		if err := track.WriteRTP(&rtp.Packet{Timestamp: uint32(i), Payload: packet[:n]}); err != nil {
			return nil, err
		}
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return file.Bytes(), nil
}
