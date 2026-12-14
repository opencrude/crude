package provider

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
)

// VideoID identifies only immutable bytes, never a path or network location.
func VideoID(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

func hasTimeMedia(msg ChatMessage) bool {
	if msg.Content.IsText() {
		return false
	}
	for _, p := range msg.Content.Parts() {
		if p.Type == "video" || p.Type == "audio" {
			return true
		}
	}
	return false
}

func hasVideo(messages []ChatMessage) bool {
	for _, msg := range messages {
		if msg.Content.IsText() {
			continue
		}
		for _, p := range msg.Content.Parts() {
			if p.Type == "video" {
				return true
			}
		}
	}
	return false
}

// IsVideoRead distinguishes a native call from a similarly named function.
func (t ToolCall) IsVideoRead() bool {
	return t.Type == "video_read_call" || t.Type == "video_metadata_call"
}

func (item *openAIOutputItem) prepareCall(raw json.RawMessage) bool {
	if item.Type != "video_read_call" && item.Type != "video_metadata_call" {
		return true
	}
	if item.Execution != "client" || item.CallID == "" {
		return false
	}
	item.Name = strings.TrimSuffix(item.Type, "_call")
	item.Namespace = ""
	item.Arguments = string(raw)
	return true
}

// VideoRequest describes the requested projection from a Responses video reference.
type VideoRequest struct {
	VideoID    string   `json:"video_id"`
	Start      float64  `json:"start_seconds"`
	End        float64  `json:"end_seconds"`
	Modalities []string `json:"modalities"`
	Frames     struct {
		FPS  float64                            `json:"fps"`
		Crop *struct{ X, Y, Width, Height int } `json:"crop"`
		Size *struct{ Width, Height int }       `json:"size"`
	} `json:"frames"`
}

func videoOutput(call ToolCall, msg ChatMessage) map[string]any {
	result := map[string]any{"type": call.Type + "_output", "execution": "client", "call_id": call.ID, "output": "Video unavailable. Request a shorter interval or attach the recording again."}
	if call.Type == "video_read_call" {
		result["status"] = "completed"
	}
	if msg.ToolError {
		return result
	}
	if call.Type == "video_metadata_call" {
		if data := json.RawMessage(msg.ContentString()); json.Valid(data) {
			result["output"] = data
		}
		return result
	}
	var req VideoRequest
	if json.Unmarshal([]byte(call.Function.Arguments), &req) != nil {
		return result
	}
	var frames []any
	out := map[string]any{}
	for _, part := range msg.Content.Parts() {
		switch part.Type {
		case "image_url":
			if part.ImageURL == nil || req.Frames.FPS <= 0 {
				return result
			}
			frames = append(frames, map[string]any{"timestamp_seconds": req.Start + float64(len(frames))/req.Frames.FPS, "image_url": part.ImageURL.URL})
		case "audio":
			out["audio"] = map[string]any{"start_seconds": req.Start, "audio_url": mediaDataURL(part)}
		}
	}
	if len(frames) > 0 {
		out["frames"] = frames
	}
	if len(out) > 0 {
		result["output"] = out
	}
	return result
}
