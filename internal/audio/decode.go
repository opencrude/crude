package audio

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"crude/internal/mediapipe"

	"github.com/hajimehoshi/go-mp3"
	"github.com/pion/opus"
	"github.com/pion/opus/pkg/oggreader"
)

// MaxDecoded bounds the PCM one decode may produce: one hour at LinkRate.
const MaxDecoded = 3600 * LinkRate * 2

// Decode reads an audio file into a mono clip. WAVE, MP3 and Ogg Opus decode
// in process. Raw PCM needs its MIME type to name the rate, as speech
// services do ("audio/pcm;rate=24000", "audio/L16;rate=24000"). Any other
// container (FLAC, AAC, M4A, WebM, Ogg Vorbis) goes through FFmpeg when it is
// installed on this computer.
func Decode(ctx context.Context, data []byte, mime string) (Clip, error) {
	mime = strings.ToLower(strings.TrimSpace(mime))
	switch {
	case IsWAV(data):
		return DecodeWAV(data)
	case strings.HasPrefix(mime, "audio/pcm") || strings.HasPrefix(mime, "audio/l16"):
		rate := mimeRate(mime)
		if rate == 0 {
			return Clip{}, fmt.Errorf("%w: raw PCM without a sample rate", ErrFormat)
		}
		samples := Samples(data)
		if strings.HasPrefix(mime, "audio/l16") {
			// RFC 2586 L16 is big-endian network byte order.
			for i := range samples {
				samples[i] = int16(uint16(samples[i])<<8 | uint16(samples[i])>>8)
			}
		}
		return Clip{Samples: samples, Rate: rate}, nil
	case isOgg(data):
		if clip, err := decodeOggOpus(data); err == nil {
			return clip, nil
		}
	case isMP3(data) || mime == "audio/mpeg" || mime == "audio/mp3":
		if clip, err := decodeMP3(data); err == nil {
			return clip, nil
		}
	}
	return decodeExternal(ctx, data)
}

func mimeRate(mime string) int {
	for part := range strings.SplitSeq(mime, ";") {
		key, value, ok := strings.Cut(strings.TrimSpace(part), "=")
		if ok && strings.TrimSpace(key) == "rate" {
			n := 0
			for _, r := range strings.TrimSpace(value) {
				if r < '0' || r > '9' {
					return 0
				}
				n = n*10 + int(r-'0')
				if n > 768000 {
					return 0
				}
			}
			return n
		}
	}
	return 0
}

func isOgg(data []byte) bool { return len(data) >= 4 && string(data[:4]) == "OggS" }

func isMP3(data []byte) bool {
	if len(data) >= 3 && string(data[:3]) == "ID3" {
		return true
	}
	return len(data) >= 2 && data[0] == 0xFF && data[1]&0xE0 == 0xE0
}

func decodeMP3(data []byte) (Clip, error) {
	d, err := mp3.NewDecoder(bytes.NewReader(data))
	if err != nil {
		return Clip{}, err
	}
	// go-mp3 always produces 16-bit stereo.
	raw, err := io.ReadAll(io.LimitReader(d, 2*MaxDecoded+1))
	if len(raw) > 2*MaxDecoded {
		return Clip{}, errors.New("audio: the recording is too large to decode at once. Split it into shorter recordings")
	}
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		return Clip{}, err
	}
	return Clip{Samples: Downmix(Samples(raw), 2), Rate: d.SampleRate()}, nil
}

// opusRate is the rate Opus decodes at natively; any other output rate is a
// resample inside the decoder.
const opusRate = 48000

func decodeOggOpus(data []byte) (Clip, error) {
	reader, header, err := oggreader.NewWith(bytes.NewReader(data))
	if err != nil {
		return Clip{}, err
	}
	channels := max(1, int(header.Channels))
	if channels > 2 {
		return Clip{}, fmt.Errorf("%w: Ogg Opus with %d channels", ErrFormat, channels)
	}
	decoder, err := opus.NewDecoderWithOutput(opusRate, channels)
	if err != nil {
		return Clip{}, err
	}
	frame := make([]int16, 120*opusRate/1000*channels) // the longest Opus packet
	var samples []int16
	skip := int(header.PreSkip)
	for {
		packet, _, err := reader.ParseNextPacket()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return Clip{}, err
		}
		if len(packet) == 0 || bytes.HasPrefix(packet, []byte("OpusTags")) || bytes.HasPrefix(packet, []byte("OpusHead")) {
			continue
		}
		n, err := decoder.DecodeToInt16(packet, frame)
		if err != nil {
			return Clip{}, err
		}
		mono := Downmix(frame[:n*channels], channels)
		if skip > 0 {
			drop := min(skip, len(mono))
			mono, skip = mono[drop:], skip-drop
		}
		samples = append(samples, mono...)
		if 2*len(samples) > MaxDecoded*2 {
			return Clip{}, errors.New("audio: recording is too long")
		}
	}
	return Clip{Samples: samples, Rate: opusRate}, nil
}

// externalLimit bounds the bytes FFmpeg may write: one hour of mono PCM.
const externalLimit = MaxDecoded

// demuxer names the FFmpeg demuxer for a recognized container signature.
// mediapipe never lets FFmpeg guess, so an unknown file is refused here.
func demuxer(data []byte) string {
	switch {
	case len(data) >= 4 && string(data[:4]) == "fLaC":
		return "flac"
	case isOgg(data):
		return "ogg"
	case len(data) >= 4 && string(data[:4]) == "\x1aE\xdf\xa3":
		return "matroska"
	case len(data) >= 12 && string(data[4:8]) == "ftyp":
		return "mov"
	case len(data) >= 2 && data[0] == 0xFF && data[1]&0xF6 == 0xF0:
		return "aac"
	case isMP3(data):
		return "mp3"
	case len(data) >= 12 && string(data[:4]) == "FORM" && (string(data[8:12]) == "AIFF" || string(data[8:12]) == "AIFC"):
		return "aiff"
	}
	return ""
}

func decodeExternal(ctx context.Context, data []byte) (Clip, error) {
	format := demuxer(data)
	if format == "" {
		return Clip{}, ErrFormat
	}
	// The decoded output is fixed so the rest of Crude never depends on
	// FFmpeg's defaults.
	pcm, err := mediapipe.Run(ctx, false, format, data, externalLimit,
		"-vn", "-ac", "1", "-ar", fmt.Sprint(LinkRate), "-f", "s16le", "pipe:1")
	if err != nil {
		return Clip{}, fmt.Errorf("%w (%v)", ErrFormat, err)
	}
	return Clip{Samples: Samples(pcm), Rate: LinkRate}, nil
}
