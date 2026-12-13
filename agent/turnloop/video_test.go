package turnloop

import (
	"bytes"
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
	"testing"

	"crude/agent/provider"
	"crude/agent/tools"
)

func TestResponsesVideoRoundTrip(t *testing.T) {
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
	msg := provider.NewMultiPartMessage("user", []provider.ContentPart{{Type: "text", Text: "Analyze"}, {Type: "video", Data: data, MimeType: "video/mp4"}})
	a.Run(t.Context(), []provider.ChatMessage{msg}, "test", func(e AgentEvent) {
		if e.Type == "error" {
			t.Errorf("agent error: %v", e.Data)
		}
	}, nil, "session", nil)
	if len(requests) != 2 {
		t.Fatalf("requests: %d", len(requests))
	}
	if b := <-requests; !bytes.Contains(b, []byte(video)) || bytes.Contains(b, []byte(base64.StdEncoding.EncodeToString(data))) {
		t.Fatal("wrong native reference")
	}
	b := <-requests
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
