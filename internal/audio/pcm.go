package audio

import (
	"encoding/binary"
	"math"
	"time"
)

// LinkRate is the sample rate of every PCM frame between a shell and its
// core. 24 kHz is the native rate of the realtime speech services Crude
// speaks, so the common path needs no resampling.
const LinkRate = 24000

// FrameDuration is the length of one link frame. 20 ms matches Opus, WebRTC
// and the realtime services' own buffering.
const FrameDuration = 20 * time.Millisecond

// FrameSamples is the number of samples in one link frame at LinkRate.
const FrameSamples = LinkRate * int(FrameDuration/time.Millisecond) / 1000

// Samples converts little-endian 16-bit PCM bytes to samples. An odd final
// byte is ignored.
func Samples(pcm []byte) []int16 {
	out := make([]int16, len(pcm)/2)
	for i := range out {
		out[i] = int16(binary.LittleEndian.Uint16(pcm[2*i:]))
	}
	return out
}

// Bytes converts samples to little-endian 16-bit PCM bytes.
func Bytes(samples []int16) []byte {
	return AppendBytes(make([]byte, 0, 2*len(samples)), samples)
}

// AppendBytes appends samples to dst as little-endian 16-bit PCM.
func AppendBytes(dst []byte, samples []int16) []byte {
	for _, s := range samples {
		dst = binary.LittleEndian.AppendUint16(dst, uint16(s))
	}
	return dst
}

// FromFloat converts samples in [-1, 1] to 16-bit PCM with saturation.
func FromFloat(in []float32) []int16 {
	out := make([]int16, len(in))
	for i, v := range in {
		out[i] = clamp16(float64(v) * 32767)
	}
	return out
}

// ToFloat converts 16-bit PCM to samples in [-1, 1).
func ToFloat(in []int16) []float32 {
	out := make([]float32, len(in))
	for i, v := range in {
		out[i] = float32(v) / 32768
	}
	return out
}

// Float32LE decodes little-endian IEEE 754 float samples, the PCM form some
// speech services return, to 16-bit PCM.
func Float32LE(pcm []byte) []int16 {
	out := make([]int16, len(pcm)/4)
	for i := range out {
		out[i] = clamp16(float64(math.Float32frombits(binary.LittleEndian.Uint32(pcm[4*i:]))) * 32767)
	}
	return out
}

// Downmix averages interleaved channels into one.
func Downmix(interleaved []int16, channels int) []int16 {
	if channels <= 1 {
		return interleaved
	}
	out := make([]int16, len(interleaved)/channels)
	for i := range out {
		sum := 0
		for c := range channels {
			sum += int(interleaved[i*channels+c])
		}
		out[i] = int16(sum / channels)
	}
	return out
}

// Duration is the playing time of n samples at rate.
func Duration(n, rate int) time.Duration {
	if rate <= 0 {
		return 0
	}
	return time.Duration(n) * time.Second / time.Duration(rate)
}

// SamplesIn is the number of samples that d holds at rate.
func SamplesIn(d time.Duration, rate int) int {
	return int(d * time.Duration(rate) / time.Second)
}

func clamp16(v float64) int16 {
	switch {
	case v >= 32767:
		return 32767
	case v <= -32768:
		return -32768
	case v >= 0:
		return int16(v + 0.5)
	default:
		return int16(v - 0.5)
	}
}

// AudibleLevel separates speaker output from silence on an open stream, in dBFS.
const AudibleLevel = -60.0

// Silence is the level of no sound, in dBFS.
const Silence = -96.0

// Level is the RMS level of samples in dBFS, from -96 (silence) to 0.
func Level(samples []int16) float64 {
	if len(samples) == 0 {
		return Silence
	}
	var sum float64
	for _, s := range samples {
		v := float64(s) / 32768
		sum += v * v
	}
	rms := math.Sqrt(sum / float64(len(samples)))
	if rms < 1.0/65536 {
		return Silence
	}
	return max(Silence, 20*math.Log10(rms))
}

// Cue is a short, soft sound that glides from one pitch to another, for an
// event that a person must notice without looking at the screen.
func Cue(from, to float64) []int16 {
	const length = LinkRate * 110 / 1000
	out := make([]int16, length)
	phase := 0.0
	for i := range out {
		at := float64(i) / length
		phase += 2 * math.Pi * (from + (to-from)*at) / LinkRate
		envelope := math.Sin(math.Pi * at) // no click at either end
		out[i] = int16(2600 * envelope * envelope * math.Sin(phase))
	}
	return out
}
