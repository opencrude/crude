package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"crude/agent/provider"
	"crude/agent/session"
	"crude/agent/tools"
	"crude/agent/turnloop"
	"crude/internal/logger"
	"crude/internal/network"
	"crude/types/conversation"
	"crude/types/setting"
)

func liveMediaProvider(t *testing.T) *provider.Provider {
	t.Helper()
	path := os.Getenv("CRUDE_MEDIA_CONFIG")
	if path == "" {
		t.Skip("requires an explicit live account")
	}
	source, err := loadFileConfigFrom(path)
	if !filepath.IsAbs(path) || err != nil {
		t.Fatal("cannot read live configuration")
	}
	account, ok := source.Accounts[os.Getenv("CRUDE_MEDIA_ACCOUNT")]
	model := os.Getenv("CRUDE_MEDIA_MODEL")
	if !ok || model == "" || !strings.HasPrefix(account.Connection.ProviderURL, "https://") {
		t.Fatal("select an HTTPS account and model")
	}
	if provider.IsCodexAccount(account) {
		if account.Connection.ProviderURL != provider.DefaultTemplates()["chatgpt"].ProviderURL || account.OAuth == nil || account.OAuth.ExpiresAt <= time.Now().Add(time.Minute).Unix() {
			t.Fatal("sign in on the official Codex endpoint")
		}
		account.OAuth.RefreshToken = ""
	} else if account.Connection.APIStandard != "openai-responses" || account.APIKey == "" || account.OAuth != nil {
		t.Fatal("select a Responses or Codex account")
	}
	if source.Network != nil {
		old := network.Current()
		t.Cleanup(func() { _ = network.ConfigureDefault(old) })
		if network.ConfigureDefault(*source.Network) != nil {
			t.Fatal("invalid network settings")
		}
	}
	cfg := session.Config{Accounts: map[string]provider.Account{account.ID: account}}
	p, err := cfg.ConnectionProvider(account.ID)
	if err != nil {
		t.Fatal("cannot bind selected account")
	}
	p.Model = model
	return p
}

// TestLiveAudioHandoff replays one immutable synthetic tool result to a
// destination without audio, then returns to the original audio model.
func TestLiveAudioHandoff(t *testing.T) {
	p := liveMediaProvider(t)
	target := os.Getenv("CRUDE_MEDIA_DESTINATION")
	if target == "" || target == p.Model {
		t.Skip("select a different destination without audio input")
	}
	original := p.Model
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	file := filepath.Join(t.TempDir(), "sample.wav")
	if err := exec.CommandContext(ctx, "ffmpeg", "-loglevel", "error", "-f", "lavfi", "-i", "flite=text='purple elephant':voice=slt", "-ar", "16000", file).Run(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	history := []provider.ChatMessage{
		provider.NewTextMessage("user", "Read the sample. Remember the label maple-27."),
		{Role: "assistant", ToolCalls: []provider.ToolCall{{Type: "function", ID: "call_wav", Function: provider.FunctionCall{Name: "read_file", Arguments: `{"path":"sample.wav"}`}}}},
		{Role: "tool", ToolCallID: "call_wav", Content: provider.PartsContent([]provider.ContentPart{{Type: "text", Text: "Sample"}, {Type: "audio", MimeType: "audio/wav", Data: data}})},
		{Role: "assistant", ReplayScope: p.ReplayScope(), ReplayAccount: p.AccountID, ReplaySourceModel: original, Content: provider.TextContent("I read the sample.")},
	}
	lg, err := logger.New(logger.Options{HomeDir: t.TempDir(), SessionID: "live-handoff"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lg.Close() }()
	for i, model := range []string{target, target, original} {
		p.Model = model
		a := turnloop.NewAgent(p, model, lg)
		a.MaxRetries = 1
		a.ModelSwitchContext = func() setting.ModelSwitchMode { return setting.ModelSwitchKeep }
		a.MediaReadPolicy = &tools.MediaReadPolicy{Model: model, Standard: p.ProtocolID(), Modalities: []string{"image", "audio"}}
		a.FilteredTools = []tools.ToolDef{}
		prompt, want := "What label did I ask you to remember? Reply only with the label.", "maple-27"
		if model == original {
			prompt, want = "Transcribe the two spoken words in the sample. Reply only with those words.", "purple elephant"
		}
		history = append(history, provider.NewTextMessage("user", prompt))
		retries, notices := 0, 0
		a.Run(ctx, history, "Answer briefly.", func(e turnloop.AgentEvent) {
			switch e.Type {
			case "retry":
				retries++
			case "attachment_excluded":
				notices++
			case "tool_call", "context_compaction_started", "context_compacted", "context_compaction_failed":
				t.Errorf("unexpected %s", e.Type)
			}
		}, nil, "live-handoff", nil)
		// Sessions resume the active context, not the archive with its
		// already-prepended system message.
		history = a.ActiveContext()
		if len(history) == 0 || a.RunFailure() != nil {
			t.Fatalf("handoff to %s failed: %T", model, a.RunFailure())
		}
		got := strings.ToLower(history[len(history)-1].ContentString())
		t.Logf("%s %s: retries=%d notices=%d answer=%.90q", p.ProtocolID(), model, retries, notices, got)
		if !strings.Contains(got, want) || (notices == 1) != (i == 0) || notices > 1 || retries > 1 || i != 0 && retries != 0 {
			t.Fatal("handoff lost context, repeated recovery or failed to restore audio")
		}
	}
}

// TestLiveVideoInterval puts both the flash and speech outside the overview.
func TestLiveVideoInterval(t *testing.T) {
	const prompt = `Inspect display.mp4 with read_file. Check its metadata. There may be a short flash near 7.2 seconds. Inspect frames from 7.18 to 7.32 at 50 fps, resized to 320x180. Listen to the audio from 6.3 to 8.8 seconds. Report the background and flash colors, the start and exclusive end times in milliseconds, and the two spoken words.`
	testLiveRecording(t, prompt, true, false)
}

// TestLiveVideoDiscovery gives no timing, color or frame-rate hint.
func TestLiveVideoDiscovery(t *testing.T) {
	const prompt = `Check display.mp4 for flicker. Verify any brief change against the source frames. Report the background and flash colors, the start and exclusive end times in milliseconds, and the two spoken words.`
	testLiveRecording(t, prompt, false, false)
}

// TestLiveCodexVideoApp exercises the separate hosted app, not Responses
// video_read. The only possible upload is the generated test clip.
func TestLiveCodexVideoApp(t *testing.T) {
	if os.Getenv("CRUDE_MEDIA_SYNTHETIC_UPLOAD") != "1" {
		t.Skip("requires explicit opt-in to a synthetic video upload")
	}
	const prompt = `Read display.mp4. Use the hosted Codex Video Understanding app, not the local decoder, for metadata, frames and audio. Inspect 7.18 to 7.32 seconds at 50 fps, resized to 320x180. Listen from 6.3 to 8.8 seconds. Report the background and flash colors, the start and exclusive end times in milliseconds and the two spoken words. If the hosted app is unavailable, stop.`
	testLiveRecording(t, prompt, true, true)
}

// The only allowed file read is a generated fixture. Delete it immediately
// after the read so subsequent tool calls can only use the captured bytes.
func testLiveRecording(t *testing.T, prompt string, late, hosted bool) {
	t.Helper()
	p := liveMediaProvider(t)
	if hosted && (p.ProtocolID() != "codex" || p.BaseURL != provider.DefaultTemplates()["chatgpt"].ProviderURL) {
		t.Fatal("select the official ChatGPT connection")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Second)
	defer cancel()
	clip := filepath.Join(t.TempDir(), "display.mp4")
	source := "color=blue:size=1280x720:duration=3:rate=50"
	audio := "flite=text='orange bicycle':voice=slt"
	flash := "between(n,11,13)"
	onset, end := "220", "280"
	if late {
		source = "color=blue:size=1280x720:duration=9:rate=50"
		audio += ",adelay=6500:all=1"
		flash = "between(n,361,363)"
		onset, end = "7220", "7280"
	}
	if out, err := exec.CommandContext(ctx, "ffmpeg", "-loglevel", "error",
		"-f", "lavfi", "-i", source, "-f", "lavfi", "-i", audio,
		"-vf", "drawbox=x=200:y=100:w=800:h=500:color=red:t=fill:enable='"+flash+"'",
		"-threads", "2", "-movflags", "+faststart", clip).CombinedOutput(); err != nil {
		t.Fatalf("fixture: %v %.180s", err, out)
	}
	lg, err := logger.New(logger.Options{HomeDir: t.TempDir(), SessionID: "live-video"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lg.Close() }()
	a := turnloop.NewAgent(p, p.Model, lg)
	a.MaxRetries = 1
	a.MediaReadPolicy = &tools.MediaReadPolicy{Model: p.Model, Standard: p.ProtocolID(), Modalities: []string{"video", "image", "audio"}}
	a.FilteredTools = turnloop.FilterToolsForModel(tools.AgentTools, []string{"read_file"}, nil, "", false, p.Model)
	a.ToolFn = func(ctx context.Context, name string, params map[string]any) (tools.ToolResult, error) {
		if name != "read_file" || params["path"] != "display.mp4" {
			return tools.ToolResult{}, errors.New("only display.mp4 is available")
		}
		result := tools.ExecuteWithJSONOptions(name, map[string]any{"path": clip}, nil, nil, false, lg, ctx, &tools.ToolOptions{Media: a.MediaReadPolicy})
		result.Content = "display.mp4"
		return result, os.Remove(clip)
	}
	var responses chan conversation.BlockResponse
	if hosted {
		responses = make(chan conversation.BlockResponse, 1)
	}
	approvals := 0
	result := a.Run(ctx, []provider.ChatMessage{provider.NewTextMessage("user", prompt)}, "Inspect the supplied video with the available tools. Answer briefly.", func(event turnloop.AgentEvent) {
		if event.Type == "attachment_excluded" {
			t.Log(event.Data)
		}
		if hosted && event.Type == "blocking" {
			data, _ := event.Data.(map[string]any)
			questions, _ := data["questions_json"].(string)
			id, _ := data["block_id"].(string)
			if approvals != 0 || !strings.Contains(questions, "display.mp4") || !strings.Contains(questions, "Upload to OpenAI") || id == "" {
				t.Error("unexpected upload request")
				cancel()
				return
			}
			approvals++
			responses <- conversation.BlockResponse{RequestID: id, Outcome: conversation.BlockAnswered, HumanAnswers: [4]string{"Upload to OpenAI"}}
		}
	}, responses, "live-video", nil)
	if hosted && approvals != 1 {
		t.Errorf("expected one explicit upload choice, got %d", approvals)
	}
	var answer string
	var frames, sounds int
	reads := map[string]provider.VideoRequest{}
	var exactInterval bool
	for _, msg := range result {
		if msg.Role == "assistant" {
			answer = strings.ToLower(msg.ContentString())
		}
		for _, call := range msg.ToolCalls {
			if call.Function.Name == "read_file" {
				t.Log("model requested the recording")
			}
			if call.Function.Name == "video_read" || call.IsVideoRead() {
				var r provider.VideoRequest
				if err := json.Unmarshal([]byte(call.Function.Arguments), &r); err != nil {
					t.Fatal(err)
				}
				t.Logf("%s %s %s %.3f..%.3f %g fps %v", call.Type, r.Source, r.Action, r.Start, r.End, r.Frames.FPS, r.Modalities)
				reads[call.ID] = r
			}
		}
		if r, ok := reads[msg.ToolCallID]; msg.Role == "tool" && ok {
			if msg.ToolError {
				t.Logf("interval error: %.160s", msg.ContentString())
			}
			if hosted && !strings.Contains(msg.DisplayContent, "Codex Video Understanding") {
				t.Errorf("hosted read failed or used a local substitute: %.150s", msg.DisplayContent)
			}
			before := frames
			for _, part := range msg.Content.Parts() {
				switch part.Type {
				case "image_url":
					frames++
				case "audio":
					sounds++
				}
			}
			if r.Start == 7.18 && r.End == 7.32 && r.Frames.FPS == 50 && frames-before == 7 {
				exactInterval = true
			}
		}
	}
	t.Logf("%s: %d frames, %d sound clips, answer %.300q", p.ProtocolID(), frames, sounds, answer)
	if ctx.Err() != nil || a.RunFailure() != nil || frames == 0 || late && (!exactInterval || sounds == 0) {
		t.Fatalf("incomplete interval inspection, context=%v run=%T", ctx.Err(), a.RunFailure())
	}
	answer = strings.ReplaceAll(answer, ",", "")
	for _, want := range []string{"blue", "red", onset, end, "orange bicycle"} {
		if !strings.Contains(answer, want) {
			t.Errorf("missing %s from the interval result", want)
		}
	}
}

// TestLiveResponsesMediaFeatures compares a function name with a native
// tool type on an explicitly selected route. Never rotate credentials, run
// returned functions, upload a user's file or log request bodies.
func TestLiveResponsesMediaFeatures(t *testing.T) {
	p := liveMediaProvider(t)
	model := p.Model
	p.SetProtocolSettings(&provider.ProtocolSettings{Store: new(false)})
	clip := filepath.Join(t.TempDir(), "synthetic.mp4")
	if err := exec.CommandContext(t.Context(), "ffmpeg", "-loglevel", "error", "-f", "lavfi", "-i", "color=blue:size=128x72:duration=2:rate=8", "-f", "lavfi", "-i", "flite=text='orange bicycle':voice=slt", "-threads", "1", clip).Run(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(clip)
	if err != nil {
		t.Fatal(err)
	}
	policy := &tools.MediaReadPolicy{Model: model, Standard: p.ProtocolID(), Modalities: []string{"video", "image", "audio"}}
	// Use a screen-sized control for the name/type comparison. The model
	// sometimes misordered the colors of the byte-identical 128 px icon.
	imageURL := liveMediaImageURL(t, 512)
	messages := []provider.ChatMessage{provider.NewTextMessage("system", "Answer the user briefly. Never call a function."), provider.NewMultiPartMessage("user", []provider.ContentPart{
		{Type: "image_url", ImageURL: &provider.ImageURL{URL: imageURL}},
		{Type: "text", Text: "Read these four image quadrants in order: top left, top right, bottom left, bottom right. Reply only with four English color names separated by spaces."},
	})}
	cases := []string{"read_file", "video_read", "native-type", "clip", "audio", "quadrants"}
	for _, kind := range cases {
		t.Run(kind, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 70*time.Second)
			defer cancel()
			q := &provider.ChatRequest{Model: model, Messages: messages}
			extra := map[string]any{"store": false}
			want := "red green blue yellow"
			switch kind {
			case "quadrants":
				// Same image and instruction without a tool declaration.
			case "audio":
				wav := filepath.Join(t.TempDir(), "synthetic.wav")
				if err := exec.CommandContext(ctx, "ffmpeg", "-loglevel", "error", "-f", "lavfi", "-i", "flite=text='purple elephant':voice=slt", "-ar", "16000", wav).Run(); err != nil {
					t.Fatal(err)
				}
				tone, err := os.ReadFile(wav)
				if err != nil {
					t.Fatal(err)
				}
				want = "purple elephant"
				q.Messages = []provider.ChatMessage{messages[0], provider.NewMultiPartMessage("user", []provider.ContentPart{
					{Type: "text", Text: "Transcribe the two spoken words in English. Reply only with the words."},
					{Type: "audio", MimeType: "audio/wav", Data: tone},
				})}
			case "native-type":
				extra["tools"] = []map[string]string{{"type": "video_read", "execution": "client"}}
			case "clip":
				want = "blue orange bicycle"
				q.Messages = []provider.ChatMessage{messages[0], provider.NewTextMessage("user", "What color fills the sampled frames, and what two words are spoken? Reply with the three English words separated by spaces."),
					{Role: "assistant", ToolCalls: []provider.ToolCall{{Type: "function", ID: "call_clip", Function: provider.FunctionCall{Name: "read_file", Arguments: `{"path":"synthetic.mp4"}`}}}},
					{Role: "tool", ToolCallID: "call_clip", Content: provider.PartsContent([]provider.ContentPart{{Type: "text", Text: "Synthetic recording"}, {Type: "video", MimeType: "video/mp4", Data: data}})}}
			default:
				q.Tools = []provider.ToolDef{{Type: "function", Function: provider.FunctionDef{Name: kind, Description: "Read a local sample.", Parameters: []byte(`{"type":"object","properties":{}}`)}}}
			}
			p.SetExtraBody(extra)
			var shapes []string
			c, err := p.Client(provider.WithMaxAttempts(1), provider.WithMediaSource(q.Messages, policy.ReplayPreview, nil), provider.OnRequestEncoded(func(body []byte) {
				if kind != "audio" && kind != "clip" && bytes.Count(body, []byte(imageURL)) != 1 {
					t.Error("request changed or omitted the original PNG")
				}
				if (kind == "read_file" || kind == "video_read") && !bytes.Contains(body, []byte(`"name":"`+kind+`"`)) {
					t.Error("request omitted the function")
				}
				switch {
				case bytes.Contains(body, []byte(`"type":"video_read"`)):
					shapes = append(shapes, "native-type")
				case bytes.Contains(body, []byte("video/mp4 preview")):
					shapes = append(shapes, "preview")
				case bytes.Contains(body, []byte(`"type":"input_audio"`)):
					shapes = append(shapes, "audio")
				case bytes.Contains(body, []byte("audio/wav preview")):
					shapes = append(shapes, "waveform")
				default:
					shapes = append(shapes, "image")
				}
			}))
			if err != nil {
				t.Fatal("client unavailable")
			}
			stream, err := c.Stream(ctx, q)
			if err != nil {
				t.Fatal("request encoding failed")
			}
			defer stream.Close()
			var answer strings.Builder
			for {
				update, err := stream.Next()
				if err == io.EOF {
					break
				}
				if err != nil {
					if status, ok := errors.AsType[*provider.StatusError](err); ok && kind == "native-type" && status.StatusCode == 400 && strings.Contains(status.Message, "Unsupported tool type: video_read") {
						t.Log("HTTP 400: Unsupported tool type: video_read")
						return
					}
					t.Fatalf("%s %v: %s (%T)", kind, shapes, provider.ErrorSummary(err), err)
				}
				if len(update.ToolCalls) > 0 && kind == "clip" && shapes[0] == "native-type" {
					t.Log("provider requested native video data")
					return
				}
				answer.WriteString(update.ContentDelta)
				if update.Done {
					break
				}
			}
			if !strings.Contains(strings.ToLower(answer.String()), want) {
				t.Fatalf("expected %s on %v, got %.160q", want, shapes, answer.String())
			}
			t.Logf("%s %s: %v, recognized %s", p.ProtocolID(), model, shapes, want)
		})
	}
}

func TestLiveOpenRouterToolResultImageSemantics(t *testing.T) {
	if os.Getenv("CRUDE_LIVE_MEDIA") != "1" {
		t.Skip("CRUDE_LIVE_MEDIA=1 not set")
	}
	fileConfig := LoadFileConfig()
	accountID := ""
	if fileConfig.Agents != nil {
		profile := fileConfig.Agents.Profiles[fileConfig.Agents.ActiveProfile]
		accountID = profile.Categories["default"].AccountID
	}
	account, accountOK := fileConfig.Accounts[accountID]
	if !accountOK || account.ProviderID != "openrouter" || account.APIKey == "" {
		t.Skip("OpenRouter credential is not configured")
	}
	model := os.Getenv("CRUDE_LIVE_MEDIA_MODEL")
	standard := account.Connection.APIStandard
	if fileConfig.Agents != nil {
		profile := fileConfig.Agents.Profiles[fileConfig.Agents.ActiveProfile]
		category := profile.Categories["default"]
		if model == "" {
			model = category.Model
		}
	}
	if model == "" {
		t.Skip("main OpenRouter model is not configured")
	}
	if standard == "" {
		standard = "openai"
	}

	template := account.Connection
	p := &provider.Provider{ID: account.ProviderID, APIKey: account.APIKey}
	if err := template.Apply(p); err != nil {
		t.Fatal(err)
	}
	p.Model = model
	if err := p.SetStandardID(standard); err != nil {
		t.Fatal(err)
	}
	lg, err := logger.New(logger.Options{HomeDir: t.TempDir(), SessionID: "live-media"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lg.Close() }()
	a := turnloop.NewAgent(p, model, lg)
	a.MaxRetries = 1

	imageURL := liveMediaImageURL(t, 128)
	messages := []provider.ChatMessage{
		provider.NewTextMessage("user", "Inspect the image returned by read_file and report its layout and colors."),
		{
			Role: "assistant",
			ToolCalls: []provider.ToolCall{{
				ID: "call_live_image", Type: "function",
				Function: provider.FunctionCall{Name: "read_file", Arguments: `{"path":"generated-live-probe.png"}`},
			}},
		},
		{
			Role: "tool", ToolCallID: "call_live_image",
			Content: provider.PartsContent([]provider.ContentPart{
				{Type: "text", Text: "generated-live-probe.png read as image attachment"},
				{Type: "image_url", ImageURL: &provider.ImageURL{URL: imageURL}},
			}),
		},
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	result := a.Run(ctx, messages,
		"Analyze the supplied image directly. It has four solid quadrants. Name the top-left, top-right, bottom-left, and bottom-right colors. Do not call tools.",
		func(turnloop.AgentEvent) {}, nil, "", nil)
	if ctx.Err() != nil {
		t.Fatalf("live media request timed out: %v", ctx.Err())
	}
	var answer string
	for _, message := range result {
		if message.Role == "assistant" && message.Content.String() != "" {
			answer = message.Content.String()
		}
	}
	lower := strings.ToLower(answer)
	for _, required := range []string{"red", "green", "blue", "yellow"} {
		if !strings.Contains(lower, required) {
			t.Fatalf("live model did not inspect image; missing %q in %q", required, answer)
		}
	}
}

func liveMediaImageURL(t *testing.T, size int) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	for y := range size {
		for x := range size {
			var pixel color.RGBA
			switch {
			case x < size/2 && y < size/2:
				pixel = color.RGBA{R: 255, A: 255}
			case x >= size/2 && y < size/2:
				pixel = color.RGBA{G: 255, A: 255}
			case x < size/2 && y >= size/2:
				pixel = color.RGBA{B: 255, A: 255}
			default:
				pixel = color.RGBA{R: 255, G: 255, A: 255}
			}
			img.SetRGBA(x, y, pixel)
		}
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, img); err != nil {
		t.Fatal(err)
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(encoded.Bytes())
}
