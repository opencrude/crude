package turnloop

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"crude/agent/provider"
	"crude/agent/safety"
	"crude/agent/tools"
	"crude/types/conversation"
)

func TestCodexVideoNeedsExactHumanChoice(t *testing.T) {
	p := &provider.Provider{StandardName: "codex", Model: "test"}
	a := newTestAgent(t, p, p.Model)
	a.Yolo = true
	a.Policy = safety.DefaultPolicy()
	a.FilteredTools = FilterToolsForModel(tools.AgentTools, []string{"read_file"}, nil, "", false, p.Model)
	a.MediaReadPolicy = &tools.MediaReadPolicy{Standard: "codex", Modalities: []string{"video", "image", "audio"}}
	call := provider.ToolCall{InternalID: "clip-request", Function: provider.FunctionCall{Name: "video_read"}}
	part := provider.ContentPart{Filename: "proof.mp4", Data: []byte("fixture")}
	for _, mode := range []string{"human", "declined", "agent", "external", "stale", "cancelled", "permission", "child", "read-only", "audio disabled", "video disabled"} {
		t.Run(mode, func(t *testing.T) {
			agent := newTestAgent(t, p, p.Model)
			agent.Yolo, agent.Policy = a.Yolo, a.Policy
			agent.MediaReadPolicy, agent.FilteredTools = a.MediaReadPolicy, a.FilteredTools
			switch mode {
			case "child":
				agent.Depth = 1
			case "read-only":
				agent.Policy = safety.ReadOnlyPolicy()
			case "audio disabled":
				agent.MediaReadPolicy = &tools.MediaReadPolicy{Standard: "codex", Modalities: []string{"video", "image"}}
			case "video disabled":
				agent.MediaReadPolicy = &tools.MediaReadPolicy{Standard: "codex", Modalities: []string{"audio", "image"}}
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			ch := make(chan conversation.BlockResponse, 2)
			prompts, closed := 0, 0
			got := agent.confirmCodexVideo(ctx, call, part, func(e AgentEvent) {
				if e.Type == "blocking_complete" {
					closed++
				}
				if e.Type != "blocking" {
					return
				}
				prompts++
				m := e.Data.(map[string]any)
				if m["operation"] != "questions" || !strings.Contains(m["questions_json"].(string), "proof.mp4") {
					t.Fatal("prompt does not identify the recording")
				}
				answer := conversation.BlockResponse{RequestID: m["block_id"].(string), Outcome: conversation.BlockAnswered, HumanAnswers: [4]string{"Upload to OpenAI"}}
				switch mode {
				case "agent", "external":
					answer.AttributionKind = mode
				case "stale":
					old := answer
					old.RequestID = "previous"
					ch <- old
					answer.HumanAnswers[0] = "Keep local"
				case "permission":
					answer.HumanAnswers[0], answer.Value = "", "allow"
				case "declined":
					answer.HumanAnswers[0] = "Keep local"
				case "cancelled":
					cancel()
				}
				ch <- answer
			}, ch)
			blocked := mode == "child" || mode == "read-only" || strings.HasSuffix(mode, "disabled")
			if got != (mode == "human") || closed != prompts || (prompts == 0) != blocked {
				t.Errorf("approved=%v prompts=%d closed=%d", got, prompts, closed)
			}
		})
	}
}

func videoFixture(t *testing.T) (string, []byte) {
	t.Helper()
	for _, bin := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skip(bin)
		}
	}
	path := filepath.Join(t.TempDir(), "clip.mp4")
	if out, err := exec.CommandContext(t.Context(), "ffmpeg", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc2=size=128x72:duration=2:rate=8", "-f", "lavfi", "-i", "sine=frequency=440:duration=2", "-threads", "1", path).CombinedOutput(); err != nil {
		t.Fatalf("fixture: %v %s", err, out)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return path, data
}

// This flash is absent from every frame at 0, 500, 1000, ... ms.
func TestVideoReadFindsBriefFlashAfterRejection(t *testing.T) {
	for _, bin := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skip(bin)
		}
	}
	path := filepath.Join(t.TempDir(), "display.mp4")
	if out, err := exec.CommandContext(t.Context(), "ffmpeg", "-loglevel", "error", "-f", "lavfi", "-i", "color=blue:size=1280x720:duration=3:rate=50",
		"-vf", "drawbox=x=200:y=100:w=800:h=500:color=red:t=fill:enable='between(n,11,13)'", "-threads", "1", path).CombinedOutput(); err != nil {
		t.Fatalf("fixture: %v %s", err, out)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	videoID := provider.VideoID(data)
	var requests, reads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		n := requests.Add(1)
		output := `{"type":"message","id":"answer","role":"assistant","content":[{"type":"output_text","text":"done"}]}`
		switch n {
		case 1:
			output = `{"type":"function_call","id":"file","call_id":"read","name":"read_file","arguments":"{\"path\":\"display.mp4\"}"}`
		case 2:
			if err := os.Remove(path); err != nil {
				t.Error(err)
			}
			w.WriteHeader(400)
			fmt.Fprint(w, `{"detail":"Unsupported tool type: video_read"}`)
			return
		case 3, 4, 5:
			if bytes.Contains(b, []byte(`"type":"video_read"`)) || bytes.Contains(b, []byte(`"input_video_reference"`)) || bytes.Contains(b, []byte(base64.StdEncoding.EncodeToString(data))) {
				t.Error("repeated a rejected feature or uploaded the original")
			}
			if !bytes.Contains(b, []byte(`"name":"video_read"`)) || !bytes.Contains(b, []byte(videoID)) ||
				!bytes.Contains(b, []byte("220 ms")) || !bytes.Contains(b, []byte("280 ms")) {
				t.Errorf("request %d lost the local read or the two 60 ms flash boundaries", n)
			}
			switch n {
			case 3:
				args := fmt.Sprintf(`{"action":"metadata","video_id":%q}`, videoID)
				output = fmt.Sprintf(`{"type":"function_call","id":"meta","call_id":"m","name":"video_read","arguments":%q}`, args)
			case 4:
				if !bytes.Contains(b, []byte(`\"source_fps\":50`)) || !bytes.Contains(b, []byte(`"call_id":"m"`)) {
					t.Error("metadata did not reach the model")
				}
				args := fmt.Sprintf(`{"action":"read","video_id":%q,"start_seconds":0.18,"end_seconds":0.32,"modalities":["frames"],"frames":{"fps":50,"size":{"width":320,"height":180}}}`, videoID)
				output = fmt.Sprintf(`{"type":"function_call","id":"frames","call_id":"f","name":"video_read","arguments":%q}`, args)
			case 5:
				checkFlashFrames(t, b)
			}
		default:
			t.Errorf("unexpected request %d", n)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"id\":\"r%d\",\"store\":false,\"output\":[%s]}}\n\n", n, output)
	}))
	defer server.Close()
	p := provider.FromPreset("openai", "key", server.URL)
	p.Model = "gpt-6.3-astra"
	a := newTestAgent(t, p, p.Model)
	a.MediaReadPolicy = &tools.MediaReadPolicy{Standard: p.ProtocolID(), Model: p.Model, Modalities: []string{"video", "image"}}
	a.FilteredTools = FilterToolsForModel(tools.AgentTools, []string{"read_file"}, nil, "", false, p.Model)
	a.ToolFn = func(ctx context.Context, name string, params map[string]any) (tools.ToolResult, error) {
		reads.Add(1)
		params["path"] = path
		return tools.ExecuteWithJSONOptions(name, params, nil, nil, false, a.logger, ctx, &tools.ToolOptions{Media: a.MediaReadPolicy}), nil
	}
	notices := 0
	history := a.Run(t.Context(), []provider.ChatMessage{provider.NewTextMessage("user", "Check display.mp4 for flicker")}, "test", func(e AgentEvent) {
		if e.Type == "error" {
			t.Errorf("agent stopped: %v", e.Data)
		}
		if e.Type == "attachment_excluded" && strings.Contains(fmt.Sprint(e.Data), "local video") {
			notices++
		}
	}, nil, "session", nil)
	if len(history) == 0 || history[len(history)-1].ContentString() != "done" || requests.Load() != 5 || reads.Load() != 1 || notices != 1 {
		t.Fatalf("requests=%d file reads=%d video notices=%d", requests.Load(), reads.Load(), notices)
	}
}

func checkFlashFrames(t *testing.T, body []byte) {
	t.Helper()
	var wire struct {
		Input []struct {
			Type   string
			CallID string          `json:"call_id"`
			Output json.RawMessage `json:"output"`
		}
	}
	if err := json.Unmarshal(body, &wire); err != nil {
		t.Error(err)
		return
	}
	for _, item := range wire.Input {
		if item.Type != "function_call_output" || item.CallID != "f" {
			continue
		}
		var parts []struct {
			Text string
			URL  string `json:"image_url"`
		}
		if err := json.Unmarshal(item.Output, &parts); err != nil {
			t.Errorf("no ordered frames: %.170s", item.Output)
			return
		}
		var colors string
		for i, part := range parts {
			if part.URL == "" {
				continue
			}
			stamp := fmt.Sprintf("%.3f", 0.18+float64(len(colors))/50)
			if i == 0 || !strings.Contains(parts[i-1].Text, stamp) {
				t.Errorf("missing frame timestamp %s", stamp)
			}
			raw, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(part.URL, "data:image/png;base64,"))
			frame, err := png.Decode(bytes.NewReader(raw))
			if err != nil || frame.Bounds().Dx() != 320 {
				t.Errorf("invalid frame: %v", err)
				return
			}
			red, _, blue, _ := frame.At(160, 90).RGBA()
			if red > blue {
				colors += "R"
			} else {
				colors += "B"
			}
		}
		if colors != "BBRRRBB" {
			t.Errorf("wanted 3 red frames between blue frames, got %q", colors)
		}
		return
	}
	t.Error("missing video interval output")
}

func TestRejectedVideoReadContinuesWithPreview(t *testing.T) {
	path, data := videoFixture(t)
	var requests, reads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		n := requests.Add(1)
		output := `{"type":"message","id":"answer","role":"assistant","content":[{"type":"output_text","text":"done"}]}`
		switch n {
		case 1:
			output = `{"type":"function_call","id":"fc","call_id":"read","name":"read_file","arguments":"{\"path\":\"clip.mp4\"}"}`
		case 2:
			if !bytes.Contains(b, []byte(`"type":"video_read"`)) || !bytes.Contains(b, []byte(provider.VideoID(data))) {
				t.Error("did not offer the native video first")
			}
			w.WriteHeader(400)
			fmt.Fprint(w, `{"detail":"Unsupported tool type: video_read"}`)
			return
		default:
			for _, forbidden := range []string{`"type":"video_read"`, `"input_video_reference"`, base64.StdEncoding.EncodeToString(data)} {
				if bytes.Contains(b, []byte(forbidden)) {
					t.Errorf("request %d repeated the rejected video or uploaded the file", n)
				}
			}
			for _, want := range []string{`"call_id":"read"`, `"function_call_output"`, "video/mp4 preview", "data:image/png;base64,", "video samples", "data:audio/wav;base64,UklGR"} {
				if !bytes.Contains(b, []byte(want)) {
					t.Errorf("request %d lost %s", n, want)
				}
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"id\":\"resp_%d\",\"store\":false,\"output\":[%s]}}\n\n", n, output)
	}))
	defer server.Close()
	p := provider.FromPreset("openai", "key", server.URL)
	p.Model = "gpt-6.3-astra"
	a := newTestAgent(t, p, p.Model)
	a.MediaReadPolicy = &tools.MediaReadPolicy{Standard: p.ProtocolID(), Model: p.Model, Modalities: []string{"video", "audio", "image"}}
	a.FilteredTools = FilterToolsForModel(tools.AgentTools, []string{"read_file"}, nil, "", false, p.Model)
	a.ToolFn = func(ctx context.Context, name string, params map[string]any) (tools.ToolResult, error) {
		reads.Add(1)
		params["path"] = path
		return tools.ExecuteWithJSONOptions(name, params, nil, nil, false, a.logger, ctx, &tools.ToolOptions{Media: a.MediaReadPolicy}), nil
	}
	history := a.Run(t.Context(), []provider.ChatMessage{provider.NewTextMessage("user", "Inspect clip.mp4")}, "test", func(e AgentEvent) {
		if e.Type == "error" {
			t.Errorf("agent stopped: %v", e.Data)
		}
	}, nil, "session", nil)
	if len(history) == 0 || history[len(history)-1].ContentString() != "done" || requests.Load() != 3 || reads.Load() != 1 {
		t.Fatalf("did not recover in the same turn: %d requests, %d tool executions", requests.Load(), reads.Load())
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	var retained bool
	for _, m := range history {
		for _, part := range m.Content.Parts() {
			retained = retained || part.Type == "video" && bytes.Equal(data, part.Data)
		}
	}
	if !retained {
		t.Fatal("original video lost from history")
	}
	resumed := newTestAgent(t, p, p.Model)
	resumed.MediaReadPolicy = a.MediaReadPolicy
	result, err := resumed.completeStream(t.Context(), append(history, provider.NewTextMessage("user", "Continue")), nil, nil, nil, nil, nil, nil, nil, nil)
	if err != nil || result.Content != "done" || requests.Load() != 4 {
		t.Fatalf("resume: %d requests, %v", requests.Load(), err)
	}
}

func TestRetainedVideoEvidenceFollowsDestinationProtocol(t *testing.T) {
	_, data := videoFixture(t)
	msg := provider.NewMultiPartMessage("user", []provider.ContentPart{{Type: "text", Text: "inspect this"}, {Type: "video", MimeType: "video/mp4", Data: data}})
	raw := fmt.Sprintf(`{"type":"video_metadata_call","video_id":%q,"call_id":"meta","execution":"client"}`, provider.VideoID(data))
	messages := []provider.ChatMessage{msg,
		{Role: "assistant", ToolCalls: []provider.ToolCall{{ID: "meta", Type: "video_metadata_call", Function: provider.FunctionCall{Name: "video_metadata", Arguments: raw}}}},
		{Role: "tool", ToolCallID: "meta", Content: `{"duration_seconds":2}`},
		provider.NewTextMessage("user", "continue")}
	before := provider.MessagePrefixHash(messages)
	for _, wire := range provider.ModelAPIProtocols() {
		id := wire.Info().ID
		t.Run(id, func(t *testing.T) {
			var sent []byte
			policy := &tools.MediaReadPolicy{Standard: id, Model: "video-test", Modalities: []string{"video", "image", "audio"}}
			c, err := provider.NewClient(wire, "https://example.invalid", "", provider.DialConfig{},
				provider.WithMediaSource(messages, policy.ReplayPreview, nil), provider.OnRequestEncoded(func(body []byte) { sent = body }))
			if err != nil {
				t.Fatal(err)
			}
			stream, err := c.Stream(t.Context(), &provider.ChatRequest{Model: policy.Model, Messages: messages})
			if err != nil {
				t.Fatal(err)
			}
			defer stream.Close()
			wantPreview := id == "codex" || id == "ollama" || id == "anthropic"
			if bytes.Contains(sent, []byte("video/mp4 preview")) != wantPreview ||
				bytes.Contains(sent, []byte("iVBORw0KGgo")) != wantPreview ||
				bytes.Contains(sent, []byte(`"video_read"`)) != (id == "openai-responses") ||
				!bytes.Contains(sent, []byte("duration_seconds")) || !bytes.Contains(sent, []byte("continue")) {
				t.Fatalf("wrong retained media projection: %.320s", sent)
			}
			if provider.MessagePrefixHash(messages) != before {
				t.Fatal("destination overwrote the source")
			}
		})
	}
}

func TestVideoPreviewHonorsSoundtrackPolicy(t *testing.T) {
	_, data := videoFixture(t)
	for _, tc := range []struct {
		standard  string
		inputs    []string
		wantAudio bool
	}{
		{"codex", []string{"image", "audio", "video"}, true},
		{"codex", []string{"image", "video"}, false},
		{"codex", []string{"image", "audio"}, false},
		{"anthropic", []string{"image", "audio", "video"}, false},
	} {
		p := tools.MediaReadPolicy{Standard: tc.standard, Model: "test", Modalities: tc.inputs}
		summary, parts, err := p.Preview(t.Context(), "video/mp4", data, 1000)
		if err != nil || len(parts) == 0 || parts[0].ImageURL == nil || (len(parts) > 1) != tc.wantAudio || strings.Contains(summary, "Audio not sampled") == tc.wantAudio {
			t.Errorf("%s %v: %s (%d parts), %v", tc.standard, tc.inputs, summary, len(parts), err)
		}
		if len(parts) > 1 && (provider.MediaMIME(parts[1].Data) != "audio/wav" || len(parts[1].Data) > 33000) {
			t.Error("wrong soundtrack interval")
		}
	}
}

func TestResponsesVideoRoundTrip(t *testing.T) {
	_, data := videoFixture(t)
	video := provider.VideoID(data)
	requests := make(chan []byte, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		requests <- b
		output := `{"type":"message","id":"answer","role":"assistant","content":[{"type":"output_text","text":"done"}]}`
		if len(requests) == 1 {
			output = fmt.Sprintf(`{"type":"video_metadata_call","execution":"client","video_id":%q,"id":"m","call_id":"meta"},{"type":"video_read_call","execution":"client","video_id":%q,"call_id":"clip","id":"v","status":"completed","start_seconds":0.5,"end_seconds":1.5,"modalities":["frames","audio"],"frames":{"fps":2,"crop":{"x":4,"y":4,"width":64,"height":32},"size":{"width":32,"height":16}},"compression":0.05}`, video, video)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"id\":\"resp_%d\",\"store\":false,\"output\":[%s]}}\n\n", len(requests), output)
	}))
	defer server.Close()
	p := provider.FromPreset("openai", "key", server.URL)
	p.Model = "gpt-6.3-astra"
	a := newTestAgent(t, p, p.Model)
	a.MediaReadPolicy = &tools.MediaReadPolicy{Standard: "openai-responses", Model: p.Model, Modalities: []string{"video", "audio", "image", "pdf"}}
	a.FilteredTools = FilterToolsForModel(tools.AgentTools, []string{"read_file"}, nil, "", false, p.Model)
	msg := provider.NewMultiPartMessage("user", []provider.ContentPart{{Type: "text", Text: "Analyze"}, {Type: "video", Data: data, MimeType: "video/mp4"}})
	a.Run(t.Context(), []provider.ChatMessage{msg}, "test", func(e AgentEvent) {
		if e.Type == "attachment_excluded" {
			t.Error("warned on a working native route")
		}
		if e.Type == "error" {
			t.Errorf("agent error: %v", e.Data)
		}
	}, nil, "session", nil)
	if len(requests) != 2 {
		t.Fatalf("requests: %d", len(requests))
	}
	first := <-requests
	if !bytes.Contains(first, []byte(video)) || bytes.Contains(first, []byte(base64.StdEncoding.EncodeToString(data))) {
		t.Fatal("wrong native reference")
	}
	b := <-requests
	for _, body := range [][]byte{first, b} {
		if !bytes.Contains(body, []byte(`"type":"video_read"`)) || !bytes.Contains(body, []byte(`"type":"input_video_reference"`)) ||
			bytes.Contains(body, []byte(`"name":"video_read"`)) || bytes.Contains(body, []byte("video/mp4 preview")) {
			t.Error("a working native request was replaced or mixed with the local function")
		}
	}
	var body struct{ Input []json.RawMessage }
	if err := json.Unmarshal(b, &body); err != nil {
		t.Fatal(err)
	}
	var seen []string
	for _, raw := range body.Input {
		var item struct {
			Type   string
			CallID string `json:"call_id"`
			Output json.RawMessage
		}
		_ = json.Unmarshal(raw, &item)
		if !strings.HasPrefix(item.Type, "video_") {
			continue
		}
		seen = append(seen, item.Type+":"+item.CallID)
		switch item.Type {
		case "video_metadata_call_output":
			if !bytes.Contains(raw, []byte(`"has_audio":true`)) || !bytes.Contains(raw, []byte(`"width":128`)) {
				t.Fatalf("metadata: %.300s", raw)
			}
		case "video_read_call_output":
			var out struct {
				Frames []struct {
					Time float64 `json:"timestamp_seconds"`
					URL  string  `json:"image_url"`
				}
				Audio struct {
					URL string `json:"audio_url"`
				}
			}
			if json.Unmarshal(item.Output, &out) != nil || len(out.Frames) != 2 || out.Frames[0].Time != 0.5 || out.Frames[1].Time != 1 || !strings.HasPrefix(out.Audio.URL, "data:audio/wav;base64,UklGR") {
				t.Fatalf("clip: %.220s", raw)
			}
			frame, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(out.Frames[0].URL, "data:image/png;base64,"))
			cfg, err := png.DecodeConfig(bytes.NewReader(frame))
			if err != nil || cfg.Width != 32 || cfg.Height != 16 {
				t.Fatal(cfg, err)
			}
		}
	}
	if strings.Join(seen, ",") != "video_metadata_call:meta,video_read_call:clip,video_metadata_call_output:meta,video_read_call_output:clip" {
		t.Fatal(seen)
	}
}
