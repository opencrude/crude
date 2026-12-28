package provider

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"crude/internal/providersim"
)

func TestLocalVideoOfferIsRequestScoped(t *testing.T) {
	proto, _ := ProtocolByID("openai-responses")
	clip := ContentPart{Type: "video", MimeType: "video/mp4", Data: []byte("fixture")}
	call := ToolCall{Type: "function", Function: FunctionCall{Name: "video_read"}}
	preview := func(context.Context, string, []byte) (string, []ContentPart, error) {
		return "timed sample", []ContentPart{{Type: "image_url", ImageURL: &ImageURL{URL: "https://example.invalid/frame.png"}}}, nil
	}
	for _, tc := range []struct {
		name               string
		owned, unavailable bool
	}{
		{"enabled", true, false},
		{"name collision", false, false},
		{"forced choice", false, false},
		{"tool override", false, false},
		{"video disabled", false, false},
		{"remote MCP", false, true},
		{"decoder failed", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			part := clip
			q := &ChatRequest{Model: "test", Tools: []ToolDef{{Type: "function", Function: FunctionDef{Name: "read_file", Parameters: []byte(`{"type":"object"}`)}}}}
			c, err := NewClient(proto, "https://example.invalid", "", DialConfig{},
				WithMediaSource(nil, preview, nil), WithLocalVideoReads(func(ContentPart) bool { return tc.name != "video disabled" }))
			if err != nil {
				t.Fatal(err)
			}
			switch tc.name {
			case "name collision":
				q.Tools[0].Function.Name = "video_read"
			case "forced choice":
				q.ToolChoice = "none"
			case "tool override":
				WithRequestExtras(map[string]any{"tools": []any{}})(c)
			case "remote MCP":
				part.Filename = "mcp-attachment"
				c.media.preview = func(context.Context, string, []byte) (string, []ContentPart, error) {
					t.Fatal("decoded remote media")
					return "", nil, nil
				}
			case "decoder failed":
				c.media.preview = func(context.Context, string, []byte) (string, []ContentPart, error) {
					return "", nil, errors.New("cannot decode")
				}
			}
			q.Messages = []ChatMessage{NewMultiPartMessage("user", []ContentPart{part})}
			next := c.projectFeatures(t.Context(), q, noVideo)
			if next.videoDelivery.Handles(call) != tc.owned || next.videoDelivery.Unavailable != tc.unavailable ||
				(len(next.Tools) == 2) != tc.owned || strings.Contains(next.Messages[0].ContentString(), VideoID(part.Data)) != tc.owned {
				t.Fatalf("unexpected delivery: %+v, %d functions", next.videoDelivery, len(next.Tools))
			}
			if len(q.Tools) != 1 || !hasVideo(q.Messages) || q.videoDelivery.Handles(call) {
				t.Fatal("projection changed the source request")
			}
			if tc.owned {
				reject := &StatusError{StatusCode: 400, Param: "tools[1].parameters", Code: "invalid_function_parameters", Message: "Invalid schema for function 'video_read'"}
				final, _, ok := c.adaptRejected(t.Context(), next, nil, reject, 1, nil)
				if !ok || final.videoDelivery.Handles(call) || !final.videoDelivery.PreviewOnly || len(final.Tools) != 1 {
					t.Fatal("rejected local function kept execution authority")
				}
			}
		})
	}
}

func TestRejectedToolDeclarationKeepsOtherTools(t *testing.T) {
	for _, wire := range ModelAPIProtocols() {
		t.Run(wire.Info().ID, func(t *testing.T) {
			var posts atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				n := posts.Add(1)
				if !bytes.Contains(body, []byte(`"read_file"`)) || bytes.Contains(body, []byte(`"bad_schema"`)) != (n == 1) {
					t.Errorf("unexpected declaration set on post %d: %.500s", n, body)
				}
				if n == 1 {
					param := "tools[1].parameters"
					if wire.Info().ID == "gemini" {
						param = "tools[0].functionDeclarations[1].parametersJsonSchema"
					}
					w.WriteHeader(400)
					fmt.Fprintf(w, `{"error":{"code":"invalid_function_parameters","param":%q,"message":"Invalid schema for function 'bad_schema'."}}`, param)
					return
				}
				w.WriteHeader(403)
				fmt.Fprint(w, `{"message":"stop here"}`)
			}))
			defer server.Close()
			c, err := NewClient(wire, server.URL, "key", DialConfig{MaxAttempts: 1, MaxResponseBytes: 1 << 20})
			if err != nil {
				t.Fatal(err)
			}
			q := &ChatRequest{Model: "fixture", Messages: []ChatMessage{NewTextMessage("user", "task")}}
			for _, name := range []string{"read_file", "bad_schema"} {
				q.Tools = append(q.Tools, ToolDef{Type: "function", Function: FunctionDef{Name: name, Parameters: []byte(`{"type":"object"}`)}})
			}
			_, err = c.Complete(t.Context(), q)
			if s, ok := errors.AsType[*StatusError](err); !ok || s.StatusCode != 403 || posts.Load() != 2 || len(q.Tools) != 2 {
				t.Fatalf("posts=%d, err=%v", posts.Load(), err)
			}
		})
	}
}

func TestRejectedMediaRecoversOncePerKind(t *testing.T) {
	for _, protocol := range []string{"openai-responses", "openai", "gemini", "gemini-interactions"} {
		t.Run(protocol, func(t *testing.T) {
			var posts atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				n := posts.Add(1)
				if bytes.Contains(b, []byte("video/mp4")) && n != 1 && !bytes.Contains(b, []byte("unavailable")) {
					t.Error("video rejection not explained")
				}
				if n > 1 && (bytes.Contains(b, []byte(`"video_read"`)) || bytes.Contains(b, []byte(`"input_video_reference"`)) || bytes.Contains(b, []byte("dmlkZW8="))) {
					t.Error("retained rejected video")
				}
				if bytes.Contains(b, []byte("YXVkaW8=")) != (n <= 2) {
					t.Error("audio was not handled independently")
				}
				w.WriteHeader(422)
				if n == 1 {
					field := map[string]string{"openai-responses": "input_video_reference", "openai": "video_url", "gemini": "video", "gemini-interactions": "video"}[protocol]
					fmt.Fprintf(w, `{"error":{"type":"invalid_request_error","message":"Unsupported content type: %s"}}`, field)
				} else {
					fmt.Fprint(w, `{"error":{"type":"invalid_request_error","message":"Unsupported content type: input_audio"}}`)
				}
			}))
			defer server.Close()
			wire, _ := ProtocolByID(protocol)
			c, err := NewClient(wire, server.URL, "key", DialConfig{MaxAttempts: 1, MaxResponseBytes: 1 << 20})
			if err != nil {
				t.Fatal(err)
			}
			q := &ChatRequest{Model: "test", Messages: []ChatMessage{NewMultiPartMessage("user", []ContentPart{
				{Type: "video", MimeType: "video/mp4", Data: []byte("video")}, {Type: "audio", MimeType: "audio/wav", Data: []byte("audio")},
			})}}
			before := MessagePrefixHash(q.Messages)
			_, err = c.Complete(t.Context(), q)
			if err == nil || !strings.Contains(err.Error(), "input_audio") || posts.Load() != 3 || MessagePrefixHash(q.Messages) != before {
				t.Fatalf("posts=%d, err=%v", posts.Load(), err)
			}
		})
	}
}

func TestModelInputRefusalOnRegisteredProtocols(t *testing.T) {
	wires := map[string]providersim.Wire{
		"openai": providersim.Chat, "openai-responses": providersim.Responses, "codex": providersim.Codex,
		"gemini": providersim.Gemini, "gemini-interactions": providersim.Interactions,
		"anthropic": providersim.Messages, "ollama": providersim.Ollama,
	}
	for _, protocol := range ModelAPIProtocols() {
		id := protocol.Info().ID
		t.Run(id, func(t *testing.T) {
			server := providersim.New(t)
			var posts atomic.Int32
			server.Respond(func(r providersim.Request) providersim.Turn {
				n := posts.Add(1)
				if bytes.Contains(r.Raw, []byte("aW1hZ2U=")) != (n == 1) || !bytes.Contains(r.Raw, []byte("keep this text")) {
					t.Errorf("wrong history on request %d: %.340s", n, r.Raw)
				}
				if n == 1 {
					return providersim.HTTPError(providersim.InvalidRequest).WithFaultMessage("This model does not support images.")
				}
				return providersim.Text("continued")
			})
			p := &Provider{ID: "test", StandardName: id, Model: "fixture", AccountID: t.Name(), APIKey: "key", BaseURL: server.BaseURL(wires[id])}
			client, err := p.Client(WithMaxAttempts(1))
			if err != nil {
				t.Fatal(err)
			}
			request := &ChatRequest{Model: p.Model, Messages: []ChatMessage{NewMultiPartMessage("user", []ContentPart{
				{Type: "text", Text: "keep this text"}, {Type: "image_url", ImageURL: &ImageURL{URL: "data:image/png;base64,aW1hZ2U="}},
			})}}
			hash := MessagePrefixHash(request.Messages)
			for i := range 2 {
				stream, err := client.Stream(t.Context(), request)
				if err != nil {
					t.Fatal(err)
				}
				var answer string
				for err == nil {
					var update StreamUpdate
					update, err = stream.Next()
					answer += update.ContentDelta
				}
				stream.Close()
				if !errors.Is(err, io.EOF) || answer != "continued" || posts.Load() != int32(i+2) || MessagePrefixHash(request.Messages) != hash {
					t.Fatalf("posts=%d answer=%q err=%v", posts.Load(), answer, err)
				}
			}
		})
	}
}

func TestAccountInputEvidenceSurvivesRestartAndRefresh(t *testing.T) {
	path := filepath.Join(t.TempDir(), "catalog.db")
	open := func() *ModelCatalog {
		catalog, err := OpenModelCatalog(path, nil)
		if err != nil {
			t.Fatal(err)
		}
		UseModelCatalog(catalog)
		return catalog
	}
	catalog := open()
	defer func() { _ = catalog.Close() }()
	var calls atomic.Int32
	response := `{"models":[{"slug":"fixture","input_modalities":["text","image"]}]}`
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		if r.Method != "GET" || r.URL.Path != "/backend-api/codex/models" || r.Body != nil && r.Body != http.NoBody {
			t.Errorf("listing must be a body-free GET: %s %s", r.Method, r.URL.Path)
		}
		return &http.Response{Request: r, StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(response))}, nil
	})
	newClient := func(account string) *Client {
		p := codexPlanProvider(t, codexBackendURL+"/codex")
		p.AccountID, p.Model = account, "fixture"
		c, err := p.Client(WithHTTPClient(&http.Client{Transport: transport}))
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	req := &ChatRequest{Model: "fixture", Messages: []ChatMessage{NewMultiPartMessage("user", []ContentPart{
		{Type: "audio", MimeType: "audio/wav", Data: []byte("sample")},
	})}}
	check := func(c *Client, audio bool, lists int32) {
		t.Helper()
		if got := hasInputPart(c.compatibleRequest(t.Context(), req).Messages, "audio"); got != audio || calls.Load() != lists {
			t.Fatalf("audio=%t lists=%d, want %t/%d", got, calls.Load(), audio, lists)
		}
	}
	c := newClient("a")
	check(c, false, 1)
	if err := catalog.Close(); err != nil {
		t.Fatal(err)
	}
	catalog = open()
	c = newClient("a")
	check(c, false, 1)
	response = `{"models":[{"slug":"fixture"}]}`
	check(newClient("b"), true, 2)
	check(c, false, 2)
	if _, err := c.ListModels(t.Context()); err != nil {
		t.Fatal(err)
	}
	check(c, true, 3)
	key := c.featureKey(req.Model)
	key.kind = noAudio
	if _, err := activeLearnedLimits().record(key, 1, time.Hour, nil); err != nil {
		t.Fatal(err)
	}
	response = `{"models":[{"slug":"fixture","input_modalities":["text","audio"]}]}`
	models, err := c.ListModels(t.Context())
	if err != nil || len(models) != 1 || models[0].InputSupport[ModalityAudio] || models[0].InputSupport[ModalityVideo] {
		t.Fatalf("picker should not promise a rejected input: %+v err=%v", models, err)
	}
	check(c, false, 4)
	response = `not a model list`
	offline := newClient("c")
	check(offline, true, 5)
	check(offline, true, 5)
	// The outage marker must not turn a single failed lookup into a
	// permanent exemption from future listing refreshes.
	store := activeLearnedLimits()
	store.mu.Lock()
	store.entries[offline.inputKey(req.Model)] = learnedLimitValue{listedModel, time.Now().Add(-time.Minute)}
	store.mu.Unlock()
	response = `{"models":[{"slug":"fixture","input_modalities":["text"]}]}`
	check(offline, false, 6)
}

func TestPDFHistoryFollowsDestinationWithoutLosingSource(t *testing.T) {
	request := &ChatRequest{Model: "fixture", Messages: []ChatMessage{NewMultiPartMessage("user", []ContentPart{
		{Type: "text", Text: "before"}, {Type: "document", MimeType: "application/pdf", Data: []byte("document")},
		{Type: "text", Text: "after"},
	})}}
	hash := MessagePrefixHash(request.Messages)
	for _, protocol := range ModelAPIProtocols() {
		id := protocol.Info().ID
		client, err := NewClient(protocol, "https://example.invalid", "key", DialConfig{})
		if err != nil {
			t.Fatal(err)
		}
		projected := client.compatibleRequest(t.Context(), request)
		if hasInputPart(projected.Messages, "document") != (id != "ollama") {
			t.Fatalf("%s: wrong native PDF support", id)
		}
		if id != "ollama" {
			kind, _ := rejectedFeature(id, projected, &StatusError{StatusCode: 400, Message: "This model does not support PDFs."})
			if kind != noPDF {
				t.Fatalf("%s: PDF rejection not recognized", id)
			}
			projected = client.projectFeatures(t.Context(), projected, kind)
		}
		parts := projected.Messages[0].Content.Parts()
		if len(parts) != 3 || parts[0].Text != "before" || !strings.Contains(parts[1].Text, "PDF") ||
			parts[2].Text != "after" || projected.omittedInputs&CapPDF == 0 || MessagePrefixHash(request.Messages) != hash {
			t.Fatalf("%s: PDF evidence lost or out of order", id)
		}
	}
}

func TestCompactionMediaSelectionIsRequestLocal(t *testing.T) {
	recording := ContentPart{Type: "video", MimeType: "video/mp4", Data: []byte("recording")}
	photo := ContentPart{Type: "image_url", ImageURL: &ImageURL{URL: testPNGDataURL()}}
	messages := []ChatMessage{NewMultiPartMessage("user", []ContentPart{
		{Type: "text", Text: "before"}, recording, {Type: "text", Text: "after"},
	})}
	source := MessagePrefixHash(messages)
	for _, tt := range []struct {
		name         string
		inputs       []string
		image, audio bool
	}{
		{"text only", []string{}, false, false},
		{"image only", []string{"image"}, true, false},
		{"audio only", []string{"audio"}, false, true},
		{"unknown", nil, true, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := &Provider{StandardName: "openai-responses", Model: "same-model", BaseURL: "https://example.invalid", AccountID: t.Name()}
			p.SetInputModalities(tt.inputs)
			preview := func(_ context.Context, mime string, _ []byte) (string, []ContentPart, error) {
				if mime == "audio/wav" {
					return "waveform", []ContentPart{photo}, nil
				}
				return "sample", []ContentPart{photo, {Type: "audio", MimeType: "audio/wav", Data: []byte("sound")}}, nil
			}
			c, err := p.Client(WithMediaSource(messages, preview, nil))
			if err != nil {
				t.Fatal(err)
			}
			req := &ChatRequest{Model: p.Model, Messages: messages, ToolChoice: "none"}
			projected := c.compatibleRequest(t.Context(), req)
			body, err := p.Protocol().EncodeRequest(projected)
			if err != nil || bytes.Contains(body, []byte("video_read")) || bytes.Contains(body, []byte("input_video_reference")) ||
				bytes.Contains(body, []byte("input_image")) != tt.image || bytes.Contains(body, []byte("input_audio")) != tt.audio ||
				!bytes.Contains(body, []byte("sample")) || MessagePrefixHash(messages) != source {
				t.Fatalf("wrong checkpoint input: %s (%v)", body, err)
			}
			req.ToolChoice, req.Model = nil, "another-model"
			if !hasVideo(c.compatibleRequest(t.Context(), req).Messages) {
				t.Fatal("writer restriction leaked to another model")
			}
		})
	}
}

func TestMixedCheckpointOnMessagesAndOllama(t *testing.T) {
	photo := ContentPart{Type: "image_url", ImageURL: &ImageURL{URL: testPNGDataURL()}}
	messages := []ChatMessage{NewMultiPartMessage("user", []ContentPart{
		{Type: "text", Text: "remember the memo"}, photo,
		{Type: "document", MimeType: "application/pdf", Data: []byte("document")},
		{Type: "audio", MimeType: "audio/wav", Data: []byte("spoken")},
		{Type: "video", MimeType: "video/mp4", Data: []byte("movie")},
	})}
	source := MessagePrefixHash(messages)
	for _, tt := range []struct {
		wire   string
		inputs []string
		images int
		pdf    bool
	}{
		{"anthropic", []string{"image", "pdf"}, 3, true},
		{"ollama", []string{"image"}, 3, false},
		{"ollama", []string{}, 0, false},
	} {
		p := &Provider{StandardName: tt.wire, Model: "writer", BaseURL: "https://example.invalid"}
		p.SetInputModalities(tt.inputs)
		preview := func(_ context.Context, mime string, _ []byte) (string, []ContentPart, error) {
			return mime + " preview", []ContentPart{photo}, nil
		}
		c, err := p.Client(WithMediaSource(messages, preview, nil))
		if err != nil {
			t.Fatal(err)
		}
		req := c.compatibleRequest(t.Context(), &ChatRequest{Model: p.Model, Messages: messages, ToolChoice: "none"})
		body, err := p.Protocol().EncodeRequest(req)
		if err != nil {
			t.Fatal(err)
		}
		_, png, _ := strings.Cut(photo.ImageURL.URL, ",")
		if bytes.Count(body, []byte(png)) != tt.images || bytes.Contains(body, []byte("application/pdf")) != tt.pdf ||
			!bytes.Contains(body, []byte("audio/wav preview")) || !bytes.Contains(body, []byte("video/mp4 preview")) ||
			!bytes.Contains(body, []byte("remember the memo")) || MessagePrefixHash(messages) != source {
			t.Fatalf("%s %v: wrong media or changed history: %s", tt.wire, tt.inputs, body)
		}
	}
}

func TestModelInputRejectionRequiresMatchingEvidence(t *testing.T) {
	const message = "Audio input is not supported by this model."
	clip := ContentPart{Type: "audio", MimeType: "audio/wav", Data: []byte("wave")}
	req := &ChatRequest{Messages: []ChatMessage{NewMultiPartMessage("user", []ContentPart{clip})}}
	for _, tc := range []struct {
		err  error
		want LearnedLimit
	}{
		{&APIError{Message: message, Param: "input", Code: "invalid_value", Type: "invalid_request_error"}, noAudio},
		{&StatusError{Message: message, StatusCode: 400, Param: "input[0].content[1]"}, noAudio},
		{&StatusError{Message: message, StatusCode: 400, Param: "temperature"}, ""},
		{&StatusError{Message: message, StatusCode: 400, Code: "insufficient_quota"}, ""},
		{&StatusError{Message: message, StatusCode: 403}, ""},
		{&StatusError{Message: "Invalid data: " + message, StatusCode: 400}, ""},
		{&StatusError{Message: "Audio format is not supported by this model.", StatusCode: 400}, ""},
		{&StatusError{Message: "Image input is not supported by this model.", StatusCode: 400}, ""},
	} {
		if got, _ := rejectedFeature("codex", req, tc.err); got != tc.want || IsContextWindowExceeded(tc.err) {
			t.Errorf("%v classified as %q, want %q and no overflow", tc.err, got, tc.want)
		}
	}
}

func TestOllamaWriterRespectsTagsAndTaggedRefusal(t *testing.T) {
	const id = "61934bc4-144e-4887-bc9f-b2cff8ca8c97"
	const reason = `{"error":"this model does not support image input (ref: ` + id + `)"}`
	image := NewMultiPartMessage("user", []ContentPart{
		{Type: "text", Text: "remember the memo"}, {Type: "image_url", ImageURL: &ImageURL{URL: testPNGDataURL()}},
	})
	q := &ChatRequest{Model: "writer", Messages: []ChatMessage{image}, ToolChoice: "none"}
	for _, listed := range []bool{false, true} {
		t.Run(fmt.Sprint("listed=", listed), func(t *testing.T) {
			var posts atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/tags" {
					fmt.Fprint(w, `{"models":[{"name":"writer","capabilities":["completion","tools"]}]}`)
					return
				}
				body, _ := io.ReadAll(r.Body)
				if posts.Add(1) == 1 && !listed {
					if !bytes.Contains(body, []byte(`"images"`)) {
						t.Error("the unlisted writer never saw the original image")
					}
					w.Header().Set("X-Request-ID", id)
					w.WriteHeader(400)
					fmt.Fprint(w, reason)
					return
				}
				if bytes.Contains(body, []byte(`"images"`)) || !bytes.Contains(body, []byte("Native image input is unavailable")) ||
					!bytes.Contains(body, []byte("remember the memo")) {
					t.Error("unexpected text-only projection")
				}
				w.Header().Set("Content-Type", "application/x-ndjson")
				fmt.Fprintln(w, `{"model":"writer","message":{"role":"assistant","content":"ok"},"done":true}`)
			}))
			defer server.Close()
			p := &Provider{StandardName: "ollama", BaseURL: server.URL, AccountID: t.Name(), Model: q.Model}
			c, err := p.Client(WithMaxAttempts(1))
			if err != nil {
				t.Fatal(err)
			}
			if listed {
				if _, err := c.ListModels(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			stream, err := c.Stream(t.Context(), q)
			if err != nil {
				t.Fatal(err)
			}
			defer stream.Close()
			result, err := stream.Next()
			want := int32(2)
			if listed {
				want = 1
			}
			if err != nil || result.ContentDelta != "ok" || posts.Load() != want || !q.Messages[0].Content.HasImage() {
				t.Fatalf("posts=%d, answer=%q, err=%v", posts.Load(), result.ContentDelta, err)
			}
		})
	}
	status := readStatusError(&http.Response{StatusCode: 400, Header: http.Header{"X-Request-Id": {"different"}}, Body: io.NopCloser(strings.NewReader(reason))}, 4096)
	if kind, _ := rejectedFeature("ollama", q, status); kind != "" {
		t.Fatal("unmatched diagnostic text became an input verdict")
	}
}

func TestUndeclaredTextOnlyWriterAdaptsOnce(t *testing.T) {
	p := &Provider{StandardName: "openai", BaseURL: "https://example.invalid", Model: "unknown", AccountID: t.TempDir()}
	c, err := p.Client()
	if err != nil {
		t.Fatal(err)
	}
	q := &ChatRequest{Model: p.Model, ToolChoice: "none", Messages: []ChatMessage{NewMultiPartMessage("user", []ContentPart{
		{Type: "document", MimeType: "application/pdf", Data: []byte("document")},
		{Type: "text", Text: "keep me"},
		{Type: "audio", MimeType: "audio/wav", Data: []byte("wave")},
	})}}
	before := c.compatibleRequest(t.Context(), q)
	if !hasInputPart(before.Messages, "document") || !hasInputPart(before.Messages, "audio") {
		t.Fatal("an unknown selection was treated as text only")
	}
	const reason = "Only plain text messages are allowed here."
	for _, invalid := range []*StatusError{
		{StatusCode: 400, Message: reason, Param: "output"},
		{StatusCode: 400, Message: reason, Code: "insufficient_quota"},
		{StatusCode: 400, Message: "Unsupported tool type: file"},
		{StatusCode: 400, Message: "Invalid value: file"},
	} {
		if kind, _ := rejectedFeature("openai", before, invalid); kind != "" {
			t.Errorf("unrelated error disabled media: %v", invalid)
		}
	}
	file := &StatusError{StatusCode: 400, Message: "Unsupported content type: file", Param: "messages"}
	if kind, _ := rejectedFeature("openai", before, file); kind != noPDF {
		t.Fatalf("file rejection = %q", kind)
	}
	denied := &StatusError{StatusCode: 400, Message: reason, Param: "messages"}
	after, _, ok := c.adaptRejected(t.Context(), before, nil, denied, 0, nil)
	if !ok || !after.Messages[0].Content.IsText() || !strings.Contains(after.Messages[0].ContentString(), "keep me") ||
		!hasInputPart(q.Messages, "document") || !hasInputPart(q.Messages, "audio") {
		t.Fatal("text-only reply lost input or changed the source")
	}
	for _, reason := range []error{denied, file} {
		if _, _, again := c.adaptRejected(t.Context(), after, nil, reason, 1, nil); again {
			t.Fatal("repeated rejection authorized another change")
		}
	}
	if !c.compatibleRequest(t.Context(), q).Messages[0].Content.IsText() {
		t.Fatal("next request forgot the writer's text-only restriction")
	}
	other := &Provider{StandardName: "openai", BaseURL: p.BaseURL, Model: p.Model, AccountID: t.TempDir()}
	main, err := other.Client()
	if err != nil {
		t.Fatal(err)
	}
	if got := main.compatibleRequest(t.Context(), q); !hasInputPart(got.Messages, "document") || !hasInputPart(got.Messages, "audio") {
		t.Fatal("writer refusal suppressed the main account's original media")
	}
}

func TestCodexInputProjectionIncludesDerivedMedia(t *testing.T) {
	// A video preview adds WAV audio; projecting the WAV adds a waveform.
	// Both derived parts must obey the same limits as original attachments.
	preview := func(_ context.Context, mime string, _ []byte) (string, []ContentPart, error) {
		parts := []ContentPart{{Type: "image_url", ImageURL: &ImageURL{URL: "https://example.invalid/preview.png"}}}
		if mime == "video/mp4" {
			parts = append(parts, ContentPart{Type: "audio", MimeType: "audio/wav", Data: []byte("soundtrack")})
		}
		return "preview", parts, nil
	}
	q := &ChatRequest{Model: "same-id", Messages: []ChatMessage{NewMultiPartMessage("user", []ContentPart{
		{Type: "text", Text: "before"}, {Type: "video", MimeType: "video/mp4", Data: []byte("movie")},
		{Type: "image_url", ImageURL: &ImageURL{URL: "https://example.invalid/source.png"}}, {Type: "text", Text: "after"},
	})}}
	hash := MessagePrefixHash(q.Messages)
	p := codexPlanProvider(t, "https://example.invalid/codex")
	p.AccountID = t.Name()
	c, err := p.Client(WithMediaSource(q.Messages, preview, nil), WithLocalVideoReads(func(ContentPart) bool { return true }))
	if err != nil {
		t.Fatal(err)
	}
	want := c.compatibleRequest(t.Context(), q)
	if !hasInputPart(want.Messages, "audio") || !want.videoDelivery.LocalReads {
		t.Fatal("original route did not offer soundtrack and frame reads")
	}
	for _, model := range []struct {
		inputs        string
		audio, images bool
	}{
		{`["text"]`, false, false}, {`["text","image"]`, false, true}, {`["text","image","audio"]`, true, true}, {`null`, true, true},
	} {
		page, err := (&CodexStandard{}).DecodeModelsPage([]byte(`{"models":[{"slug":"same-id","input_modalities":` + model.inputs + `}]}`))
		if err != nil {
			t.Fatal(err)
		}
		if err := c.rememberInputs(t.Context(), page.Models); err != nil {
			t.Fatal(err)
		}
		next := c.compatibleRequest(t.Context(), q)
		if hasInputPart(next.Messages, "audio") != model.audio || hasInputPart(next.Messages, "image_url") != model.images ||
			next.videoDelivery.LocalReads != model.images || MessagePrefixHash(q.Messages) != hash {
			t.Errorf("bad projection after roster update: %s", model.inputs)
		}
		other := *c
		other.tierScope += "/other-account"
		if MessagePrefixHash(other.compatibleRequest(t.Context(), q).Messages) != MessagePrefixHash(want.Messages) {
			t.Error("roster leaked to another account")
		}
	}
	// A stale roster must converge to the same request as advance knowledge,
	// even when the provider rejects generated audio and images in succession.
	noSound := c.projectFeatures(t.Context(), want, noAudio)
	noPixels := c.projectFeatures(t.Context(), noSound, noImage)
	if noPixels.videoDelivery.LocalReads || hasInputPart(noPixels.Messages, "audio") || hasInputPart(noPixels.Messages, "image_url") ||
		len(noPixels.Tools) != 0 {
		t.Error("rejected images left the frame reader or media in the outgoing request")
	}
}

func TestVideoToolAdaptationRequiresUnambiguousPreOutputRejection(t *testing.T) {
	const unsupported = `{"error":{"type":"invalid_request_error","message":"Unsupported tool type: video_read"}}`
	for _, tc := range []struct {
		name                   string
		status                 int
		body                   string
		veto, partial, recover bool
	}{
		{"stream", 200, unsupported, false, false, true},
		{"after output", 200, unsupported, false, true, false},
		{"stream veto", 200, unsupported, true, false, false},
		{"http veto", 400, unsupported, true, false, false},
		{"auth", 403, unsupported, false, false, false},
		{"quota", 400, `{"error":{"code":"insufficient_quota","message":"Unsupported tool type: video_read"}}`, false, false, false},
		{"other feature", 400, `{"detail":"Unsupported tool type: video_read_extra"}`, false, false, false},
		{"format", 400, `{"detail":"Invalid value: video/mp4"}`, false, false, false},
		{"wrong field", 400, `{"error":{"param":"temperature","message":"Unsupported tool type: video_read"}}`, false, false, false},
		{"echo", 400, `{"detail":"Invalid text: Unsupported tool type: video_read"}`, false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var posts atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				if posts.Add(1) > 1 {
					if bytes.Contains(b, []byte("video_read")) || bytes.Contains(b, []byte("input_video_reference")) {
						t.Error("replayed native video")
					}
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[]}}\n\n")
					return
				}
				if tc.veto {
					w.Header().Set("x-should-retry", "false")
				}
				if tc.status != 200 {
					w.WriteHeader(tc.status)
					fmt.Fprint(w, tc.body)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				if tc.partial {
					fmt.Fprint(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"started\"}\n\n")
				}
				fmt.Fprintf(w, "data: %s\n\n", tc.body)
			}))
			defer server.Close()
			p := FromPreset("openai", "key", server.URL)
			client, err := p.Client(WithMaxAttempts(1))
			if err != nil {
				t.Fatal(err)
			}
			q := &ChatRequest{Model: "video-test", Messages: []ChatMessage{NewMultiPartMessage("user", []ContentPart{{Type: "video", MimeType: "video/mp4", Data: []byte("video")}})}}
			s, err := client.Stream(t.Context(), q)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			var output string
			for err == nil {
				var u StreamUpdate
				u, err = s.Next()
				output += u.ContentDelta
			}
			if errors.Is(err, io.EOF) != tc.recover || (posts.Load() == 2) != tc.recover || (output == "started") != tc.partial {
				t.Fatalf("posts=%d, output=%q, err=%v", posts.Load(), output, err)
			}
			if hasVideo(client.compatibleRequest(t.Context(), q).Messages) == tc.recover {
				t.Fatal("wrong feature learned")
			}
			p.AccountID = "another-account"
			other, err := p.Client()
			if err != nil || !hasVideo(other.compatibleRequest(t.Context(), q).Messages) {
				t.Fatal("one proxy rejection disabled video for a different account")
			}
		})
	}
}

func TestUnsupportedCustomToolUsesFunctionWithoutChangingHistory(t *testing.T) {
	var posts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if posts.Add(1) == 1 {
			w.WriteHeader(400)
			fmt.Fprint(w, `{"detail":"Unsupported tool type: custom"}`)
			return
		}
		if bytes.Contains(b, []byte(`"custom`)) || !bytes.Contains(b, []byte(`"name":"apply_patch"`)) ||
			!bytes.Contains(b, []byte(`"type":"function_call_output"`)) || !bytes.Contains(b, []byte("Begin Patch")) {
			t.Errorf("wrong custom projection: %.500s", b)
		}
		fmt.Fprint(w, `{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"done"}]}]}`)
	}))
	defer server.Close()
	c, err := FromPreset("openai", "key", server.URL).Client(WithMaxAttempts(1))
	if err != nil {
		t.Fatal(err)
	}
	req := &ChatRequest{Model: "test", Tools: []ToolDef{{Type: "custom", Function: FunctionDef{Name: "apply_patch"}}}, Messages: []ChatMessage{
		{Role: "assistant", ToolCalls: []ToolCall{{ID: "c", Type: "custom", Function: FunctionCall{Name: "apply_patch", Arguments: customPatch}}}},
		{Role: "tool", ToolCallID: "c", Content: "patch applied"},
	}}
	before := MessagePrefixHash(req.Messages)
	for range 2 {
		if _, err := c.Complete(t.Context(), req); err != nil {
			t.Fatal(err)
		}
	}
	if posts.Load() != 3 || req.Tools[0].Type != "custom" || MessagePrefixHash(req.Messages) != before {
		t.Fatal("fallback not learned or changed history")
	}
}

func TestVideoRejectionReseedsStoredContextAcrossRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "model-catalog.db")
	open := func() *ModelCatalog {
		catalog, err := OpenModelCatalog(path, nil)
		if err != nil {
			t.Fatal(err)
		}
		UseModelCatalog(catalog)
		return catalog
	}
	catalog := open()
	defer func() { _ = catalog.Close() }()
	var posts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		switch posts.Add(1) {
		case 1:
			if !bytes.Contains(b, []byte(`"previous_response_id":"old"`)) || !bytes.Contains(b, []byte(`"type":"video_read"`)) {
				t.Error("original delta not used")
			}
			w.WriteHeader(400)
			fmt.Fprint(w, `{"detail":"Unsupported tool type: video_read"}`)
			return
		case 2:
			if bytes.Contains(b, []byte("previous_response_id")) || bytes.Contains(b, []byte("video_read")) || !bytes.Contains(b, []byte("unavailable")) || !bytes.Contains(b, []byte("first question")) {
				t.Errorf("incomplete replacement: %.350s", b)
			}
		case 3:
			if !bytes.Contains(b, []byte(`"previous_response_id":"fresh"`)) || bytes.Contains(b, []byte("video_read")) || bytes.Contains(b, []byte("first question")) {
				t.Errorf("lost warm preview prefix: %.350s", b)
			}
		default:
			t.Error("retried the rejected tool")
		}
		fmt.Fprint(w, `{"id":"fresh","store":true,"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}]}`)
	}))
	defer server.Close()
	p := FromPreset("openai", "key", server.URL)
	p.Model = "video-model"
	q := &ChatRequest{Model: p.Model, ResponseContinuationScope: p.ResponseContinuationScope(p.Model), Messages: []ChatMessage{NewMultiPartMessage("user", []ContentPart{{Type: "text", Text: "first question"}, {Type: "video", MimeType: "video/mp4", Data: []byte("source")}})}}
	ProveChain(q.ResponseContinuationScope, true)
	first := NewTextMessage("assistant", "first answer")
	BindResponseReference(&first, &ResponseReference{ID: "old", Scope: q.ResponseContinuationScope, InputHash: MessagePrefixHash(q.Messages)})
	q.Messages = append(q.Messages, first, NewTextMessage("user", "second question"))
	send := func() ChatMessage {
		client, err := p.Client(WithMaxAttempts(1))
		if err != nil {
			t.Fatal(err)
		}
		result, err := client.Complete(t.Context(), q)
		if err != nil || len(result.Choices) != 1 {
			t.Fatal(err)
		}
		return result.Choices[0].Message
	}
	second := send()
	if err := catalog.Close(); err != nil {
		t.Fatal(err)
	}
	catalog = open()
	q.Messages = append(q.Messages, second, NewTextMessage("user", "third question"))
	send()
	if posts.Load() != 3 || !hasVideo(q.Messages) {
		t.Fatal("history changed or replay count wrong")
	}
}
