package tools

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"

	"crude/agent/provider"
	"crude/internal/mediapipe"
)

// Keep only a few immutable projections on this role's policy. A proxy
// fallback can otherwise start a decoder on every subsequent tool round.
type previewCache struct {
	mu      sync.Mutex
	entries map[[32]byte]previewSample
}

type previewSample struct {
	summary string
	images  []provider.ContentPart
}

// ReplayPreview samples retained input, never a path. Policy changes install
// a new MediaReadPolicy; failures and cancelled samples are never cached.
func (p *MediaReadPolicy) ReplayPreview(ctx context.Context, mime string, data []byte) (string, []provider.ContentPart, error) {
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	if p == nil || provider.MediaMIME(data) != mime {
		return "", nil, errors.New("media input is unavailable")
	}
	key := sha256.Sum256(data)
	p.replay.mu.Lock()
	cached, ok := p.replay.entries[key]
	p.replay.mu.Unlock()
	if ok {
		return cached.summary, cached.images, nil
	}
	text, parts, err := p.Preview(ctx, mime, data, 0)
	if err == nil {
		p.replay.mu.Lock()
		if p.replay.entries == nil {
			p.replay.entries = make(map[[32]byte]previewSample)
		}
		if len(p.replay.entries) < 4 {
			p.replay.entries[key] = previewSample{text, parts}
		}
		p.replay.mu.Unlock()
	}
	return text, parts, err
}

const (
	previewWidth  = 480
	previewHeight = 270
	frameBytes    = previewWidth * previewHeight * 3
	previewFrames = 12
	previewRate   = 16000
	scanFPS       = 50
	scanBytes     = 96 * 54 * 3
)

// Preview makes a labeled, bounded local sample, not a native attachment.
// Only approved image transports get pixels. Text routes get measurements.
func (p *MediaReadPolicy) Preview(ctx context.Context, mime string, data []byte, start int) (string, []provider.ContentPart, error) {
	if p == nil || len(data) == 0 || int64(len(data)) > provider.MaxImageFileSizeFor(p.Model) || provider.MediaMIME(data) != mime {
		return "", nil, errors.New("media type, size or content is invalid")
	}
	if start < 0 || start > 86400000 {
		return "", nil, errors.New("start_ms must be between 0 and 86400000")
	}
	// Force one demuxer. No playlist parsing, file names, URLs or shell input.
	format := mediaDemuxer(mime)
	if format == "" {
		return "", nil, fmt.Errorf("no preview for %q", mime)
	}
	video := strings.HasPrefix(mime, "video/")
	var summary string
	var img *image.RGBA
	var err error
	pictures := p.Admits(provider.ModalityImage, "image/png") == nil
	if video {
		summary, img, err = videoPreview(ctx, format, data, start, pictures)
	} else {
		var raw []byte
		raw, err = samplePCM(ctx, format, data, float64(start)/1000, 6)
		if err == nil {
			summary, img = wavePreview(raw, pictures)
		}
	}
	if err != nil {
		return "", nil, err
	}
	summary = fmt.Sprintf("%s preview from %d ms. %s", mime, start, summary)
	var parts []provider.ContentPart
	if video {
		// A gateway can support audio without implementing video reads.
		// A missing or undecodable soundtrack must not discard usable frames.
		if p.enabled(provider.ModalityVideo) && p.Admits(provider.ModalityAudio, "audio/wav") == nil {
			pcm, err := samplePCM(ctx, format, data, float64(start)/1000, 6)
			if ctx.Err() != nil {
				return "", nil, ctx.Err()
			}
			if err == nil && len(pcm) >= 400 {
				if sound, err := p.AdmitBytes(ctx, "soundtrack.wav", "audio/wav", pcmWave(pcm)); err == nil {
					parts = append(parts, sound)
				}
			}
		}
		if len(parts) == 0 {
			summary += " Audio not sampled."
		}
	}
	if img == nil {
		return summary, parts, nil
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, img); err != nil {
		return "", nil, err
	}
	part, err := p.AdmitBytes(ctx, "preview.png", "image/png", encoded.Bytes())
	if err != nil {
		return "", nil, err
	}
	return summary, append([]provider.ContentPart{part}, parts...), nil
}

func mediaDemuxer(mime string) string {
	return map[string]string{"video/mp4": "mov", "video/quicktime": "mov", "audio/webm": "matroska", "video/webm": "matroska", "video/x-matroska": "matroska", "video/x-msvideo": "avi", "audio/mp4": "mov", "audio/wav": "wav", "audio/flac": "flac", "audio/mpeg": "mp3", "audio/ogg": "ogg", "audio/aac": "aac"}[mime]
}

// Scan small frames at 20 ms intervals, then decode only representative
// thumbnails at display resolution. The six-second scan needs less memory
// than a single 12-frame contact sheet, regardless of source resolution.
func videoPreview(ctx context.Context, format string, data []byte, start int, pictures bool) (string, *image.RGBA, error) {
	grid := videoSampleGrid(float64(start)/1000, scanFPS)
	decode := func(filter string, size, count int) ([]byte, error) {
		raw, err := mediapipe.Run(ctx, false, format, data, size*count, "-map", "0:v:0", "-an", "-vf", grid+filter,
			"-frames:v", strconv.Itoa(count), "-pix_fmt", "rgb24", "-threads", "1", "-f", "rawvideo", "pipe:1")
		if err == nil && len(raw)%size != 0 {
			err = errors.New("incomplete video frame")
		}
		return raw, err
	}
	scan, err := decode(",scale=96:54", scanBytes, 6*scanFPS)
	if err != nil {
		return "", nil, err
	}
	at := func(index int) []byte { return scan[index*scanBytes : (index+1)*scanBytes] }
	stamp := func(index int) string { return fmt.Sprintf("%d ms", start+index*1000/scanFPS) }
	type change struct{ index, pixels int }
	var changes []change
	var times, selectFrames []string
	count := len(scan) / scanBytes
	// Pick the largest departure from each window's first frame. A short
	// flash and return inside the window must not look like a static screen.
	for first := 0; first < count; first += scanFPS / 2 {
		best := change{index: first}
		for i := first; i < min(first+scanFPS/2, count); i++ {
			if i > 0 {
				if n := changedPixels(at(i-1), at(i)); n != 0 {
					changes = append(changes, change{i, n})
				}
			}
			if n := changedPixels(at(first), at(i)); n > best.pixels {
				best = change{i, n}
			}
		}
		times = append(times, stamp(best.index))
		selectFrames = append(selectFrames, fmt.Sprintf("eq(n,%d)", best.index))
	}
	note := fmt.Sprintf("Motion scan: %d samples at %d ms intervals.", count, 1000/scanFPS)
	if len(changes) != 0 {
		slices.SortStableFunc(changes, func(a, b change) int { return b.pixels - a.pixels })
		changes = changes[:min(len(changes), previewFrames)]
		slices.SortFunc(changes, func(a, b change) int { return a.index - b.index })
		var peaks []string
		for _, c := range changes {
			peaks = append(peaks, fmt.Sprintf("%s (%.2f%%)", stamp(c.index), float64(c.pixels)*300/scanBytes))
		}
		note += " Largest changes between samples: " + strings.Join(peaks, ", ") + "."
	}
	if !pictures {
		return note, nil, nil
	}
	filter := fmt.Sprintf(",select='%s',setpts=N,scale=%d:%d:force_original_aspect_ratio=decrease,pad=%d:%d:(ow-iw)/2:(oh-ih)/2", strings.Join(selectFrames, "+"), previewWidth, previewHeight, previewWidth, previewHeight)
	raw, err := decode(filter, frameBytes, len(times))
	if err != nil {
		return "", nil, err
	}
	if len(raw) != len(times)*frameBytes {
		return "", nil, errors.New("incomplete video preview")
	}
	cols := min(3, len(times))
	sheet := image.NewRGBA(image.Rect(0, 0, cols*previewWidth, ((len(times)+cols-1)/cols)*previewHeight))
	for i := range times {
		frame := raw[i*frameBytes : (i+1)*frameBytes]
		for n := 0; n < frameBytes; n += 3 {
			sheet.SetRGBA((i%cols)*previewWidth+n/3%previewWidth, (i/cols)*previewHeight+n/3/previewWidth, color.RGBA{frame[n], frame[n+1], frame[n+2], 255})
		}
	}
	return fmt.Sprintf("%s %d video samples in row order: %s.", note, len(times), strings.Join(times, ", ")), sheet, nil
}

func changedPixels(a, b []byte) int {
	changed := 0
	for i := 0; i < len(a); i += 3 {
		for j := i; j < i+3; j++ {
			if max(a[j], b[j])-min(a[j], b[j]) > 12 {
				changed++
				break
			}
		}
	}
	return changed
}

func wavePreview(raw []byte, pictures bool) (string, *image.RGBA) {
	const width, height = 960, 180
	var img *image.RGBA
	if pictures {
		img = image.NewRGBA(image.Rect(0, 0, width, height))
	}
	var levels []string
	n := len(raw) / 2
	var sum float64
	for i := range n {
		sample := float64(int16(binary.LittleEndian.Uint16(raw[i*2:]))) / 32768
		sum += sample * sample
		if (i+1)%previewRate == 0 || i+1 == n {
			levels = append(levels, fmt.Sprintf("%.1f", 10*math.Log10(max(1e-10, sum/float64(i%previewRate+1)))))
			sum = 0
		}
		if img != nil {
			x := i * width / n
			amp := int(math.Abs(sample) * (height/2 - 1))
			for y := height/2 - amp; y <= height/2+amp; y++ {
				img.SetRGBA(x, y, color.RGBA{35, 130, 200, 255})
			}
		}
	}
	return fmt.Sprintf("%.3f s of mono audio. RMS per second (dBFS, floor -100): %s. Not a transcript.", float64(n)/previewRate, strings.Join(levels, ", ")), img
}
