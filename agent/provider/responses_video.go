package provider

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"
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
	return hasInputPart(messages, ModalityVideo)
}

func hasInputPart(messages []ChatMessage, kind string) bool {
	for _, msg := range messages {
		if msg.Content.IsText() {
			continue
		}
		for _, p := range msg.Content.Parts() {
			if p.Type == kind {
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

// VideoDelivery describes substitutions on the accepted request, not the
// configured model. Different attachments may need different substitutions.
type VideoDelivery struct {
	LocalReads  bool
	PreviewOnly bool
	Unavailable bool
	Codex       *CodexVideo
}

// VideoDelivery reports the offer after all pre-output request adaptations.
func (s *ChatStream) VideoDelivery() VideoDelivery { return s.request.videoDelivery }

const localVideoName = "video_read"

// Handles distinguishes this request's decoder from a caller's own function.
func (d VideoDelivery) Handles(call ToolCall) bool {
	return d.LocalReads && call.Type == "function" && call.Function.Name == localVideoName
}

// The function is a wire substitute for the client-executed tool, not a file
// primitive. The same VideoRequest and decoder serve both call shapes.
func localVideoTool(hosted bool) ToolDef {
	source := ""
	if hosted {
		source = `"source":{"type":"string","enum":["local","codex"],"description":"Default local. For an explicit request to use hosted Codex Video Understanding, choose codex. It asks before uploading the complete MP4 or WebM to OpenAI, including audio. Up to 60 fps, no crop."},`
	}
	return ToolDef{Type: "function", Function: FunctionDef{
		Name:        localVideoName,
		Description: "Inspect an attached local video by video_id, not a path. Metadata gives duration, dimensions, fps and sound availability. Read returns timestamped frames and optional audio from [start_seconds, end_seconds). For brief changes, read a short interval at source fps. Up to 120 seconds, 120 frames, 24 megapixels total. Crop before resize.",
		Parameters: json.RawMessage(`{
			"type":"object","required":["video_id","action"],"additionalProperties":false,
			"properties":{` + source + `
				"video_id":{"type":"string"},
				"action":{"type":"string","enum":["metadata","read"]},
				"start_seconds":{"type":"number","minimum":0},
				"end_seconds":{"type":"number","minimum":0},
				"modalities":{"type":"array","items":{"type":"string","enum":["frames","audio"]}},
				"frames":{"type":"object","required":["fps"],"properties":{
					"fps":{"type":"number","minimum":0.01,"maximum":120},
					"crop":{"type":"object","required":["x","y","width","height"],"properties":{
						"x":{"type":"integer"},"y":{"type":"integer"},"width":{"type":"integer"},"height":{"type":"integer"}}},
					"size":{"type":"object","required":["width","height"],"properties":{
						"width":{"type":"integer"},"height":{"type":"integer"}}}
				}}
			}
		}`),
	}}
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
	Source     string   `json:"source,omitempty"`
	Action     string   `json:"action,omitempty"`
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

// FrameCount uses the decoder's nanosecond precision before subtracting.
// Otherwise (7.32-7.18)*50 can round up to eight frames instead of seven.
func (r VideoRequest) FrameCount(end float64) float64 {
	return math.Ceil((math.Round(end*1e9) - math.Round(r.Start*1e9)) * r.Frames.FPS / 1e9)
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
