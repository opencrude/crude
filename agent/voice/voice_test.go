package voice

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"crude/agent/provider"
	"crude/internal/audio"

	"github.com/coder/websocket"
)

func client(t *testing.T, template string, baseURL string, kind Kind) *Client {
	t.Helper()
	p := provider.FromPreset(template, "test-key", baseURL)
	offer, ok := For(provider.Account{ProviderID: template})
	if !ok {
		t.Fatalf("no offer for %s", template)
	}
	s := offer.Service(kind)
	if s == nil {
		t.Fatalf("%s has no %s", template, kind)
	}
	c, err := Open(p, *s)
	if err != nil {
		t.Fatal(err)
	}
	c.now = func() time.Time { return time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC) }
	return c
}

func sine(n int) []int16 {
	out := make([]int16, n)
	for i := range out {
		out[i] = int16(8000 * math.Sin(2*math.Pi*440*float64(i)/24000))
	}
	return out
}

func TestCatalogMatchesAccounts(t *testing.T) {
	cases := []struct {
		account provider.Account
		offer   string
	}{
		{provider.Account{ProviderID: "openai"}, "openai"},
		{provider.Account{ProviderID: "chatgpt"}, "chatgpt"},
		{provider.Account{ProviderID: "custom", Connection: provider.Template{ProviderURL: "https://api.groq.com/openai/v1"}}, "groq"},
		{provider.Account{ProviderID: "custom", Connection: provider.Template{ProviderURL: "http://localhost:8000/v1", APIStandard: "openai"}}, "openai-compatible"},
	}
	for _, c := range cases {
		offer, ok := For(c.account)
		if !ok || offer.ID != c.offer {
			t.Fatalf("%+v: offer %q, want %q", c.account, offer.ID, c.offer)
		}
	}
	if _, ok := For(provider.Account{ProviderID: "anthropic"}); ok {
		t.Fatal("Anthropic has no public voice API, but an offer matched")
	}
	chatgpt, _ := For(provider.Account{ProviderID: "chatgpt"})
	if chatgpt.Service(Realtime) == nil {
		t.Fatal("a ChatGPT sign-in must offer realtime voice with no other setup")
	}
	compatible, _ := For(provider.Account{ProviderID: "custom", Connection: provider.Template{APIStandard: "openai"}})
	if !compatible.Service(Speech).Probe {
		t.Fatal("an unconfirmed OpenAI-compatible server must be a probe, never automatic")
	}
	for _, offer := range Catalog() {
		for _, kind := range Kinds {
			if s := offer.Service(kind); s != nil && !s.Probe && s.DefaultModel != "" {
				if s.AutomaticModel(time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)) == "" {
					t.Fatalf("%s %s has no usable automatic model", offer.ID, kind)
				}
			}
		}
	}
}

func TestRetiredModelsAreNotAutomatic(t *testing.T) {
	s := Service{DefaultModel: "old", Models: []Model{{ID: "old", Retires: "2027-01-06"}, {ID: "new"}}}
	if got := s.AutomaticModel(time.Date(2027, 1, 7, 0, 0, 0, 0, time.UTC)); got != "new" {
		t.Fatalf("after retirement Automatic uses %q", got)
	}
	if got := s.AutomaticModel(time.Date(2027, 1, 5, 0, 0, 0, 0, time.UTC)); got != "old" {
		t.Fatalf("before retirement Automatic uses %q", got)
	}
}

func TestTemplateFillDropsEmptyAndKeepsTypes(t *testing.T) {
	body := fill(map[string]any{
		"model": "{model}", "voice_setting": map[string]any{"voice_id": "{voice}", "speed": "{speed}", "emotion": "{style}"},
		"text": "Say: {text}", "fixed": float64(24000), "flag": true,
	}, values{"model": "m", "voice": "v", "speed": 1.25, "text": "hi"})
	encoded, _ := json.Marshal(body)
	want := `{"fixed":24000,"flag":true,"model":"m","text":"Say: hi","voice_setting":{"speed":1.25,"voice_id":"v"}}`
	if string(encoded) != want {
		t.Fatalf("got %s\nwant %s", encoded, want)
	}
}

func TestRESTSpeechShapes(t *testing.T) {
	pcm := sine(2400)
	t.Run("binary PCM with style and speed", func(t *testing.T) {
		var got map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/v1/audio/speech" || r.Header.Get("Authorization") != "Bearer test-key" {
				t.Errorf("request %s auth %q", r.URL.Path, r.Header.Get("Authorization"))
			}
			_ = json.NewDecoder(r.Body).Decode(&got)
			w.Header().Set("Content-Type", "audio/pcm")
			_, _ = w.Write(audio.Bytes(pcm))
		}))
		defer srv.Close()
		c := client(t, "openrouter", srv.URL+"/api/v1", Speech)
		var heard []int16
		err := c.Speak(context.Background(), SpeechRequest{Text: "Hello.", Style: "warm", Speed: 1.2}, func(s []int16, rate int) error {
			if rate != 24000 {
				t.Errorf("rate %d", rate)
			}
			heard = append(heard, s...)
			return nil
		})
		if err != nil || len(heard) != len(pcm) {
			t.Fatalf("err %v, %d samples", err, len(heard))
		}
		if got["instructions"] != "warm" || got["speed"] != 1.2 || got["response_format"] != "pcm" || got["voice"] != "Kore" {
			t.Fatalf("body %v", got)
		}
	})
	t.Run("SSE float PCM", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["stream"] != true || body["voice_id"] == nil {
				t.Errorf("body %v", body)
			}
			w.Header().Set("Content-Type", "text/event-stream")
			floats := make([]byte, 0, 4*100)
			for i := range 100 {
				v := math.Float32bits(float32(math.Sin(float64(i))) / 2)
				floats = append(floats, byte(v), byte(v>>8), byte(v>>16), byte(v>>24))
			}
			fmt.Fprintf(w, "event: speech.audio.delta\ndata: {\"audio_data\":%q}\n\n", base64.StdEncoding.EncodeToString(floats))
			fmt.Fprintf(w, "event: speech.audio.done\ndata: {}\n\n")
		}))
		defer srv.Close()
		c := client(t, "mistral", srv.URL+"/v1", Speech)
		n := 0
		if err := c.Speak(context.Background(), SpeechRequest{Text: "Bonjour."}, func(s []int16, _ int) error { n += len(s); return nil }); err != nil || n != 100 {
			t.Fatalf("err %v, %d samples", err, n)
		}
	})
	t.Run("hex JSON", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["voice_setting"].(map[string]any)["emotion"] != "calm" {
				t.Errorf("body %v", body)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"audio": hex.EncodeToString(audio.Bytes(pcm)), "status": 2}})
		}))
		defer srv.Close()
		c := client(t, "minimax", srv.URL+"/v1", Speech)
		n := 0
		if err := c.Speak(context.Background(), SpeechRequest{Text: "Hi.", Style: "calm"}, func(s []int16, _ int) error { n += len(s); return nil }); err != nil || n != len(pcm) {
			t.Fatalf("err %v, %d samples", err, n)
		}
	})
	t.Run("long text is spoken in order within the limit", func(t *testing.T) {
		var inputs []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			inputs = append(inputs, body["input"].(string))
			_, _ = w.Write(audio.WAV(pcm[:10], 24000))
		}))
		defer srv.Close()
		c := client(t, "groq", srv.URL+"/openai/v1", Speech)
		text := strings.Repeat("This is one sentence of a longer reply. ", 12)
		if err := c.Speak(context.Background(), SpeechRequest{Text: text}, func([]int16, int) error { return nil }); err != nil {
			t.Fatal(err)
		}
		if len(inputs) < 3 {
			t.Fatalf("%d requests for %d characters", len(inputs), len(text))
		}
		for _, in := range inputs {
			if len([]rune(in)) > 200 || !strings.HasSuffix(in, ".") {
				t.Fatalf("part %q is over the limit or cuts a sentence", in)
			}
		}
	})
	t.Run("refusal explains itself", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"message":"voice nope is not available"}}`)
		}))
		defer srv.Close()
		c := client(t, "openrouter", srv.URL, Speech)
		err := c.Speak(context.Background(), SpeechRequest{Text: "x", Voice: "nope"}, func([]int16, int) error { return nil })
		if err == nil || !strings.Contains(err.Error(), "voice nope is not available") {
			t.Fatalf("error %v", err)
		}
	})
}

func TestMultipartTranscription(t *testing.T) {
	t.Run("stream partials", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := r.ParseMultipartForm(32 << 20); err != nil {
				t.Fatal(err)
			}
			if r.FormValue("model") != "gpt-transcribe" || r.FormValue("stream") != "true" || r.FormValue("language") != "en" {
				t.Errorf("fields %v", r.MultipartForm.Value)
			}
			file, header, err := r.FormFile("file")
			if err != nil || header.Header.Get("Content-Type") != "audio/wav" {
				t.Fatalf("file: %v", err)
			}
			data, _ := io.ReadAll(file)
			if clip, err := audio.DecodeWAV(data); err != nil || clip.Rate != 24000 {
				t.Errorf("upload rate %d: %v", clip.Rate, err)
			}
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"type\":\"transcript.text.delta\",\"delta\":\"Hello\"}\n\n")
			fmt.Fprint(w, "data: {\"type\":\"transcript.text.delta\",\"delta\":\" world\"}\n\n")
			fmt.Fprint(w, "data: {\"type\":\"transcript.text.done\",\"text\":\"Hello world.\"}\n\n")
		}))
		defer srv.Close()
		c := client(t, "openai", srv.URL+"/v1", Transcription)
		var partials []string
		got, err := c.Transcribe(context.Background(), TranscriptionRequest{Audio: audio.Clip{Samples: sine(24000), Rate: 24000}, Language: "en"},
			func(text string) { partials = append(partials, text) })
		if err != nil || got.Text != "Hello world." || len(partials) != 2 || partials[1] != "Hello world" {
			t.Fatalf("got %q partials %q err %v", got.Text, partials, err)
		}
	})
	t.Run("long audio splits within the limit and joins in order", func(t *testing.T) {
		calls := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = r.ParseMultipartForm(32 << 20)
			file, _, _ := r.FormFile("file")
			data, _ := io.ReadAll(file)
			clip, _ := audio.DecodeWAV(data)
			if clip.Duration() > 30.01 {
				t.Errorf("upload of %.1f s is over the 30 s limit", clip.Duration())
			}
			calls++
			_ = json.NewEncoder(w).Encode(map[string]string{"text": fmt.Sprintf("part%d", calls)})
		}))
		defer srv.Close()
		c := client(t, "zai", srv.URL+"/api/paas/v4", Transcription)
		got, err := c.Transcribe(context.Background(), TranscriptionRequest{Audio: audio.Clip{Samples: sine(24000 * 70), Rate: 24000}}, nil)
		if err != nil || calls != 3 || got.Text != "part1 part2 part3" {
			t.Fatalf("calls %d text %q err %v", calls, got.Text, err)
		}
	})
}

func TestGeminiSpeechAndTranscription(t *testing.T) {
	pcm := sine(480)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-goog-api-key") != "test-key" {
			t.Errorf("auth header missing")
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch {
		case strings.HasSuffix(r.URL.Path, ":streamGenerateContent"):
			text := body["contents"].([]any)[0].(map[string]any)["parts"].([]any)[0].(map[string]any)["text"].(string)
			if !strings.Contains(text, "cheerful") || !strings.Contains(text, "Good morning") {
				t.Errorf("styled text %q", text)
			}
			w.Header().Set("Content-Type", "text/event-stream")
			chunk := map[string]any{"candidates": []any{map[string]any{"content": map[string]any{"parts": []any{map[string]any{
				"inlineData": map[string]any{"mimeType": "audio/L16;codec=pcm;rate=24000", "data": base64.StdEncoding.EncodeToString(audio.Bytes(pcm))},
			}}}}}}
			data, _ := json.Marshal(chunk)
			fmt.Fprintf(w, "data: %s\n\n", data)
		case strings.HasSuffix(r.URL.Path, ":generateContent"):
			if _, ok := body["generationConfig"].(map[string]any)["audioTranscriptionConfig"]; !ok {
				t.Errorf("transcription model without its configuration: %v", body)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"candidates": []any{map[string]any{"content": map[string]any{"parts": []any{map[string]any{"text": "Good morning"}}}}}})
		}
	}))
	defer srv.Close()
	speech := client(t, "google", srv.URL+"/v1beta", Speech)
	n := 0
	if err := speech.Speak(context.Background(), SpeechRequest{Text: "Good morning", Style: "cheerful"}, func(s []int16, rate int) error {
		if rate != 24000 || s[10] != pcm[10] {
			t.Errorf("rate %d, samples differ", rate)
		}
		n += len(s)
		return nil
	}); err != nil || n != len(pcm) {
		t.Fatalf("err %v n %d", err, n)
	}
	transcription := client(t, "google", srv.URL+"/v1beta", Transcription)
	got, err := transcription.Transcribe(context.Background(), TranscriptionRequest{Audio: audio.Clip{Samples: pcm, Rate: 24000}}, nil)
	if err != nil || got.Text != "Good morning" {
		t.Fatalf("got %q err %v", got.Text, err)
	}
}

// fakeRealtime serves the OpenAI Realtime protocol for one connection and
// records what the client sent.
func fakeRealtime(t *testing.T, script func(ctx context.Context, conn *websocket.Conn, received chan map[string]any)) (*httptest.Server, chan map[string]any) {
	received := make(chan map[string]any, 64)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("model") == "" || r.Header.Get("Authorization") != "Bearer test-key" || r.Header.Get("Openai-Beta") != "" {
			t.Errorf("handshake %s %v", r.URL, r.Header)
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		conn.SetReadLimit(32 << 20)
		ctx := r.Context()
		go func() {
			for {
				_, data, err := conn.Read(ctx)
				if err != nil {
					return
				}
				var m map[string]any
				_ = json.Unmarshal(data, &m)
				if m["type"] == "session.update" {
					serverSend(ctx, conn, map[string]any{"type": "session.updated"})
				}
				received <- m
			}
		}()
		script(ctx, conn, received)
		<-ctx.Done()
	}))
	return srv, received
}

func serverSend(ctx context.Context, conn *websocket.Conn, event map[string]any) {
	data, _ := json.Marshal(event)
	_ = conn.Write(ctx, websocket.MessageText, data)
}

func next(t *testing.T, received chan map[string]any, kind string) map[string]any {
	t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case m := <-received:
			if m["type"] == kind {
				return m
			}
		case <-timeout:
			t.Fatalf("no %s event", kind)
		}
	}
}

func nextEvent(t *testing.T, conv Conversation, kind EventKind) Event {
	t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case e := <-conv.Events():
			if e.Kind == kind {
				return e
			}
			if e.Kind == EventClosed {
				t.Fatalf("closed before event %d: %v", kind, e.Err)
			}
		case <-timeout:
			t.Fatalf("no event %d", kind)
		}
	}
}

func TestRealtimeConversationDelegatesAndInterrupts(t *testing.T) {
	reply := sine(4800)
	started := make(chan struct{})
	srv, received := fakeRealtime(t, func(ctx context.Context, conn *websocket.Conn, received chan map[string]any) {
		<-started
		serverSend(ctx, conn, map[string]any{"type": "input_audio_buffer.speech_started", "item_id": "u1"})
		serverSend(ctx, conn, map[string]any{"type": "conversation.item.input_audio_transcription.completed", "item_id": "u1", "transcript": "Run the tests."})
		serverSend(ctx, conn, map[string]any{"type": "response.created"})
		serverSend(ctx, conn, map[string]any{"type": "response.function_call_arguments.done", "call_id": "c1", "name": "ask_agent", "arguments": `{"request":"Run the tests."}`})
		serverSend(ctx, conn, map[string]any{"type": "response.output_audio.delta", "item_id": "a1", "delta": base64.StdEncoding.EncodeToString(audio.Bytes(reply))})
		serverSend(ctx, conn, map[string]any{"type": "response.output_audio_transcript.done", "item_id": "a1", "transcript": "I'll ask the agent."})
		// The reply is still active when the tool answer arrives, so the
		// client must wait for response.done before asking for the next one.
		time.Sleep(100 * time.Millisecond)
		serverSend(ctx, conn, map[string]any{"type": "response.done"})
	})
	defer srv.Close()
	c := client(t, "openai", srv.URL+"/v1", Realtime)
	conv, err := c.Converse(context.Background(), ConversationConfig{
		Instructions: "be the voice",
		Tools:        []Tool{{Name: "ask_agent", Description: "d", Parameters: json.RawMessage(`{"type":"object"}`)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer conv.Close()
	session := next(t, received, "session.update")["session"].(map[string]any)
	input := session["audio"].(map[string]any)["input"].(map[string]any)
	if session["type"] != "realtime" || session["model"] != "gpt-realtime-2.1" || input["turn_detection"].(map[string]any)["type"] != "semantic_vad" ||
		input["transcription"].(map[string]any)["model"] != "gpt-transcribe" || len(session["tools"].([]any)) != 1 {
		t.Fatalf("session %v", session)
	}
	if err := conv.Append(sine(480)); err != nil {
		t.Fatal(err)
	}
	if a := next(t, received, "input_audio_buffer.append"); a["audio"] == "" {
		t.Fatal("no audio appended")
	}
	close(started)
	if e := nextEvent(t, conv, EventHeard); e.Text != "Run the tests." || !e.Final {
		t.Fatalf("heard %+v", e)
	}
	call := nextEvent(t, conv, EventCall)
	if call.CallID != "c1" || call.Name != "ask_agent" {
		t.Fatalf("call %+v", call)
	}
	if e := nextEvent(t, conv, EventAudio); len(e.Audio) != len(reply) {
		t.Fatalf("%d audio samples", len(e.Audio))
	}
	if err := conv.Answer("c1", "All 12 tests pass."); err != nil {
		t.Fatal(err)
	}
	out := next(t, received, "conversation.item.create")["item"].(map[string]any)
	if out["type"] != "function_call_output" || out["output"] != "All 12 tests pass." {
		t.Fatalf("answer item %v", out)
	}
	nextEvent(t, conv, EventReplyDone)
	next(t, received, "response.create") // sent only after response.done
	if err := conv.Interrupt(1500 * time.Millisecond); err != nil {
		t.Fatal(err)
	}
	truncate := next(t, received, "conversation.item.truncate")
	if truncate["item_id"] != "a1" || truncate["audio_end_ms"] != float64(1500) {
		t.Fatalf("truncate %v", truncate)
	}
}

func TestRealtimeUtterancesReadOutOfBand(t *testing.T) {
	pcm := sine(2400)
	checked := make(chan string, 2)
	srv, _ := fakeRealtime(t, func(ctx context.Context, conn *websocket.Conn, received chan map[string]any) {
		for m := range received {
			switch m["type"] {
			case "session.update":
				session := m["session"].(map[string]any)
				if session["model"] != "gpt-realtime-2.1-mini" || session["audio"].(map[string]any)["input"].(map[string]any)["turn_detection"] != nil {
					checked <- fmt.Sprintf("speech session %v", session)
				}
			case "response.create":
				create := m["response"].(map[string]any)
				if create["conversation"] != "none" || !strings.Contains(create["instructions"].(string), "calm") {
					checked <- fmt.Sprintf("response %v", create)
				}
				serverSend(ctx, conn, map[string]any{"type": "response.created"})
				serverSend(ctx, conn, map[string]any{"type": "response.output_audio.delta", "item_id": "a", "delta": base64.StdEncoding.EncodeToString(audio.Bytes(pcm))})
				serverSend(ctx, conn, map[string]any{"type": "response.done"})
				checked <- ""
				return
			}
		}
	})
	defer srv.Close()
	c := client(t, "openai", srv.URL+"/v1", Speech)
	u, err := c.Utterances(context.Background(), SpeechRequest{Style: "calm"})
	if err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	var got []int16
	if err := u.Say(context.Background(), "Build finished.", func(s []int16, _ int) error { got = append(got, s...); return nil }); err != nil {
		t.Fatal(err)
	}
	if problem := <-checked; problem != "" {
		t.Fatal(problem)
	}
	if len(got) != len(pcm) {
		t.Fatalf("%d samples, want %d", len(got), len(pcm))
	}
}

func TestSentencesReleaseSpeechAsItStreams(t *testing.T) {
	var s Sentences
	var out []string
	for _, piece := range []string{"The build ", "passed. Version 3.", "5 is out! ", "Here is code:\n```go\nfmt.Println(1). x\n```\nDone"} {
		out = append(out, s.Add(piece)...)
	}
	out = append(out, s.Flush()...)
	want := []string{"The build passed.", "Version 3.5 is out!", "Here is code:", "Done"}
	if strings.Join(out, "|") != strings.Join(want, "|") {
		t.Fatalf("got %q\nwant %q", out, want)
	}
}

// Speech reads Markdown with the parser that shows it, so what a listener
// hears matches the reply on the screen.
func TestSpeakableFollowsTheMarkdownOnScreen(t *testing.T) {
	for source, want := range map[string]string{
		"Read [the notes](my docs/notes (1).md) first.":   "Read the notes first.",
		"Read [the notes](<my docs/notes (1).md>) first.": "Read the notes first.",
		"The map ![Map](my map.png) shows it.":            "The map shows it.",
		"Open [`main.go`](src/main.go) and **read** it.":  "Open main.go and read it.",
		"1. First step":                 "1. First step",
		"- [x] Done":                    "Done",
		"> ### Note":                    "Note",
		"It has 2 * 3 cells":            "It has 2 * 3 cells",
		"Use snake_case and Vec<T> now": "Use snake_case and Vec<T> now",
		"**Fixed it.":                   "Fixed it.",
		"Then** more":                   "Then more",
		"    indented words":            "indented words",
		"| a | b |":                     "",
		"See https://example.com/a":     "See https://example.com/a",
	} {
		if got := Speakable(source); got != want {
			t.Errorf("Speakable(%q) = %q, want %q", source, got, want)
		}
	}
}

func TestSpeakableReadsMarkdownAsWords(t *testing.T) {
	got := Speakable("## Result\n- **Fixed** the [parser](src/parse.go) in `read_file`.\n| a | b |\n```\ncode\n```\n![x](y.png)")
	if got != "Result Fixed the parser in read_file." {
		t.Fatalf("got %q", got)
	}
}

func TestSplitTextPrefersSentenceEnds(t *testing.T) {
	parts := SplitText("One two three. Four five six. Seven eight nine.", 20)
	if strings.Join(parts, "|") != "One two three.|Four five six.|Seven eight nine." {
		t.Fatalf("parts %q", parts)
	}
	if got := SplitText("short", 0); len(got) != 1 {
		t.Fatalf("no limit split into %q", got)
	}
}

func TestVoiceSaveNeverReplaysOrRedirectsAnAuthenticatedRequest(t *testing.T) {
	var attempts atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("audio request left the selected origin") }))
	defer target.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	c := client(t, "openrouter", server.URL, Speech)
	c.service.Files = []string{"wav"}
	if _, err := c.Save(t.Context(), SpeechRequest{Text: "Say this once."}, "wav"); err == nil || attempts.Load() != 1 {
		t.Fatalf("request replay: %d attempts, error=%v", attempts.Load(), err)
	}
}

func TestRealtimeDuplexOwnsTurns(t *testing.T) {
	srv, received := fakeRealtime(t, func(ctx context.Context, conn *websocket.Conn, _ chan map[string]any) {
		serverSend(ctx, conn, map[string]any{"type": "response.created"})
		serverSend(ctx, conn, map[string]any{"type": "response.output_audio.delta", "item_id": "reply", "delta": base64.StdEncoding.EncodeToString(audio.Bytes(sine(480)))})
		serverSend(ctx, conn, map[string]any{"type": "input_audio_buffer.speech_started"})
		serverSend(ctx, conn, map[string]any{"type": "response.done"})
	})
	defer srv.Close()
	c := client(t, "openrouter", srv.URL+"/api/v1", Realtime)
	const model = "google/gemini-live-duplex-1"
	conv, err := c.Converse(t.Context(), ConversationConfig{Model: model, Instructions: "voice", History: []Line{{Text: "previous turn"}}, Tools: []Tool{DelegateTool()}})
	if err != nil {
		t.Fatal(err)
	}
	defer conv.Close()
	session := next(t, received, "session.update")["session"].(map[string]any)
	if !strings.Contains(session["instructions"].(string), "<person>previous turn</person>") {
		t.Fatal("duplex lost the earlier conversation")
	}
	sound := session["audio"].(map[string]any)
	input := sound["input"].(map[string]any)
	if len(input) != 1 || input["format"].(map[string]any)["rate"] != float64(audio.LinkRate) ||
		sound["output"].(map[string]any)["voice"] != "Kore" || len(session["tools"].([]any)) != 1 ||
		session["reasoning"].(map[string]any)["effort"] != "low" {
		t.Fatalf("wrong duplex setup: %v", session)
	}
	nextEvent(t, conv, EventAudio)
	if err := conv.Append(sine(480)); err != nil {
		t.Fatal(err)
	}
	nextEvent(t, conv, EventSpeechStarted)
	if err := conv.Interrupt(time.Millisecond); err != nil {
		t.Fatal(err)
	}
	nextEvent(t, conv, EventReplyDone)
	if err := conv.Tell("progress"); err != nil {
		t.Fatal(err)
	}
	if err := conv.Answer("tool", "result"); err != nil {
		t.Fatal(err)
	}
	if err := conv.Append(sine(480)); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"input_audio_buffer.append", "conversation.item.create", "input_audio_buffer.append"} {
		select {
		case msg := <-received:
			if msg["type"] != want {
				t.Fatalf("want %s, got %v", want, msg)
			}
			if want == "conversation.item.create" {
				item := msg["item"].(map[string]any)
				if item["type"] != "function_call_output" || item["output"] != "result" || item["call_id"] != "tool" {
					t.Fatalf("bad handoff: %v", item)
				}
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("missing %s", want)
		}
	}
}

func TestStartupHistoryNeverInventsAccess(t *testing.T) {
	history := []Line{{Text: "Read this in the chat."}, {Assistant: true, Text: "I heard you."}}
	original := ConversationConfig{Instructions: "original", History: history}
	if got := (Service{HistoryItems: 1}).startupHistory(original); len(got.History) != 1 || got.Instructions != original.Instructions {
		t.Fatal("claimed access to older chat without a way to ask for it")
	}
	got := (Service{}).startupHistory(original)
	if len(got.History) != 2 || got.Instructions != original.Instructions {
		t.Fatal("assumed a custom service has the sign-in service's limit")
	}
	original.Tools = []Tool{DelegateTool()}
	got = (Service{HistoryItems: 1}).startupHistory(original)
	if len(got.History) != 1 || got.History[0] != history[1] || strings.Contains(got.Instructions, history[0].Text) {
		t.Fatal("moved caller text into instructions or lost role")
	}
}

// The model list of an account has other models too. Each job shows only its
// own, with the name and the voices that the provider gives.
func TestModelsOfTheAccount(t *testing.T) {
	for _, tc := range []struct {
		offer, path string
		kind        Kind
		answer      string
		want        []ListedModel
	}{
		{"openrouter", "/api/alpha/realtime/models", Realtime, `{"data":[
			{"id":"google/gemini-4-live","name":"Gemini 4 Live","input_modalities":[{"type":"audio"},{"type":"text"}],"output_modalities":[{"type":"audio"}],"endpoints":[{"event_schema":"openai_realtime"}]},
			{"id":"openai/gpt-live-1.2","name":"GPT-Live","input_modalities":[{"type":"audio"}],"output_modalities":[{"type":"audio"}],"endpoints":[{"event_schema":"gpt_live"}]},
			{"id":"some/captions","input_modalities":[{"type":"audio"}],"output_modalities":[{"type":"transcription"}],"endpoints":[{"event_schema":"openai_realtime"}]}]}`,
			[]ListedModel{{ID: "google/gemini-4-live", Name: "Gemini 4 Live"}}},
		{"openrouter", "/api/v1/models?output_modalities=speech", Speech, `{"data":[{"id":"a/tts","name":"A","supported_voices":["Ann","Bob"]}]}`,
			[]ListedModel{{ID: "a/tts", Name: "A", Voices: []string{"Ann", "Bob"}}}},
		{"openai", "/api/v1/models", Transcription, `{"data":[{"id":"gpt-6"},{"id":"gpt-transcribe"},{"id":"gpt-realtime-whisper"},{"id":"gpt-transcribe"}]}`,
			[]ListedModel{{ID: "gpt-transcribe"}}},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.RequestURI() != tc.path || r.Header.Get("Authorization") != "Bearer test-key" {
				t.Errorf("%s %s asks %s %s", tc.offer, tc.kind, r.Method, r.URL.RequestURI())
			}
			_, _ = io.WriteString(w, tc.answer)
		}))
		got, err := client(t, tc.offer, srv.URL+"/api/v1", tc.kind).Models(t.Context())
		srv.Close()
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s %s: %+v, %v", tc.offer, tc.kind, got, err)
		}
	}
	// A provider without a list still has the models of the catalog.
	if got, err := client(t, "chatgpt", "http://127.0.0.1:1", Realtime).Models(t.Context()); got != nil || err != nil {
		t.Errorf("ChatGPT: %+v, %v", got, err)
	}
}
