package audio

import (
	"context"
	"math"
	"testing"
	"time"
)

func tone(freq float64, rate int, d time.Duration, amplitude float64) []int16 {
	n := SamplesIn(d, rate)
	out := make([]int16, n)
	for i := range out {
		out[i] = int16(amplitude * 32767 * math.Sin(2*math.Pi*freq*float64(i)/float64(rate)))
	}
	return out
}

// goertzel measures the power of one frequency, so a resampled tone can be
// checked for its pitch and for aliasing.
func goertzel(samples []int16, freq float64, rate int) float64 {
	k := 2 * math.Cos(2*math.Pi*freq/float64(rate))
	var s1, s2 float64
	for _, x := range samples {
		s0 := float64(x)/32768 + k*s1 - s2
		s2, s1 = s1, s0
	}
	return (s1*s1 + s2*s2 - k*s1*s2) / float64(len(samples)*len(samples))
}

func TestResamplerKeepsPitchLengthAndLevel(t *testing.T) {
	for _, c := range []struct{ from, to int }{{48000, 24000}, {16000, 24000}, {44100, 24000}, {24000, 16000}, {22050, 24000}, {24000, 48000}} {
		in := tone(1000, c.from, time.Second, 0.5)
		// Feed in uneven blocks, as devices and networks do.
		r := NewResampler(c.from, c.to)
		var out []int16
		for start := 0; start < len(in); start += 317 {
			out = append(out, r.Process(in[start:min(len(in), start+317)])...)
		}
		out = append(out, r.Flush()...)
		if want := c.to; abs(len(out)-want) > 2 {
			t.Fatalf("%d→%d: %d samples, want about %d", c.from, c.to, len(out), want)
		}
		body := out[len(out)/4 : 3*len(out)/4]
		if level := Level(body); math.Abs(level-Level(in[len(in)/4:3*len(in)/4])) > 0.3 {
			t.Fatalf("%d→%d: level %.2f dB changed", c.from, c.to, level)
		}
		if goertzel(body, 1000, c.to) < 100*goertzel(body, 1300, c.to) {
			t.Fatalf("%d→%d: the tone moved", c.from, c.to)
		}
	}
}

func TestResamplerRemovesAliasesWhenTheRateFalls(t *testing.T) {
	// 18 kHz is above the 12 kHz limit of 24 kHz output; it must not fold to 6 kHz.
	in := tone(18000, 48000, time.Second, 0.5)
	out := Resample(in, 48000, 24000)
	if level := Level(out[1000 : len(out)-1000]); level > -60 {
		t.Fatalf("alias level %.1f dBFS, want below -60", level)
	}
}

func TestWAVRoundTripAndFormats(t *testing.T) {
	in := tone(440, 24000, 100*time.Millisecond, 0.3)
	clip, err := DecodeWAV(WAV(in, 24000))
	if err != nil || clip.Rate != 24000 || len(clip.Samples) != len(in) || clip.Samples[17] != in[17] {
		t.Fatalf("round trip: %v rate=%d n=%d", err, clip.Rate, len(clip.Samples))
	}
	// A streamed header with an unknown length reads to the end.
	streamed := WAV(in, 24000)
	streamed[40], streamed[41], streamed[42], streamed[43] = 0xFF, 0xFF, 0xFF, 0xFF
	if clip, err := DecodeWAV(streamed); err != nil || len(clip.Samples) != len(in) {
		t.Fatalf("streamed header: %v n=%d", err, len(clip.Samples))
	}
	if _, err := Decode(context.Background(), []byte("not audio"), ""); err == nil {
		t.Fatal("unknown bytes decoded")
	}
	raw := Bytes(in)
	if clip, err := Decode(context.Background(), raw, "audio/pcm;rate=24000"); err != nil || clip.Rate != 24000 || clip.Samples[5] != in[5] {
		t.Fatalf("raw PCM: %v", err)
	}
	if _, err := Decode(context.Background(), raw, "audio/pcm"); err == nil {
		t.Fatal("raw PCM without a rate decoded")
	}
}

func TestSegmenterFindsTurnsInNoise(t *testing.T) {
	rate := LinkRate
	frame := FrameSamples
	noise := func(d time.Duration) []int16 {
		n := SamplesIn(d, rate)
		out := make([]int16, n)
		seed := uint32(7)
		for i := range out {
			seed = seed*1664525 + 1013904223
			out[i] = int16(int32(seed>>16)%200 - 100) // about -50 dBFS of hiss
		}
		return out
	}
	var stream []int16
	stream = append(stream, noise(time.Second)...)
	speech := tone(220, rate, 800*time.Millisecond, 0.2)
	for i, v := range noise(800 * time.Millisecond) {
		speech[i] += v
	}
	stream = append(stream, speech...)
	stream = append(stream, noise(time.Second)...)
	stream = append(stream, tone(220, rate, 60*time.Millisecond, 0.2)...) // a click
	stream = append(stream, noise(time.Second)...)

	s := NewSegmenter(rate, Turns{})
	var started, ended int
	var audio []int16
	for start := 0; start+frame <= len(stream); start += frame {
		seg := s.Push(stream[start : start+frame])
		if seg.Started {
			started++
		}
		if seg.Ended && !seg.Dropped {
			ended++
			audio = seg.Audio
		}
	}
	if started != 2 || ended != 1 {
		t.Fatalf("started %d, ended %d: want two starts and one kept turn", started, ended)
	}
	got := Duration(len(audio), rate)
	if got < 900*time.Millisecond || got > 1700*time.Millisecond {
		t.Fatalf("turn is %v, want the speech plus lead-in and the closing silence", got)
	}
}

func TestLevel(t *testing.T) {
	if Level(nil) != -96 || Level(make([]int16, 100)) != -96 {
		t.Fatal("silence is not -96 dBFS")
	}
	if l := Level(tone(1000, 24000, time.Second, 1)); math.Abs(l+3.01) > 0.1 {
		t.Fatalf("full-scale sine is %.2f dBFS, want -3", l)
	}
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// A recording of a spoken turn travels in Ogg Opus: far smaller, and still the
// same sound at the same time.
func TestOggOpusKeepsTheSoundAndSavesTheSize(t *testing.T) {
	const rate = 16000
	in := append(tone(400, rate, time.Second, 0.3), make([]int16, rate/2)...)
	in = append(in, tone(900, rate, 1500*time.Millisecond, 0.3)...)
	data, err := OggOpus(Clip{Samples: in, Rate: rate})
	if err != nil {
		t.Fatal(err)
	}
	if limit := len(in) * 2 / 5; len(data) > limit {
		t.Errorf("%d bytes for %d bytes of sound, want at most %d", len(data), len(in)*2, limit)
	}
	out, err := Decode(t.Context(), data, "")
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(out.Duration()-3) > 0.05 {
		t.Errorf("%.2f seconds, want 3", out.Duration())
	}
	part := func(from, to float64) []int16 {
		return out.Samples[int(from*float64(out.Rate)):int(to*float64(out.Rate))]
	}
	for _, c := range []struct{ from, to, right, wrong float64 }{{0.1, 0.9, 400, 900}, {1.7, 2.8, 900, 400}} {
		if body := part(c.from, c.to); math.Abs(Level(body)-Level(tone(c.right, rate, time.Second, 0.3))) > 1.5 || goertzel(body, c.right, out.Rate) < 100*goertzel(body, c.wrong, out.Rate) {
			t.Errorf("from %.1f to %.1f seconds: the sound of %.0f Hz changed", c.from, c.to, c.right)
		}
	}
	if level := Level(part(1.1, 1.4)); level > -50 {
		t.Errorf("the pause has a level of %.0f dB", level)
	}
}

// The encoder looks ahead. A word that ends with the recording keeps its end.
func TestOggOpusKeepsTheLastSound(t *testing.T) {
	const rate = 16000
	last := tone(1000, rate, 2*time.Millisecond, 0.5)
	data, err := OggOpus(Clip{Samples: append(make([]int16, rate-len(last)), last...), Rate: rate})
	if err != nil {
		t.Fatal(err)
	}
	out, err := Decode(t.Context(), data, "")
	if err != nil {
		t.Fatal(err)
	}
	if level := Level(out.Samples[len(out.Samples)-out.Rate/20:]); level < -35 {
		t.Errorf("the last sound has a level of %.0f dB", level)
	}
}
