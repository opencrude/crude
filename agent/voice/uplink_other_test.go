//go:build !js

package voice

import (
	"math"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/pion/opus"
	"github.com/pion/rtp"

	"crude/internal/audio"
)

// room is the noise of a room, and talk is a voice in it: syllables of a
// quarter of a second with short dips between them.
func room(length time.Duration, dBFS float64) []int16 {
	pcm := make([]int16, audio.SamplesIn(length, audio.LinkRate))
	noise, peak := rand.New(rand.NewPCG(1, 2)), 32768*math.Pow(10, dBFS/20)
	for i := range pcm {
		pcm[i] = int16(noise.NormFloat64() * peak)
	}
	return pcm
}

func talk(length time.Duration, dBFS, loud float64) []int16 {
	pcm := room(length, dBFS)
	for i := range pcm {
		at := float64(i) / audio.LinkRate
		pcm[i] += int16(loud * math.Abs(math.Sin(4*math.Pi*at)) * math.Sin(2*math.Pi*180*at))
	}
	return pcm
}

// The upload of a slow network has no room for silence, and the service must
// still hear every word at its time.
func TestUplinkSendsWordsAndNoSilence(t *testing.T) {
	for name, c := range map[string]struct{ noise, loud float64 }{
		"a muted room": {-200, 4000}, "a quiet room": {-65, 4000}, "a room with a fan": {-48, 4000},
		// The voice is 5 to 9 dB above the noise, or below the level of a spoken turn.
		"a soft voice beside a fan": {-55, 200}, "a voice far away": {-75, 60},
	} {
		t.Run(name, func(t *testing.T) {
			const second = time.Second
			parts := []struct {
				spoken bool
				length time.Duration
			}{{false, 5 * second}, {true, 2 * second}, {false, 6 * second}, {true, second / 2}, {false, 6 * second}}
			decoder, err := opus.NewDecoderWithOutput(audio.LinkRate, 1)
			if err != nil {
				t.Fatal(err)
			}
			var original []int16
			for _, p := range parts {
				if p.spoken {
					original = append(original, talk(p.length, c.noise, c.loud)...)
				} else {
					original = append(original, room(p.length, c.noise)...)
				}
			}
			heard, sent := make([]int16, len(original)+audio.LinkRate), make([]bool, len(original)+audio.LinkRate)
			packets, bytes, next, sequence := 0, 0, uint32(0), uint16(0)
			up, err := newUplink(func(p *rtp.Packet) error {
				if packets > 0 && p.SequenceNumber != sequence+1 {
					t.Errorf("packet %d follows %d: the service sees a loss", p.SequenceNumber, sequence)
				}
				if gap := packets == 0 || p.Timestamp != next; gap != p.Marker || p.Timestamp < next {
					t.Errorf("packet at %d after %d has the marker %t", p.Timestamp, next, p.Marker)
				}
				pcm := make([]int16, audio.LinkRate*120/1000)
				n, err := decoder.DecodeToInt16(p.Payload, pcm)
				if err != nil || n != audio.FrameSamples {
					t.Fatalf("a packet of %d samples: %v. The live service understands only packets of one 20 ms frame", n, err)
				}
				at := int(p.Timestamp) * audio.LinkRate / opusRate
				copy(heard[at:], pcm[:n])
				for i := range n {
					sent[at+i] = true
				}
				packets, sequence, next = packets+1, p.SequenceNumber, p.Timestamp+uint32(n*opusRate/audio.LinkRate)
				bytes += len(p.Payload)
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			for i := 0; i < len(original); i += audio.FrameSamples {
				if err := up.push(original[i : i+audio.FrameSamples]); err != nil {
					t.Fatal(err)
				}
			}
			at := 0
			for i, p := range parts {
				end := at + audio.SamplesIn(p.length, audio.LinkRate)
				if p.spoken {
					for _, was := range sent[at-audio.SamplesIn(100*time.Millisecond, audio.LinkRate) : end+audio.SamplesIn(second*9/10, audio.LinkRate)] {
						if !was {
							t.Fatalf("part %d: words or the silence after them did not go out", i)
						}
					}
					if was, is := audio.Level(original[at:end]), audio.Level(heard[at:end]); math.Abs(was-is) > 2 {
						t.Errorf("part %d: the service hears %.0f dBFS, the microphone %.0f", i, is, was)
					}
				} else {
					from := at + audio.SamplesIn(second*13/10, audio.LinkRate)
					if i == 0 {
						from = audio.SamplesIn(second*7/2, audio.LinkRate) // the detector learns the room
					}
					for _, was := range sent[from : end-audio.SamplesIn(second/2, audio.LinkRate)] {
						if was {
							t.Fatalf("part %d: silence went out", i)
						}
					}
				}
				at = end
			}
			if rate := float64(bytes*8) / audio.Duration(len(original), audio.LinkRate).Seconds(); rate > uplinkBitrate/2 {
				t.Errorf("%.0f bit/s for a call that is mostly silent", rate)
			}
		})
	}
}
