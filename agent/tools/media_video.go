package tools

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"math"
	"slices"
	"strconv"
	"strings"

	"crude/agent/provider"
	"crude/internal/mediapipe"
)

type videoInfo struct {
	Duration float64 `json:"duration_seconds"`
	Width    int     `json:"width"`
	Height   int     `json:"height"`
	FPS      float64 `json:"source_fps"`
	Audio    bool    `json:"has_audio"`
}

// AllowsCodexVideo requires all inputs the hosted app can receive or return.
// The original can contain audio even when a read only asks for frames.
func (p *MediaReadPolicy) AllowsCodexVideo() bool {
	return p != nil && p.Standard == "codex" && p.enabled(provider.ModalityVideo) &&
		p.Admits(provider.ModalityImage, "image/png") == nil && p.Admits(provider.ModalityAudio, "audio/wav") == nil
}

// CanReadVideo checks whether the current policy permits local frame reads.
// Remote tool media is native-only, even if a different clip offers reads.
func (p *MediaReadPolicy) CanReadVideo(part provider.ContentPart) bool {
	return p != nil && part.Type == provider.ModalityVideo && part.Filename != "mcp-attachment" &&
		p.enabled(provider.ModalityVideo) && p.Admits(provider.ModalityImage, "image/png") == nil &&
		len(part.Data) > 0 && int64(len(part.Data)) <= provider.MaxImageFileSizeFor(p.Model) &&
		strings.HasPrefix(part.MimeType, "video/") && mediaDemuxer(part.MimeType) != "" && provider.MediaMIME(part.Data) == part.MimeType
}

// ReadVideo answers a native or negotiated request from the current input only.
// A video ID cannot open a path, fetch a URL or access archived messages.
func (p *MediaReadPolicy) ReadVideo(ctx context.Context, call provider.ToolCall, messages []provider.ChatMessage, delivery provider.VideoDelivery, approve func(provider.ContentPart) bool) (ToolResult, error) {
	var r provider.VideoRequest
	local := delivery.Handles(call)
	if p == nil || !local && (!call.IsVideoRead() || p.Standard != "openai-responses") || json.Unmarshal([]byte(call.Function.Arguments), &r) != nil || len(r.VideoID) != 64 {
		return ToolResult{}, errors.New("invalid video request")
	}
	if local && r.Action != "metadata" && r.Action != "read" {
		return ToolResult{}, errors.New("choose metadata or read for the video action")
	}
	for _, msg := range messages {
		if msg.Role != "user" && msg.Role != "tool" || msg.Content.IsText() {
			continue
		}
		for _, part := range msg.Content.Parts() {
			if part.Type != "video" || int64(len(part.Data)) > provider.MaxImageFileSizeFor(p.Model) || provider.VideoID(part.Data) != r.VideoID || provider.MediaMIME(part.Data) != part.MimeType {
				continue
			}
			if local && !p.CanReadVideo(part) || !local && p.Admits(provider.ModalityVideo, part.MimeType) != nil {
				continue
			}
			if local && r.Source != "" && r.Source != "local" {
				if r.Source != "codex" || !p.AllowsCodexVideo() {
					return ToolResult{}, errors.New("this video source is unavailable; use local reads")
				}
				parts, err := delivery.Codex.Read(ctx, part, r, approve)
				if err != nil {
					return ToolResult{}, err
				}
				for i, sample := range parts {
					if sample.Type != "text" {
						parts[i], err = p.AdmitBytes(ctx, "codex-sample", sample.MimeType, sample.Data)
						if err != nil {
							return ToolResult{}, err
						}
					}
				}
				result := ToolResult{Content: "Codex Video Understanding: metadata", ContentParts: parts}
				if r.Action == "read" {
					result.Content = fmt.Sprintf("Codex Video Understanding: %.3f to %.3f seconds", r.Start, r.End)
					result = timedVideoResult(result, r)
				}
				return result, nil
			}
			format := mediaDemuxer(part.MimeType)
			info, err := probeVideo(ctx, format, part.Data)
			if err != nil {
				return ToolResult{}, err
			}
			if call.Type == "video_metadata_call" || local && r.Action == "metadata" {
				raw, err := json.Marshal(info)
				return ToolResult{Content: fmt.Sprintf("%d × %d, %.2f seconds", info.Width, info.Height, info.Duration), ContentParts: []provider.ContentPart{{Type: "text", Text: string(raw)}}}, err
			}
			if local {
				if len(r.Modalities) == 0 {
					r.Modalities = []string{"frames"}
				}
				if slices.Contains(r.Modalities, "audio") && p.Admits(provider.ModalityAudio, "audio/wav") != nil {
					return ToolResult{}, errors.New("audio input is unavailable; request frames only")
				}
			}
			result, err := readInterval(ctx, format, part.Data, r, info)
			if local && err == nil {
				result = timedVideoResult(result, r)
			}
			return result, err
		}
	}
	return ToolResult{}, errors.New("attach the video again to read this interval")
}

// Ordinary functions have no timestamp field on images. Keep the time next
// to each frame in the ordered tool output, including during history replay.
func timedVideoResult(result ToolResult, r provider.VideoRequest) ToolResult {
	var parts []provider.ContentPart
	frames := 0
	for _, sample := range result.ContentParts {
		if sample.Type == "text" {
			parts = append(parts, sample)
			continue
		}
		label := fmt.Sprintf("Audio from %.3f seconds", r.Start)
		if sample.Type == "image_url" {
			label = fmt.Sprintf("Frame at %.6f seconds", r.Start+float64(frames)/r.Frames.FPS)
			frames++
		}
		parts = append(parts, provider.ContentPart{Type: "text", Text: label}, sample)
	}
	result.ContentParts = parts
	if frames != 0 {
		result.Content += fmt.Sprintf(". %d frames at %g fps.", frames, r.Frames.FPS)
	}
	return result
}

func probeVideo(ctx context.Context, format string, data []byte) (videoInfo, error) {
	raw, err := mediapipe.Run(ctx, true, format, data, 65536, "-show_entries", "stream=codec_type,width,height,avg_frame_rate,duration:stream_side_data=rotation:format=duration", "-of", "json")
	if err != nil {
		return videoInfo{}, err
	}
	var probe struct {
		Streams []struct {
			Kind          string `json:"codec_type"`
			Width, Height int
			Rate          string `json:"avg_frame_rate"`
			Duration      string
			Side          []struct{ Rotation int } `json:"side_data_list"`
		}
		Format struct{ Duration string }
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		return videoInfo{}, errors.New("cannot read video properties")
	}
	var info videoInfo
	info.Duration, _ = strconv.ParseFloat(probe.Format.Duration, 64)
	for _, stream := range probe.Streams {
		if stream.Kind == "audio" {
			info.Audio = true
		}
		if stream.Kind != "video" || info.Width != 0 {
			continue
		}
		info.Width, info.Height = stream.Width, stream.Height
		for _, side := range stream.Side {
			if side.Rotation%180 != 0 {
				info.Width, info.Height = info.Height, info.Width
			}
		}
		a, b, _ := strings.Cut(stream.Rate, "/")
		n, _ := strconv.ParseFloat(a, 64)
		d, _ := strconv.ParseFloat(b, 64)
		if d > 0 {
			info.FPS = n / d
		}
		if info.Duration <= 0 {
			info.Duration, _ = strconv.ParseFloat(stream.Duration, 64)
		}
	}
	if info.Width <= 0 || info.Height <= 0 || info.Width > (32<<20)/info.Height || !(info.Duration > 0 && info.Duration <= 86400 && info.FPS > 0 && info.FPS <= 1000) {
		return videoInfo{}, errors.New("unsupported video dimensions, duration or frame rate")
	}
	return info, nil
}

func readInterval(ctx context.Context, format string, data []byte, r provider.VideoRequest, info videoInfo) (ToolResult, error) {
	end := min(info.Duration, r.End)
	duration := end - r.Start
	if r.Start < 0 || duration <= 0 || duration > 120 {
		return ToolResult{}, errors.New("request up to 120 seconds inside the recording")
	}
	var parts []provider.ContentPart
	if slices.Contains(r.Modalities, "frames") {
		frames, err := videoFrames(ctx, format, data, r, info, end)
		if err != nil {
			return ToolResult{}, err
		}
		parts = frames
	}
	if info.Audio && slices.Contains(r.Modalities, "audio") {
		pcm, err := samplePCM(ctx, format, data, r.Start, duration)
		if err != nil {
			return ToolResult{}, err
		}
		if len(pcm) >= 400 {
			parts = append(parts, provider.ContentPart{Type: "audio", MimeType: "audio/wav", Filename: "soundtrack.wav", Data: pcmWave(pcm)})
		}
	}
	if len(parts) == 0 {
		return ToolResult{}, errors.New("no requested media in this interval")
	}
	return ToolResult{Content: fmt.Sprintf("Video from %.3f to %.3f seconds", r.Start, end), ContentParts: parts}, nil
}

func samplePCM(ctx context.Context, format string, data []byte, start, duration float64) ([]byte, error) {
	return mediapipe.Run(ctx, false, format, data, int(math.Ceil(duration*previewRate))*2, "-map", "0:a:0", "-vn", "-ss", fmt.Sprintf("%.9f", start), "-t", fmt.Sprintf("%.9f", duration), "-ac", "1", "-ar", "16000", "-f", "s16le", "pipe:1")
}

func videoFrames(ctx context.Context, format string, data []byte, r provider.VideoRequest, info videoInfo, end float64) ([]provider.ContentPart, error) {
	fps := r.Frames.FPS
	count := r.FrameCount(end)
	if fps < 0.01 || fps > 120 || count < 1 || count > 120 {
		return nil, errors.New("request 1 to 120 frames")
	}
	w, h := info.Width, info.Height
	filter := videoSampleGrid(r.Start, fps)
	if c := r.Frames.Crop; c != nil {
		if c.X < 0 || c.Y < 0 || c.Width <= 0 || c.Height <= 0 || c.X > w-c.Width || c.Y > h-c.Height {
			return nil, errors.New("invalid video crop")
		}
		w, h = c.Width, c.Height
		filter += fmt.Sprintf(",crop=%d:%d:%d:%d:exact=1", w, h, c.X, c.Y)
	}
	if size := r.Frames.Size; size != nil {
		w, h = size.Width, size.Height
		filter += fmt.Sprintf(",scale=%d:%d", w, h)
	}
	if w <= 0 || h <= 0 || w > 4096 || h > 4096 || w*h*int(count) > 24<<20 {
		return nil, errors.New("request fewer or smaller frames")
	}
	raw, err := mediapipe.Run(ctx, false, format, data, 24<<20, "-map", "0:v:0", "-an", "-vf", filter, "-frames:v", strconv.Itoa(int(count)), "-threads", "1", "-c:v", "png", "-pix_fmt", "rgb24", "-f", "image2pipe", "pipe:1")
	if err != nil {
		return nil, err
	}
	reader := bytes.NewReader(raw)
	var parts []provider.ContentPart
	for reader.Len() > 0 {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		start := len(raw) - reader.Len()
		if _, err := png.Decode(reader); err != nil {
			return nil, errors.New("incomplete video frame")
		}
		url := "data:image/png;base64," + base64.StdEncoding.EncodeToString(raw[start:len(raw)-reader.Len()])
		parts = append(parts, provider.ContentPart{Type: "image_url", MimeType: "image/png", ImageURL: &provider.ImageURL{URL: url}})
	}
	return parts, nil
}

// Align the sampling grid to the requested time, not the next decoded frame.
// A frame already on screen at start must still be visible in the first sample.
func videoSampleGrid(start, fps float64) string {
	return fmt.Sprintf("setpts=PTS-round(%.9f/TB),fps=%.9f:start_time=0:round=up", start, fps)
}

// Pipe output cannot seek back to set the final RIFF sizes.
func pcmWave(pcm []byte) []byte {
	b := make([]byte, 44+len(pcm))
	copy(b, "RIFF")
	copy(b[8:], "WAVEfmt ")
	copy(b[36:], "data")
	for off, value := range map[int]int{4: len(b) - 8, 16: 16, 20: 1 | 1<<16, 24: previewRate, 28: previewRate * 2, 32: 2 | 16<<16, 40: len(pcm)} {
		binary.LittleEndian.PutUint32(b[off:], uint32(value))
	}
	copy(b[44:], pcm)
	return b
}
