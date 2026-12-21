package tools

import (
	"bytes"
	"context"
	"encoding/base64"
	"image/png"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"crude/agent/provider"
)

func TestMediaPreviewUsesActualWireCapabilities(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("FFmpeg is optional")
	}
	for _, fixture := range []struct{ name, source, kind string }{{"motion.mp4", "testsrc2=size=128x72:duration=1:rate=8", "video"}, {"tone.wav", "sine=frequency=440:duration=1", "audio"}} {
		path := filepath.Join(t.TempDir(), fixture.name)
		if output, err := exec.CommandContext(t.Context(), "ffmpeg", "-loglevel", "error", "-f", "lavfi", "-i", fixture.source, "-threads", "1", path).CombinedOutput(); err != nil {
			t.Fatalf("fixture: %v %s", err, output)
		}
		for _, standard := range []string{"openai", "openai-responses", "codex", "anthropic", "gemini", "gemini-interactions", "ollama"} {
			p := &MediaReadPolicy{Model: "fixture", Standard: standard, Modalities: []string{"image", "video", "audio"}}
			_, text, parts := p.tryMediaAttachment(t.Context(), path, nil, false, 0)
			if len(parts) != 1 {
				t.Fatalf("%s: %s", standard, text)
			}
			proto, ok := provider.ProtocolByID(standard)
			if !ok {
				t.Fatal(standard)
			}
			if fixture.kind == "video" && (standard == "codex" || standard == "anthropic" || standard == "ollama") {
				if parts[0].Type != "video" || len(parts[0].Data) == 0 {
					t.Fatalf("%s discarded the recording before the model could select an interval", standard)
				}
				messages := []provider.ChatMessage{provider.NewMultiPartMessage("user", parts)}
				var sent []byte
				client, err := provider.NewClient(proto, "https://example.invalid", "", provider.DialConfig{},
					provider.WithMediaSource(messages, p.ReplayPreview, nil), provider.WithLocalVideoReads(p.CanReadVideo),
					provider.OnRequestEncoded(func(body []byte) { sent = body }))
				if err != nil {
					t.Fatal(err)
				}
				stream, err := client.Stream(t.Context(), &provider.ChatRequest{Model: p.Model, Messages: messages})
				if err != nil {
					t.Fatal(err)
				}
				stream.Close()
				for _, want := range []string{"video_read", provider.VideoID(parts[0].Data), "20 ms intervals", "iVBORw0KGgo"} {
					if !bytes.Contains(sent, []byte(want)) {
						t.Errorf("%s lost %s", standard, want)
					}
				}
				if bytes.Contains(sent, []byte(base64.StdEncoding.EncodeToString(parts[0].Data))) {
					t.Error("sent video bytes over an image transport")
				}
				// Explicit previews remain standalone, including in tool outputs.
				_, text, parts = p.tryMediaAttachment(t.Context(), path, nil, true, 0)
				if len(parts) != 1 {
					t.Fatalf("%s: %s", standard, text)
				}
			}
			message := provider.NewMultiPartMessage("user", parts)
			encoded, err := proto.EncodeRequest(&provider.ChatRequest{Model: "test-model", Messages: []provider.ChatMessage{message}})
			if err != nil {
				t.Fatalf("%s: %v", standard, err)
			}
			payload := base64.StdEncoding.EncodeToString(parts[0].Data)
			if parts[0].ImageURL != nil {
				payload = strings.TrimPrefix(parts[0].ImageURL.URL, "data:image/png;base64,")
			}
			if standard == "openai-responses" && fixture.kind == "video" {
				if parts[0].Type != "video" || !bytes.Contains(encoded, []byte(`"type":"input_video_reference"`)) || !bytes.Contains(encoded, []byte(`"type":"video_read"`)) || bytes.Contains(encoded, []byte(payload)) {
					t.Fatalf("Responses did not request native client reads: %.240s", encoded)
				}
				payload = `"type":"input_video_reference"`
			}
			if payload == "" || !bytes.Contains(encoded, []byte(payload)) {
				t.Fatalf("%s dropped %s evidence", standard, fixture.name)
			}
			evidence := provider.NewMultiPartMessage("tool", append([]provider.ContentPart{{Type: "text", Text: text}}, parts...))
			evidence.ToolCallID = "media_read"
			request := &provider.ChatRequest{Model: "test-model", Messages: []provider.ChatMessage{
				provider.NewTextMessage("user", "Inspect the recording"),
				{Role: "assistant", ToolCalls: []provider.ToolCall{{ID: "media_read", Type: "function", Function: provider.FunctionCall{Name: "read_file", Arguments: `{"path":"clip"}`}}}}, evidence,
			}}
			wire, err := proto.EncodeRequest(request)
			if err != nil || !bytes.Contains(wire, []byte(payload)) {
				t.Fatalf("%s lost tool output for %s: %v", standard, fixture.name, err)
			}
			native := standard == "openai" || standard == "gemini" || standard == "gemini-interactions" || standard == "openai-responses" || standard == "codex" && fixture.kind == "audio"
			if native {
				if parts[0].Type != fixture.kind {
					t.Fatal(standard, text)
				}
				continue
			}
			if parts[0].ImageURL == nil || !strings.Contains(text, "preview") {
				t.Fatal(standard, text)
			}
			data, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(parts[0].ImageURL.URL, "data:image/png;base64,"))
			if err != nil {
				t.Fatal(err)
			}
			img, err := png.Decode(bytes.NewReader(data))
			if err != nil || img.Bounds().Dx() != 960 {
				t.Fatalf("%s: %v %s", standard, err, text)
			}
			if fixture.kind == "video" && !strings.Contains(text, "2 video samples") {
				t.Fatal(text)
			}
		}
		p := &MediaReadPolicy{Standard: "ollama", Modalities: []string{}}
		_, text, parts := p.tryMediaAttachment(t.Context(), path, nil, true, 0)
		if !strings.Contains(text, "preview") || len(parts) != 0 || (fixture.kind == "audio" && !strings.Contains(text, "-21.1")) {
			t.Fatal(text)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		_, text, parts = p.tryMediaAttachment(ctx, path, nil, true, 0)
		if !strings.Contains(text, "canceled") || len(parts) != 0 {
			t.Fatal(text)
		}
	}
}
