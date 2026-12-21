package turnloop

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"crude/agent/provider"
	"crude/agent/tools"
	"crude/types/setting"
)

func TestKeepContextAcrossAudioMismatch(t *testing.T) {
	for _, mode := range []string{"listed", "unlisted", "stale listing", "repeated rejection"} {
		t.Run(mode, func(t *testing.T) {
			var posts atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "GET" {
					inputs := `"text","image"`
					if mode == "stale listing" {
						inputs += `,"audio"`
					}
					fmt.Fprintf(w, `{"models":[{"slug":"destination","input_modalities":[%s]},{"slug":"original","input_modalities":["text","image","audio"]}]}`, inputs)
					return
				}
				n := posts.Add(1)
				raw, _ := io.ReadAll(r.Body)
				audio := bytes.Count(raw, []byte(`"type":"input_audio"`))
				for _, want := range []string{"original question", "call_wav", "before sound", "after sound", "prior answer", "continue here"} {
					if !bytes.Contains(raw, []byte(want)) {
						t.Errorf("lost %q on post %d", want, n)
					}
				}
				if bytes.Contains(raw, []byte(`"model":"original"`)) {
					if audio != 2 {
						t.Error("returning to the original model did not restore audio")
					}
				} else {
					if audio != 0 && (mode == "listed" || n > 1) {
						t.Errorf("sent unsupported audio on request %d", n)
					}
					if audio != 0 || mode == "repeated rejection" {
						w.WriteHeader(http.StatusBadRequest)
						fmt.Fprint(w, `{"error":{"code":"invalid_value","message":"Audio input is not supported by this model.","param":"input","type":"invalid_request_error"}}`)
						return
					}
					if bytes.Count(raw, []byte("Native audio input is unavailable")) != 2 {
						t.Error("lost the locations of the replaced audio")
					}
				}
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"id\":\"result\",\"output\":[{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"done\"}]}]}}\n\n")
			}))
			defer server.Close()
			p := &provider.Provider{ID: "test", AccountID: t.Name(), Model: "destination", BaseURL: server.URL, StandardName: "codex", APIKey: "test"}
			if mode == "listed" || mode == "stale listing" {
				client, err := p.Client()
				if err != nil {
					t.Fatal(err)
				}
				if _, err := client.ListModels(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			audio := provider.ContentPart{Type: "audio", MimeType: "audio/wav", Data: []byte("retained-sound")}
			history := []provider.ChatMessage{
				provider.NewMultiPartMessage("user", []provider.ContentPart{{Type: "text", Text: "original question"}, audio}),
				{Role: "assistant", ToolCalls: []provider.ToolCall{{ID: "call_wav", Type: "function", Function: provider.FunctionCall{Name: "read_file", Arguments: `{"path":"clip.wav"}`}}}},
				{Role: "tool", ToolCallID: "call_wav", Content: provider.PartsContent([]provider.ContentPart{{Type: "text", Text: "before sound"}, audio, {Type: "text", Text: "after sound"}})},
				{Role: "assistant", Content: provider.TextContent("prior answer"), ReplaySourceModel: "original", ReplayScope: "other-route", ReplayAccount: "other-account"},
				provider.NewTextMessage("user", "continue here"),
			}
			run := func(model string, wantNotices int) {
				before := provider.MessagePrefixHash(history)
				p.Model = model
				a := newTestAgent(t, p, model)
				a.ModelSwitchContext = func() setting.ModelSwitchMode { return setting.ModelSwitchKeep }
				a.ContextCompactionPercent = 85
				a.MediaReadPolicy = &tools.MediaReadPolicy{Standard: "codex", Model: model, Modalities: []string{"image", "audio"}}
				var notices int
				result := a.Run(t.Context(), history, "system", func(event AgentEvent) {
					if strings.HasPrefix(event.Type, "context_compact") || event.Type == "tool_call" {
						t.Errorf("unexpected %s", event.Type)
					}
					if event.Type == "attachment_excluded" && strings.Contains(fmt.Sprint(event.Data), "audio") {
						notices++
					}
				}, nil, "switch", nil)
				if provider.MessagePrefixHash(history) != before {
					t.Fatal("canonical media or tool history changed")
				}
				history = a.ActiveContext()
				if mode == "repeated rejection" && model == "destination" {
					failure := classifyRecordedRecovery(a.RunFailureKind(), a.RunFailure())
					if posts.Load() != 2 || notices != 0 || !failure.ProviderVerdict || failure.AutomaticLimit != 0 ||
						!strings.Contains(failure.Summary, "audio") || !strings.Contains(failure.Summary, "Choose a model") {
						t.Fatalf("expected one correction, then an actionable verdict, posts=%d notices=%d failure=%+v", posts.Load(), notices, failure)
					}
					return
				}
				if a.RunFailure() != nil || len(result) == 0 || result[len(result)-1].ContentString() != "done" || notices != wantNotices {
					t.Fatalf("failed to continue on %s: posts=%d notices=%d failure=%v", model, posts.Load(), notices, a.RunFailure())
				}
			}
			run("destination", 1)
			if mode != "repeated rejection" {
				history = append(history, provider.NewTextMessage("user", "continue without new media"))
				run("destination", 0)
			}
			// Even a server that rejects the corrected, audio-free request
			// cannot strand this conversation or re-execute its prior tools.
			history = append(history, provider.NewTextMessage("user", "listen to the original"))
			previous := posts.Load()
			run("original", 0)
			if posts.Load() != previous+1 {
				t.Fatal("switch back did not succeed in one request")
			}
		})
	}
}
