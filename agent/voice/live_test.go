package voice

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"crude/internal/audio"

	"github.com/coder/websocket"
)

func TestGeminiLiveConversation(t *testing.T) {
	reply := sine(960)
	received := make(chan map[string]any, 64)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-goog-api-key") != "test-key" {
			t.Errorf("Live handshake without the account key")
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		conn.SetReadLimit(32 << 20)
		ctx := r.Context()
		read := func() map[string]any {
			_, data, err := conn.Read(ctx)
			if err != nil {
				return nil
			}
			var m map[string]any
			_ = json.Unmarshal(data, &m)
			return m
		}
		setup := read()
		received <- setup
		serverSend(ctx, conn, map[string]any{"setupComplete": map[string]any{}})
		for {
			m := read()
			if m == nil {
				return
			}
			received <- m
			if _, ok := m["realtimeInput"]; ok {
				serverSend(ctx, conn, map[string]any{"serverContent": map[string]any{"inputTranscription": map[string]any{"text": "What changed?"}}})
				serverSend(ctx, conn, map[string]any{"toolCall": map[string]any{"functionCalls": []any{map[string]any{"id": "f1", "name": "ask_agent", "args": map[string]any{"request": "What changed?"}}}}})
			}
			if _, ok := m["toolResponse"]; ok {
				serverSend(ctx, conn, map[string]any{"serverContent": map[string]any{"modelTurn": map[string]any{"parts": []any{map[string]any{
					"inlineData": map[string]any{"mimeType": "audio/pcm;rate=24000", "data": base64.StdEncoding.EncodeToString(audio.Bytes(reply))},
				}}}}})
				serverSend(ctx, conn, map[string]any{"serverContent": map[string]any{"outputTranscription": map[string]any{"text": "Two files changed."}}})
				serverSend(ctx, conn, map[string]any{"serverContent": map[string]any{"turnComplete": true}})
			}
		}
	}))
	defer srv.Close()
	c := client(t, "google", srv.URL, Realtime)
	c.service.Path = strings.Replace(srv.URL, "http", "ws", 1) + "/live"
	conv, err := c.Converse(context.Background(), ConversationConfig{Instructions: "voice", Tools: []Tool{{Name: "ask_agent", Description: "d"}}})
	if err != nil {
		t.Fatal(err)
	}
	defer conv.Close()
	setup := (<-received)["setup"].(map[string]any)
	speech := setup["generationConfig"].(map[string]any)["speechConfig"].(map[string]any)["voiceConfig"].(map[string]any)["prebuiltVoiceConfig"].(map[string]any)
	if setup["model"] != "models/gemini-3.8-live" || speech["voiceName"] != "Puck" || setup["systemInstruction"] == nil || setup["tools"] == nil {
		t.Fatalf("setup %v", setup)
	}
	if err := conv.Append(sine(480)); err != nil {
		t.Fatal(err)
	}
	in := (<-received)["realtimeInput"].(map[string]any)["audio"].(map[string]any)
	if in["mimeType"] != "audio/pcm;rate=24000" {
		t.Fatalf("audio %v", in)
	}
	call := nextEvent(t, conv, EventCall)
	if call.CallID != "f1" || !strings.Contains(call.Arguments, "What changed?") {
		t.Fatalf("call %+v", call)
	}
	if err := conv.Answer("f1", "Two files changed."); err != nil {
		t.Fatal(err)
	}
	response := (<-received)["toolResponse"].(map[string]any)["functionResponses"].([]any)[0].(map[string]any)
	if response["name"] != "ask_agent" || response["id"] != "f1" {
		t.Fatalf("tool response %v", response)
	}
	if e := nextEvent(t, conv, EventAudio); len(e.Audio) != len(reply) {
		t.Fatalf("%d samples", len(e.Audio))
	}
	if e := nextEvent(t, conv, EventSaid); e.Text != "Two files changed." {
		t.Fatalf("said %+v", e)
	}
	nextEvent(t, conv, EventReplyDone)
}
