package tools

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"crude/agent/provider"
)

func TestLocalVideoSamplingUsesSourceClockAndExclusiveEnd(t *testing.T) {
	for _, bin := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skip(bin)
		}
	}
	for _, tc := range []struct {
		fps        int
		start, end float64
		want       string
	}{
		{50, 7.18, 7.32, "RBRBRBR"},
		{60, 0.1, 0.3, "BRBRBRBRBRBR"},
		{60, 0.109, 0.309, "BRBRBRBRBRBR"},
	} {
		t.Run(fmt.Sprintf("%d_%.3f", tc.fps, tc.start), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "alternating.mp4")
			src := fmt.Sprintf("color=blue:size=128x72:duration=8:rate=%d", tc.fps)
			if out, err := exec.CommandContext(t.Context(), "ffmpeg", "-loglevel", "error", "-f", "lavfi", "-i", src,
				"-vf", "drawbox=color=red:t=fill:enable='eq(mod(n,2),1)'", "-threads", "1", path).CombinedOutput(); err != nil {
				t.Fatalf("fixture: %v %s", err, out)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			policy := &MediaReadPolicy{Standard: "codex", Model: "test", Modalities: []string{"image", "video"}}
			msg := provider.NewMultiPartMessage("user", []provider.ContentPart{{Type: "video", MimeType: "video/mp4", Data: data}})
			call := provider.ToolCall{Type: "function", Function: provider.FunctionCall{Name: "video_read",
				Arguments: fmt.Sprintf(`{"action":"read","video_id":%q,"start_seconds":%g,"end_seconds":%g,"frames":{"fps":%d}}`, provider.VideoID(data), tc.start, tc.end, tc.fps)}}
			result, err := policy.ReadVideo(t.Context(), call, []provider.ChatMessage{msg}, provider.VideoDelivery{LocalReads: true}, nil)
			if err != nil {
				t.Fatal(err)
			}
			var colors string
			for _, part := range result.ContentParts {
				if part.ImageURL == nil {
					continue
				}
				raw, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(part.ImageURL.URL, "data:image/png;base64,"))
				frame, err := png.Decode(bytes.NewReader(raw))
				if err != nil {
					t.Fatal(err)
				}
				r, _, b, _ := frame.At(64, 36).RGBA()
				if r > b {
					colors += "R"
				} else {
					colors += "B"
				}
			}
			if colors != tc.want {
				t.Errorf("got %s, want %s", colors, tc.want)
			}
		})
	}
}
