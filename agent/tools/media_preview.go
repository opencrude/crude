package tools

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"strings"

	"crude/agent/provider"
	"crude/internal/mediapipe"
)

const (
	previewWidth  = 480
	previewHeight = 270
	frameBytes    = previewWidth * previewHeight * 3
	previewFrames = 12
	previewRate   = 16000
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
	args := []string{"-t", "6"}
	video := strings.HasPrefix(mime, "video/")
	limit := previewRate * 6 * 2
	if video {
		limit = frameBytes * previewFrames
		args = append(args, "-map", "0:v:0", "-an", "-vf", fmt.Sprintf("trim=start=%.3f,setpts=PTS-STARTPTS,fps=2:round=up,scale=%d:%d:force_original_aspect_ratio=decrease,pad=%d:%d:(ow-iw)/2:(oh-ih)/2", float64(start)/1000, previewWidth, previewHeight, previewWidth, previewHeight), "-frames:v", "12", "-pix_fmt", "rgb24", "-threads", "1", "-f", "rawvideo", "pipe:1")
	} else {
		args = append(args, "-ss", fmt.Sprintf("%.3f", float64(start)/1000), "-map", "0:a:0", "-vn", "-ac", "1", "-ar", "16000", "-f", "s16le", "pipe:1")
	}
	raw, err := mediapipe.Run(ctx, false, format, data, limit, args...)
	if err != nil {
		return "", nil, err
	}
	var summary string
	var img *image.RGBA
	pictures := p.Admits(provider.ModalityImage, "image/png") == nil
	if video {
		if len(raw)%frameBytes != 0 {
			return "", nil, errors.New("incomplete video frame")
		}
		summary, img = framePreview(raw, pictures)
	} else {
		summary, img = wavePreview(raw, pictures)
	}
	summary = fmt.Sprintf("%s preview from %d ms. %s", mime, start, summary)
	if img == nil {
		return summary, nil, nil
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, img); err != nil {
		return "", nil, err
	}
	part, err := p.AdmitBytes("preview.png", "image/png", encoded.Bytes())
	if err != nil {
		return "", nil, err
	}
	return summary, []provider.ContentPart{part}, nil
}

func mediaDemuxer(mime string) string {
	return map[string]string{"video/mp4": "mov", "video/quicktime": "mov", "audio/webm": "matroska", "video/webm": "matroska", "video/x-matroska": "matroska", "video/x-msvideo": "avi", "audio/mp4": "mov", "audio/wav": "wav", "audio/flac": "flac", "audio/mpeg": "mp3", "audio/ogg": "ogg", "audio/aac": "aac"}[mime]
}

func framePreview(raw []byte, pictures bool) (string, *image.RGBA) {
	count := len(raw) / frameBytes
	var sheet *image.RGBA
	cols := min(3, count)
	if pictures {
		sheet = image.NewRGBA(image.Rect(0, 0, cols*previewWidth, ((count+cols-1)/cols)*previewHeight))
	}
	var changes []string
	for i := range count {
		frame := raw[i*frameBytes : (i+1)*frameBytes]
		changed := 0
		for n := 0; n < frameBytes; n += 3 {
			if i > 0 {
				prev := raw[(i-1)*frameBytes+n:]
				if max(frame[n], prev[0])-min(frame[n], prev[0]) > 12 || max(frame[n+1], prev[1])-min(frame[n+1], prev[1]) > 12 || max(frame[n+2], prev[2])-min(frame[n+2], prev[2]) > 12 {
					changed++
				}
			}
			if sheet != nil {
				sheet.SetRGBA((i%cols)*previewWidth+n/3%previewWidth, (i/cols)*previewHeight+n/3/previewWidth, color.RGBA{frame[n], frame[n+1], frame[n+2], 255})
			}
		}
		if i > 0 {
			changes = append(changes, fmt.Sprintf("%.2f%%", float64(changed)*300/frameBytes))
		}
	}
	note := fmt.Sprintf("%d video samples at 500 ms intervals. Audio not sampled.", count)
	if len(changes) != 0 {
		note += " Changed pixels between samples: " + strings.Join(changes, ", ") + "."
	}
	if pictures {
		note += " Frames are ordered left to right, then top to bottom."
	}
	return note, sheet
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
