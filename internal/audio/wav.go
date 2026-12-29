package audio

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"slices"
	"time"
)

// Clip is decoded mono 16-bit PCM at Rate.
type Clip struct {
	Samples []int16
	Rate    int
}

// Duration is the clip's playing time.
func (c Clip) Duration() float64 { return float64(len(c.Samples)) / float64(max(1, c.Rate)) }

// Voiced is the time of the clip in which somebody speaks.
func (c Clip) Voiced() time.Duration {
	var detector Detector
	var voiced time.Duration
	for frame := range slices.Chunk(c.Samples, max(1, SamplesIn(20*time.Millisecond, c.Rate))) {
		if speech, quiet := detector.Speech(frame, c.Rate); speech && quiet == 0 {
			voiced += Duration(len(frame), c.Rate)
		}
	}
	return voiced
}

// At returns the clip converted to rate.
func (c Clip) At(rate int) Clip {
	if c.Rate == rate {
		return c
	}
	return Clip{Samples: Resample(c.Samples, c.Rate, rate), Rate: rate}
}

// WAV encodes mono 16-bit PCM as a RIFF WAVE file.
func WAV(samples []int16, rate int) []byte {
	data := 2 * len(samples)
	out := make([]byte, 0, 44+data)
	out = append(out, "RIFF"...)
	out = binary.LittleEndian.AppendUint32(out, uint32(36+data))
	out = append(out, "WAVEfmt "...)
	out = binary.LittleEndian.AppendUint32(out, 16)
	out = binary.LittleEndian.AppendUint16(out, 1) // PCM
	out = binary.LittleEndian.AppendUint16(out, 1) // mono
	out = binary.LittleEndian.AppendUint32(out, uint32(rate))
	out = binary.LittleEndian.AppendUint32(out, uint32(rate*2))
	out = binary.LittleEndian.AppendUint16(out, 2)
	out = binary.LittleEndian.AppendUint16(out, 16)
	out = append(out, "data"...)
	out = binary.LittleEndian.AppendUint32(out, uint32(data))
	return AppendBytes(out, samples)
}

// ErrFormat reports bytes that are not a container this package decodes.
var ErrFormat = errors.New("audio: unsupported format")

// IsWAV reports whether data starts like a RIFF WAVE file.
func IsWAV(data []byte) bool {
	return len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WAVE"
}

// DecodeWAV reads integer PCM (8, 16, 24 or 32 bits) and IEEE float WAVE
// files, including WAVE_FORMAT_EXTENSIBLE, and mixes channels to mono. A
// streamed WAVE header with an unknown (zero or maximal) data length reads to
// the end of the input.
func DecodeWAV(data []byte) (Clip, error) {
	if !IsWAV(data) {
		return Clip{}, ErrFormat
	}
	var (
		format, channels, bits uint16
		rate                   uint32
		haveFormat             bool
	)
	pos := 12
	for pos+8 <= len(data) {
		id := string(data[pos : pos+4])
		size := int(binary.LittleEndian.Uint32(data[pos+4:]))
		body := pos + 8
		end := body + size
		if size < 0 || end > len(data) || size == math.MaxUint32 || (id == "data" && size == 0) {
			end = len(data)
		}
		switch id {
		case "fmt ":
			if end-body < 16 {
				return Clip{}, fmt.Errorf("audio: short WAVE format chunk")
			}
			format = binary.LittleEndian.Uint16(data[body:])
			channels = binary.LittleEndian.Uint16(data[body+2:])
			rate = binary.LittleEndian.Uint32(data[body+4:])
			bits = binary.LittleEndian.Uint16(data[body+14:])
			if format == 0xFFFE && end-body >= 26 {
				format = binary.LittleEndian.Uint16(data[body+24:])
			}
			haveFormat = true
		case "data":
			if !haveFormat {
				return Clip{}, fmt.Errorf("audio: WAVE data before its format")
			}
			samples, err := wavSamples(data[body:end], format, bits, int(channels))
			if err != nil {
				return Clip{}, err
			}
			return Clip{Samples: samples, Rate: int(rate)}, nil
		}
		pos = end + end&1 // chunks are word aligned
	}
	return Clip{}, fmt.Errorf("audio: WAVE file has no data")
}

func wavSamples(body []byte, format, bits uint16, channels int) ([]int16, error) {
	if channels < 1 || channels > 32 {
		return nil, fmt.Errorf("audio: WAVE file has %d channels", channels)
	}
	var mixed []int16
	switch {
	case format == 1 && bits == 16:
		mixed = Samples(body)
	case format == 1 && bits == 8:
		mixed = make([]int16, len(body))
		for i, b := range body {
			mixed[i] = int16(int(b)-128) << 8
		}
	case format == 1 && bits == 24:
		mixed = make([]int16, len(body)/3)
		for i := range mixed {
			mixed[i] = int16(uint16(body[3*i+1]) | uint16(body[3*i+2])<<8)
		}
	case format == 1 && bits == 32:
		mixed = make([]int16, len(body)/4)
		for i := range mixed {
			mixed[i] = int16(binary.LittleEndian.Uint32(body[4*i:]) >> 16)
		}
	case format == 3 && bits == 32:
		mixed = Float32LE(body)
	case format == 3 && bits == 64:
		mixed = make([]int16, len(body)/8)
		for i := range mixed {
			mixed[i] = clamp16(math.Float64frombits(binary.LittleEndian.Uint64(body[8*i:])) * 32767)
		}
	default:
		return nil, fmt.Errorf("%w: WAVE encoding %d with %d bits", ErrFormat, format, bits)
	}
	return Downmix(mixed[:len(mixed)/channels*channels], channels), nil
}
