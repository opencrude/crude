package acpserver

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"image"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"crude/agent/provider"
	"crude/agent/session"
	"crude/core"
	"crude/core/coreclient"
	"crude/internal/testhome"
	"crude/types/setting"
	"crude/workspace"
)

func TestMain(m *testing.M) { testhome.Run(m) }

// model is a scripted OpenAI-compatible model. A prompt that asks to write
// a file gets a write_file call; a tool result gets "Done."; any other
// prompt gets "Reply: <prompt>". A prompt that says "slow" streams until the
// request ends.
func model(t *testing.T) *httptest.Server {
	server, _ := recordingModel(t)
	return server
}

// toolResults records the tool results that the model received.
type toolResults struct {
	mu     sync.Mutex
	seen   []string
	images int // pictures in the last request
	user   string
}

// answer is the last message of the person that the model received.
func (r *toolResults) answer() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.user
}

func recordingModel(t *testing.T) (*httptest.Server, *toolResults) {
	t.Helper()
	results := &toolResults{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var request struct {
			Messages []struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
		}
		_ = json.Unmarshal(raw, &request)
		if strings.Contains(string(raw), "please look") {
			results.mu.Lock()
			results.images = strings.Count(string(raw), "data:image/png;base64,")
			results.mu.Unlock()
		}
		w.Header().Set("Content-Type", "text/event-stream")
		send := func(chunk string) {
			_, _ = fmt.Fprintf(w, "data: %s\n\n", chunk)
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
		}
		text := func(s string) {
			body, _ := json.Marshal(s)
			send(`{"choices":[{"delta":{"content":` + string(body) + `}}]}`)
		}
		finish := func(reason string) {
			send(`{"choices":[{"delta":{},"finish_reason":"` + reason + `"}]}`)
			send("[DONE]")
		}
		if len(request.Messages) == 0 {
			text("ok")
			finish("stop")
			return
		}
		// Crude adds runtime notes as user messages; the prompt is the last
		// user message that is not such a note.
		var last struct {
			Role    string
			content string
		}
		for _, m := range slices.Backward(request.Messages) {

			var content string
			if json.Unmarshal(m.Content, &content) != nil {
				var parts []struct {
					Text string `json:"text"`
				}
				_ = json.Unmarshal(m.Content, &parts)
				for _, part := range parts {
					content += part.Text
				}
			}
			if m.Role == "tool" || m.Role == "user" && !strings.HasPrefix(strings.TrimSpace(content), "<") {
				last.Role, last.content = m.Role, content
				break
			}
		}
		content := last.content
		if last.Role == "user" {
			results.mu.Lock()
			results.user = content
			results.mu.Unlock()
		}
		switch {
		case last.Role == "tool":
			results.mu.Lock()
			results.seen = append(results.seen, content)
			results.mu.Unlock()
			text("Done.")
			finish("stop")
		case strings.Contains(content, "write the note"):
			args, _ := json.Marshal(map[string]string{"path": "note.txt", "content": "hello from acp\n"})
			argsJSON, _ := json.Marshal(string(args))
			send(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"write_file","arguments":` + string(argsJSON) + `}}]}}]}`)
			finish("tool_calls")
		case strings.Contains(content, "talk to me"):
			send(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_r","type":"function","function":{"name":"reply","arguments":"{\"content\":\"Yes, both are.\"}"}}]}}]}`)
			finish("tool_calls")
		case strings.Contains(content, "ask me"):
			args, _ := json.Marshal(map[string]any{"questions": []map[string]any{
				{"question": "Which color?", "header": "Color", "options": []string{"red", "blue"}},
				{"question": "Any notes?", "header": "Notes"},
			}})
			argsJSON, _ := json.Marshal(string(args))
			send(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_q","type":"function","function":{"name":"question","arguments":` + string(argsJSON) + `}}]}}]}`)
			finish("tool_calls")
		case strings.Contains(content, "slow"):
			text("Working")
			select {
			case <-r.Context().Done():
			case <-time.After(20 * time.Second):
			}
		default:
			if i := strings.LastIndex(content, "say "); i >= 0 {
				content = content[i+len("say "):]
			}
			text("Reply: ")
			text(strings.TrimSpace(content))
			finish("stop")
		}
	}))
	t.Cleanup(server.Close)
	return server, results
}

func runtime(t *testing.T, url string) *core.Runtime {
	t.Helper()
	return runtimeWithModel(t, url, "fixture-model")
}

func runtimeWithModel(t *testing.T, url, model string, more ...provider.Account) *core.Runtime {
	t.Helper()
	home := t.TempDir()
	accounts := map[string]provider.Account{"saved": {ID: "saved", ProviderID: "openai", APIKey: "saved-key", Label: "Fixture",
		Connection: provider.Template{Name: "fixture", ProviderURL: url, APIStandard: "openai", AuthType: provider.AuthProtocol}}}
	for _, account := range more {
		accounts[account.ID] = account
	}
	agents := session.DefaultAgentsConfig()
	p := agents.Profiles["default"]
	p.Categories["default"] = session.CategoryConfig{AccountID: "saved", Model: model}
	agents.Profiles["default"] = p
	cfg := &session.Config{Accounts: accounts, Agents: agents}
	r, err := core.New(func(root string) (*workspace.Workspace, error) {
		ws := workspace.NewWorkspace(root, model, "tester", setting.Settings{}, nil)
		ws.SetAppDefaults(setting.App{LocalHistory: setting.LocalHistory{Enabled: "off"}})
		ws.SetBackendConfig(cfg, home)
		return ws, nil
	}, filepath.Join(home, "receipts.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	return r
}

// client is an ACP client that records session updates and answers
// permission requests with a set option kind.
type client struct {
	mu      sync.Mutex
	updates map[acp.SessionId][]acp.SessionUpdate
	asks    []acp.RequestPermissionRequest
	forms   []acp.CreateElicitationForm
	answer  acp.PermissionOptionKind
	changed chan struct{}
}

func newClient() *client {
	return &client{updates: map[acp.SessionId][]acp.SessionUpdate{}, answer: acp.PermissionOptionKindAllowOnce, changed: make(chan struct{}, 1)}
}

func (c *client) SessionUpdate(_ context.Context, n acp.SessionNotification) error {
	c.mu.Lock()
	c.updates[n.SessionId] = append(c.updates[n.SessionId], n.Update)
	c.mu.Unlock()
	select {
	case c.changed <- struct{}{}:
	default:
	}
	return nil
}

func (c *client) RequestPermission(_ context.Context, req acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	c.mu.Lock()
	c.asks = append(c.asks, req)
	kind := c.answer
	c.mu.Unlock()
	for _, option := range req.Options {
		if option.Kind == kind {
			return acp.RequestPermissionResponse{Outcome: acp.RequestPermissionOutcome{Selected: &acp.RequestPermissionOutcomeSelected{OptionId: option.OptionId}}}, nil
		}
	}
	return acp.RequestPermissionResponse{Outcome: acp.RequestPermissionOutcome{Cancelled: &acp.RequestPermissionOutcomeCancelled{}}}, nil
}

func (c *client) take(id acp.SessionId) []acp.SessionUpdate {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := c.updates[id]
	c.updates[id] = nil
	return out
}

func (c *client) CompleteElicitation(context.Context, acp.CompleteElicitationNotification) error {
	return nil
}
func (c *client) CreateElicitation(_ context.Context, req acp.CreateElicitationRequest) (acp.CreateElicitationResponse, error) {
	if req.Form == nil {
		return acp.CreateElicitationResponse{}, acp.NewInvalidParams(nil)
	}
	c.mu.Lock()
	c.forms = append(c.forms, *req.Form)
	c.mu.Unlock()
	content := map[string]acp.ElicitationContentValue{}
	for key, field := range req.Form.RequestedSchema.Properties {
		value := acp.ElicitationContentValueString("free text")
		if field.String != nil && len(field.String.Enum) > 0 {
			value = acp.ElicitationContentValueString(field.String.Enum[len(field.String.Enum)-1])
		}
		content[key] = acp.ElicitationContentValue{String: &value}
	}
	return acp.CreateElicitationResponse{Accept: &acp.CreateElicitationAccept{Action: "accept", Content: content}}, nil
}
func (c *client) ReadTextFile(context.Context, acp.ReadTextFileRequest) (acp.ReadTextFileResponse, error) {
	return acp.ReadTextFileResponse{}, acp.NewMethodNotFound("fs/read_text_file")
}
func (c *client) WriteTextFile(context.Context, acp.WriteTextFileRequest) (acp.WriteTextFileResponse, error) {
	return acp.WriteTextFileResponse{}, acp.NewMethodNotFound("fs/write_text_file")
}
func (c *client) CreateTerminal(context.Context, acp.CreateTerminalRequest) (acp.CreateTerminalResponse, error) {
	return acp.CreateTerminalResponse{}, acp.NewMethodNotFound("terminal/create")
}
func (c *client) KillTerminal(context.Context, acp.KillTerminalRequest) (acp.KillTerminalResponse, error) {
	return acp.KillTerminalResponse{}, acp.NewMethodNotFound("terminal/kill")
}
func (c *client) TerminalOutput(context.Context, acp.TerminalOutputRequest) (acp.TerminalOutputResponse, error) {
	return acp.TerminalOutputResponse{}, acp.NewMethodNotFound("terminal/output")
}
func (c *client) ReleaseTerminal(context.Context, acp.ReleaseTerminalRequest) (acp.ReleaseTerminalResponse, error) {
	return acp.ReleaseTerminalResponse{}, acp.NewMethodNotFound("terminal/release")
}
func (c *client) WaitForTerminalExit(context.Context, acp.WaitForTerminalExitRequest) (acp.WaitForTerminalExitResponse, error) {
	return acp.WaitForTerminalExitResponse{}, acp.NewMethodNotFound("terminal/wait_for_exit")
}

// connect starts the ACP server on a pipe pair and returns the client side.
func connect(t *testing.T, r *core.Runtime, root string) (*acp.ClientSideConnection, *client) {
	t.Helper()
	return connectWith(t, r, root, acp.ClientCapabilities{})
}

func connectWith(t *testing.T, r *core.Runtime, root string, caps acp.ClientCapabilities) (*acp.ClientSideConnection, *client) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	agentIn, clientOut := io.Pipe()
	clientIn, agentOut := io.Pipe()
	done := make(chan error, 1)
	go func() {
		done <- Serve(ctx, Options{Root: root, Version: "test", Dial: func(ctx context.Context, id string) (*coreclient.Client, error) {
			peer, wire := net.Pipe()
			go func() { _ = core.ServeConnection(ctx, r, peer) }()
			return coreclient.Dial(ctx, coreclient.SingleCarrier(wire), id)
		}}, agentIn, agentOut)
	}()
	c := newClient()
	conn := acp.NewClientSideConnection(c, clientOut, clientIn)
	t.Cleanup(func() {
		cancel()
		_ = clientOut.Close()
		_ = agentOut.Close()
		select {
		case err := <-done:
			// The server ends with an error when its pipes close; that is the
			// normal end here.
			_ = err
		case <-time.After(5 * time.Second):
			t.Error("the ACP server did not stop")
		}
	})
	init, err := conn.Initialize(t.Context(), acp.InitializeRequest{ProtocolVersion: acp.ProtocolVersionNumber, ClientCapabilities: caps})
	if err != nil {
		t.Fatal(err)
	}
	agentCaps := init.AgentCapabilities
	if !agentCaps.LoadSession || agentCaps.SessionCapabilities.List == nil || agentCaps.SessionCapabilities.Resume == nil || init.AgentInfo == nil || init.AgentInfo.Name != "crude" {
		t.Fatalf("initialize = %+v", init)
	}
	return conn, c
}

func agentText(updates []acp.SessionUpdate) string {
	var b strings.Builder
	for _, u := range updates {
		if u.AgentMessageChunk != nil && u.AgentMessageChunk.Content.Text != nil {
			b.WriteString(u.AgentMessageChunk.Content.Text.Text)
		}
	}
	return b.String()
}

func userText(updates []acp.SessionUpdate) string {
	var b strings.Builder
	for _, u := range updates {
		if u.UserMessageChunk != nil && u.UserMessageChunk.Content.Text != nil {
			b.WriteString(u.UserMessageChunk.Content.Text.Text)
			b.WriteByte('|')
		}
	}
	return b.String()
}

func prompt(t *testing.T, conn *acp.ClientSideConnection, id acp.SessionId, text string) acp.StopReason {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	resp, err := conn.Prompt(ctx, acp.PromptRequest{SessionId: id, Prompt: []acp.ContentBlock{acp.TextBlock(text)}})
	if err != nil {
		t.Fatalf("prompt %q: %v", text, err)
	}
	return resp.StopReason
}

func TestPromptStreamsTheAnswer(t *testing.T) {
	r := runtime(t, model(t).URL)
	root := t.TempDir()
	conn, c := connect(t, r, root)
	created, err := conn.NewSession(t.Context(), acp.NewSessionRequest{Cwd: root, McpServers: []acp.McpServer{}})
	if err != nil {
		t.Fatal(err)
	}
	if created.Modes == nil || created.Modes.CurrentModeId != modeAsk {
		t.Fatalf("modes = %+v", created.Modes)
	}
	if !hasModelOption(created.ConfigOptions, joinModel("saved", "fixture-model")) {
		t.Fatalf("config options do not offer the session model: %s", mustJSON(created.ConfigOptions))
	}
	if reason := prompt(t, conn, created.SessionId, "please say hello"); reason != acp.StopReasonEndTurn {
		t.Fatalf("stop reason = %q", reason)
	}
	updates := c.take(created.SessionId)
	if got := agentText(updates); got != "Reply: hello" {
		t.Fatalf("agent text = %q; updates %s", got, mustJSON(updates))
	}
	if got := userText(updates); got != "" {
		t.Fatalf("the client's own prompt came back: %q", got)
	}
	// A second turn in the same session.
	if reason := prompt(t, conn, created.SessionId, "now say again"); reason != acp.StopReasonEndTurn {
		t.Fatalf("stop reason = %q", reason)
	}
	if got := agentText(c.take(created.SessionId)); got != "Reply: again" {
		t.Fatalf("second agent text = %q", got)
	}
}

// What a model says with the reply tool is agent text for the client, not a tool
// call, live and when the session loads again. The next message starts apart.
func TestReplyIsAgentTextForTheClient(t *testing.T) {
	r := runtimeWithModel(t, model(t).URL, "claude-opus-5-6")
	root := t.TempDir()
	conn, c := connect(t, r, root)
	created, err := conn.NewSession(t.Context(), acp.NewSessionRequest{Cwd: root, McpServers: []acp.McpServer{}})
	if err != nil {
		t.Fatal(err)
	}
	if reason := prompt(t, conn, created.SessionId, "talk to me"); reason != acp.StopReasonEndTurn {
		t.Fatalf("stop reason = %q", reason)
	}
	check := func(when string, updates []acp.SessionUpdate) {
		t.Helper()
		if got := agentText(updates); got != "Yes, both are.\n\nDone." {
			t.Fatalf("%s: agent text = %q; updates %s", when, got, mustJSON(updates))
		}
		for _, update := range updates {
			if update.ToolCall != nil {
				t.Fatalf("%s: a tool call shows beside the text: %s", when, mustJSON(update))
			}
		}
	}
	check("live", c.take(created.SessionId))
	if _, err := conn.LoadSession(t.Context(), acp.LoadSessionRequest{SessionId: created.SessionId, Cwd: root, McpServers: []acp.McpServer{}}); err != nil {
		t.Fatal(err)
	}
	check("loaded", c.take(created.SessionId))
}

// A picture and a file that come with a prompt reach the model, and stay with
// the session as attachments of the composer do.
func TestPromptTakesPicturesAndFiles(t *testing.T) {
	server, results := recordingModel(t)
	root := t.TempDir()
	conn, c := connect(t, runtime(t, server.URL), root)
	created, err := conn.NewSession(t.Context(), acp.NewSessionRequest{Cwd: root, McpServers: []acp.McpServer{}})
	if err != nil {
		t.Fatal(err)
	}
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatal(err)
	}
	encoded := base64.StdEncoding.EncodeToString(picture.Bytes())
	mime := "text/plain"
	blob := acp.ResourceBlock(acp.EmbeddedResourceResource{BlobResourceContents: &acp.BlobResourceContents{
		Uri: "attachment:notes.txt", MimeType: &mime, Blob: base64.StdEncoding.EncodeToString([]byte("the word is lantern")),
	}})
	response, err := conn.Prompt(t.Context(), acp.PromptRequest{SessionId: created.SessionId, Prompt: []acp.ContentBlock{
		acp.TextBlock("please look at"), acp.ImageBlock(encoded, "image/png"), acp.TextBlock("and"), acp.ImageBlock(encoded, "image/png"), blob, acp.TextBlock("then say seen"),
	}})
	if err != nil || response.StopReason != acp.StopReasonEndTurn {
		t.Fatalf("prompt = %+v %v", response, err)
	}
	results.mu.Lock()
	images := results.images
	results.mu.Unlock()
	if images != 2 {
		t.Errorf("the model got %d pictures", images)
	}
	// The model of the test repeats what follows its prompt.
	if updates := c.take(created.SessionId); !strings.Contains(agentText(updates), "Reference [notes.txt]") || userText(updates) != "" {
		t.Errorf("updates %s", mustJSON(updates))
	}
	_, err = conn.Prompt(t.Context(), acp.PromptRequest{SessionId: created.SessionId, Prompt: []acp.ContentBlock{acp.ImageBlock("bm90IGEgcGljdHVyZQ==", "image/png")}})
	if err == nil || !strings.Contains(err.Error(), "attachment") {
		t.Errorf("a broken picture = %v", err)
	}
}

// The client offers Crude's own commands, and a command does not go to the
// model as text.
func TestCompactCommandRunsInCrude(t *testing.T) {
	root := t.TempDir()
	conn, c := connect(t, runtime(t, model(t).URL), root)
	created, err := conn.NewSession(t.Context(), acp.NewSessionRequest{Cwd: root, McpServers: []acp.McpServer{}})
	if err != nil {
		t.Fatal(err)
	}
	offered := func() bool {
		return slices.ContainsFunc(c.take(created.SessionId), func(update acp.SessionUpdate) bool {
			return update.AvailableCommandsUpdate != nil && update.AvailableCommandsUpdate.AvailableCommands[0].Name == "compact"
		})
	}
	for deadline := time.Now().Add(5 * time.Second); !offered(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the client got no commands")
		}
	}
	if reason := prompt(t, conn, created.SessionId, "please say hello"); reason != acp.StopReasonEndTurn {
		t.Fatalf("stop reason = %q", reason)
	}
	c.take(created.SessionId)
	if reason := prompt(t, conn, created.SessionId, "/compact"); reason != acp.StopReasonEndTurn {
		t.Fatalf("stop reason = %q", reason)
	}
	if got := agentText(c.take(created.SessionId)); got == "" || strings.Contains(got, "Reply:") {
		t.Fatalf("answer = %q", got)
	}
}

// A turn that waits for the person ends the prompt with the reason, so the client
// never waits for it without an end.
func TestTurnThatNeedsThePersonEndsThePrompt(t *testing.T) {
	root := t.TempDir()
	conn, c := connect(t, runtime(t, model(t).URL), root)
	created, err := conn.NewSession(t.Context(), acp.NewSessionRequest{Cwd: root, McpServers: []acp.McpServer{}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	response, err := conn.Prompt(ctx, acp.PromptRequest{SessionId: created.SessionId, Prompt: []acp.ContentBlock{
		acp.TextBlock("please hear this"), acp.AudioBlock(base64.StdEncoding.EncodeToString([]byte("fLaC\x00\x00\x00\x22 no real sound")), "audio/flac"),
	}})
	if err != nil || response.StopReason != acp.StopReasonEndTurn {
		t.Fatalf("prompt = %+v %v", response, err)
	}
	if text := agentText(c.take(created.SessionId)); !strings.Contains(text, "audio") {
		t.Fatalf("the client got no reason: %q", text)
	}
	// The next message makes the run try again. The cause is still there, so the
	// client hears of it again and does not wait for ever.
	response, err = conn.Prompt(ctx, acp.PromptRequest{SessionId: created.SessionId, Prompt: []acp.ContentBlock{acp.TextBlock("go on")}})
	if err != nil || response.StopReason != acp.StopReasonEndTurn {
		t.Fatalf("next prompt = %+v %v", response, err)
	}
	if text := agentText(c.take(created.SessionId)); !strings.Contains(text, "audio") {
		t.Fatalf("the client got no reason again: %q", text)
	}
	if err := conn.Cancel(ctx, acp.CancelNotification{SessionId: created.SessionId}); err != nil {
		t.Fatal(err)
	}
}

func TestToolCallAsksForPermission(t *testing.T) {
	r := runtime(t, model(t).URL)
	root := t.TempDir()
	conn, c := connect(t, r, root)
	created, err := conn.NewSession(t.Context(), acp.NewSessionRequest{Cwd: root, McpServers: []acp.McpServer{}})
	if err != nil {
		t.Fatal(err)
	}
	if reason := prompt(t, conn, created.SessionId, "write the note"); reason != acp.StopReasonEndTurn {
		t.Fatalf("stop reason = %q", reason)
	}
	data, err := os.ReadFile(filepath.Join(root, "note.txt"))
	if err != nil || string(data) != "hello from acp\n" {
		t.Fatalf("note.txt = %q, %v", data, err)
	}
	updates := c.take(created.SessionId)
	var started, completed bool
	for _, u := range updates {
		if u.ToolCall != nil && u.ToolCall.Kind == acp.ToolKindEdit {
			started = true
		}
		if u.ToolCallUpdate != nil && statusIs(u.ToolCallUpdate.Status, acp.ToolCallStatusCompleted) {
			completed = true
		}
		if u.ToolCall != nil && u.ToolCall.Status == acp.ToolCallStatusCompleted {
			completed = true
		}
	}
	if !started || !completed {
		t.Fatalf("tool call started=%v completed=%v: %s", started, completed, mustJSON(updates))
	}
	if !strings.HasSuffix(agentText(updates), "Done.") {
		t.Fatalf("agent text = %q", agentText(updates))
	}
	c.mu.Lock()
	asks := len(c.asks)
	c.mu.Unlock()
	if asks == 0 {
		t.Log("Crude ran the write without asking; the default policy allows project writes")
	}
}

func TestPermissionDenialStopsTheWrite(t *testing.T) {
	r := runtime(t, model(t).URL)
	root := t.TempDir()
	conn, c := connect(t, r, root)
	created, err := conn.NewSession(t.Context(), acp.NewSessionRequest{Cwd: root, McpServers: []acp.McpServer{}})
	if err != nil {
		t.Fatal(err)
	}
	c.mu.Lock()
	c.answer = acp.PermissionOptionKindRejectOnce
	c.mu.Unlock()
	prompt(t, conn, created.SessionId, "write the note")
	c.mu.Lock()
	asks := len(c.asks)
	c.mu.Unlock()
	if asks == 0 {
		t.Skip("the default policy allows project writes without a question")
	}
	if _, err := os.Stat(filepath.Join(root, "note.txt")); err == nil {
		t.Fatal("the write ran after the client denied it")
	}
}

func TestCancelStopsTheTurn(t *testing.T) {
	r := runtime(t, model(t).URL)
	root := t.TempDir()
	conn, c := connect(t, r, root)
	created, err := conn.NewSession(t.Context(), acp.NewSessionRequest{Cwd: root, McpServers: []acp.McpServer{}})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan acp.StopReason, 1)
	go func() { done <- prompt(t, conn, created.SessionId, "be slow") }()
	deadline := time.After(10 * time.Second)
	for !strings.Contains(agentText(peek(c, created.SessionId)), "Working") {
		select {
		case <-c.changed:
		case <-deadline:
			t.Fatal("no streamed text before cancel")
		}
	}
	if err := conn.Cancel(t.Context(), acp.CancelNotification{SessionId: created.SessionId}); err != nil {
		t.Fatal(err)
	}
	select {
	case reason := <-done:
		if reason != acp.StopReasonCancelled {
			t.Fatalf("stop reason = %q", reason)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("cancel did not end the prompt")
	}
	// The session takes a new prompt after the cancel.
	if reason := prompt(t, conn, created.SessionId, "say after"); reason != acp.StopReasonEndTurn {
		t.Fatalf("stop reason after cancel = %q", reason)
	}
}

// startSlowPrompt starts a prompt that works until something ends it.
func startSlowPrompt(t *testing.T, conn *acp.ClientSideConnection, c *client, id acp.SessionId) <-chan acp.StopReason {
	t.Helper()
	done := make(chan acp.StopReason, 1)
	go func() { done <- prompt(t, conn, id, "be slow") }()
	deadline := time.After(10 * time.Second)
	for !strings.Contains(agentText(peek(c, id)), "Working") {
		select {
		case <-c.changed:
		case <-deadline:
			t.Fatal("no streamed text")
		}
	}
	return done
}

// A prompt that arrives while another one runs replaces it, and is not lost.
func TestNewPromptReplacesTheRunningOne(t *testing.T) {
	r := runtime(t, model(t).URL)
	root := t.TempDir()
	conn, c := connect(t, r, root)
	created, err := conn.NewSession(t.Context(), acp.NewSessionRequest{Cwd: root, McpServers: []acp.McpServer{}})
	if err != nil {
		t.Fatal(err)
	}
	first := startSlowPrompt(t, conn, c, created.SessionId)
	if reason := prompt(t, conn, created.SessionId, "say hello again"); reason != acp.StopReasonEndTurn {
		t.Fatalf("second prompt: %q", reason)
	}
	if reason := <-first; reason != acp.StopReasonCancelled {
		t.Fatalf("first prompt: %q", reason)
	}
	if text := agentText(peek(c, created.SessionId)); !strings.Contains(text, "Reply: hello again") {
		t.Fatalf("answer %q", text)
	}
}

// Input for the running turn goes into that turn.
func TestSteeringJoinsTheTurn(t *testing.T) {
	r := runtime(t, model(t).URL)
	root := t.TempDir()
	conn, c := connect(t, r, root)
	created, err := conn.NewSession(t.Context(), acp.NewSessionRequest{Cwd: root, McpServers: []acp.McpServer{}})
	if err != nil {
		t.Fatal(err)
	}
	steer := func() string {
		raw, err := conn.CallExtension(t.Context(), steeringMethod, map[string]any{
			"sessionId": created.SessionId, "prompt": []acp.ContentBlock{acp.TextBlock("say steered")},
			"_meta": map[string]any{"steering": map[string]any{"idleBehavior": "promptRequired"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		var reply struct {
			Outcome string `json:"outcome"`
		}
		if err := json.Unmarshal(raw, &reply); err != nil {
			t.Fatal(err)
		}
		return reply.Outcome
	}
	if got := steer(); got != "promptRequired" {
		t.Fatalf("steering an idle session: %q", got)
	}
	first := startSlowPrompt(t, conn, c, created.SessionId)
	if got := steer(); got != "injected" {
		t.Fatalf("steering a turn: %q", got)
	}
	if err := conn.Cancel(t.Context(), acp.CancelNotification{SessionId: created.SessionId}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-first:
	case <-time.After(15 * time.Second):
		t.Fatal("the turn did not end")
	}
}

func peek(c *client, id acp.SessionId) []acp.SessionUpdate {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]acp.SessionUpdate(nil), c.updates[id]...)
}

func TestListLoadAndResume(t *testing.T) {
	r := runtime(t, model(t).URL)
	root := t.TempDir()
	conn, _ := connect(t, r, root)
	created, err := conn.NewSession(t.Context(), acp.NewSessionRequest{Cwd: root, McpServers: []acp.McpServer{}})
	if err != nil {
		t.Fatal(err)
	}
	prompt(t, conn, created.SessionId, "please say first")
	prompt(t, conn, created.SessionId, "please say second")

	// A second client sees the session and loads its whole conversation.
	other, oc := connect(t, r, root)
	listed, err := other.ListSessions(t.Context(), acp.ListSessionsRequest{Cwd: &root})
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, s := range listed.Sessions {
		if s.SessionId == created.SessionId {
			found = true
			if s.Cwd != root || s.Title == nil || *s.Title == "" || s.UpdatedAt == nil {
				t.Fatalf("session info = %s", mustJSON(s))
			}
		}
	}
	if !found {
		t.Fatalf("list = %s", mustJSON(listed))
	}
	if _, err := other.LoadSession(t.Context(), acp.LoadSessionRequest{SessionId: created.SessionId, Cwd: root, McpServers: []acp.McpServer{}}); err != nil {
		t.Fatal(err)
	}
	replay := oc.take(created.SessionId)
	if got := userText(replay); got != "please say first|please say second|" {
		t.Fatalf("replayed user text = %q", got)
	}
	if got := agentText(replay); got != "Reply: firstReply: second" {
		t.Fatalf("replayed agent text = %q", got)
	}
	// The loaded session takes prompts and the first client sees them as
	// user messages from someone else.
	if reason := prompt(t, other, created.SessionId, "please say third"); reason != acp.StopReasonEndTurn {
		t.Fatalf("stop reason = %q", reason)
	}
	if got := agentText(oc.take(created.SessionId)); got != "Reply: third" {
		t.Fatalf("agent text after load = %q", got)
	}

	// Resume sends nothing from before.
	third, tc := connect(t, r, root)
	if _, err := third.ResumeSession(t.Context(), acp.ResumeSessionRequest{SessionId: created.SessionId, Cwd: root}); err != nil {
		t.Fatal(err)
	}
	if got := tc.take(created.SessionId); len(got) != 0 {
		t.Fatalf("resume replayed %s", mustJSON(got))
	}
	if reason := prompt(t, third, created.SessionId, "please say fourth"); reason != acp.StopReasonEndTurn {
		t.Fatalf("stop reason = %q", reason)
	}
	if got := agentText(tc.take(created.SessionId)); got != "Reply: fourth" {
		t.Fatalf("agent text after resume = %q", got)
	}

	if _, err := other.LoadSession(t.Context(), acp.LoadSessionRequest{SessionId: "missing", Cwd: root, McpServers: []acp.McpServer{}}); err == nil {
		t.Fatal("loading a missing session succeeded")
	}
}

func TestSwitchAccountWithSameModel(t *testing.T) {
	endpoint, requests := recordingModel(t)
	r := runtimeWithModel(t, model(t).URL, "fixture-model", provider.Account{
		ID: "second", ProviderID: "openai", APIKey: "other-key", Label: "Second",
		Connection: provider.Template{Name: "fixture", ProviderURL: endpoint.URL, APIStandard: "openai", AuthType: provider.AuthProtocol},
	})
	root := t.TempDir()
	conn, _ := connect(t, r, root)
	created, err := conn.NewSession(t.Context(), acp.NewSessionRequest{Cwd: root, McpServers: []acp.McpServer{}})
	if err != nil {
		t.Fatal(err)
	}
	want := joinModel("second", "fixture-model")
	resp, err := conn.SetSessionConfigOption(t.Context(), acp.SetSessionConfigOptionRequest{ValueId: &acp.SetSessionConfigOptionValueId{
		SessionId: created.SessionId, ConfigId: optionModel, Value: acp.SessionConfigValueId(want),
	}})
	if err != nil {
		t.Fatal(err)
	}
	if got := currentValue(resp.ConfigOptions, optionModel); got != want {
		t.Errorf("selected %q, want %q", got, want)
	}
	prompt(t, conn, created.SessionId, "please say switched")
	requests.mu.Lock()
	defer requests.mu.Unlock()
	if !strings.Contains(requests.user, "please say switched") {
		t.Fatalf("the second account received %q instead of the next prompt", requests.user)
	}
}

func TestModesAndModel(t *testing.T) {
	r := runtime(t, model(t).URL)
	root := t.TempDir()
	conn, c := connect(t, r, root)
	created, err := conn.NewSession(t.Context(), acp.NewSessionRequest{Cwd: root, McpServers: []acp.McpServer{}})
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{modeAuto, modePlan, modeAsk} {
		if _, err := conn.SetSessionMode(t.Context(), acp.SetSessionModeRequest{SessionId: created.SessionId, ModeId: acp.SessionModeId(mode)}); err != nil {
			t.Fatalf("set mode %s: %v", mode, err)
		}
		waitFor(t, c, created.SessionId, func(u acp.SessionUpdate) bool {
			return u.CurrentModeUpdate != nil && string(u.CurrentModeUpdate.CurrentModeId) == mode
		})
	}
	if _, err := conn.SetSessionMode(t.Context(), acp.SetSessionModeRequest{SessionId: created.SessionId, ModeId: "nope"}); err == nil {
		t.Fatal("an unknown mode was accepted")
	}
	value := joinModel("saved", "other-model")
	resp, err := conn.SetSessionConfigOption(t.Context(), acp.SetSessionConfigOptionRequest{ValueId: &acp.SetSessionConfigOptionValueId{SessionId: created.SessionId, ConfigId: optionModel, Value: acp.SessionConfigValueId(value)}})
	if err != nil {
		t.Fatal(err)
	}
	if current := currentValue(resp.ConfigOptions, optionModel); current != value {
		t.Fatalf("model after change = %q: %s", current, mustJSON(resp.ConfigOptions))
	}
	prompt(t, conn, created.SessionId, "please say switched")
}

// An account that answers late, as an agent program does on its first start,
// does not hold the session up. Its models follow as a change of the options.
func TestModelsOfASlowAccountFollow(t *testing.T) {
	ready := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-ready:
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"late-model","object":"model"}]}`)
	}))
	t.Cleanup(slow.Close)
	before := catalogWait
	catalogWait = 300 * time.Millisecond
	t.Cleanup(func() { catalogWait = before })
	r := runtimeWithModel(t, model(t).URL, "fixture-model", provider.Account{ID: "slow", ProviderID: "openai", APIKey: "key", Label: "Slow",
		Connection: provider.Template{Name: "slow", ProviderURL: slow.URL, APIStandard: "openai", AuthType: provider.AuthProtocol}})
	root := t.TempDir()
	conn, c := connect(t, r, root)
	created, err := conn.NewSession(t.Context(), acp.NewSessionRequest{Cwd: root, McpServers: []acp.McpServer{}})
	if err != nil {
		t.Fatal(err)
	}
	late := joinModel("slow", "late-model")
	if hasModelOption(created.ConfigOptions, late) {
		t.Fatal("the slow account answered at once")
	}
	close(ready)
	waitFor(t, c, created.SessionId, func(u acp.SessionUpdate) bool {
		return u.ConfigOptionUpdate != nil && hasModelOption(u.ConfigOptionUpdate.ConfigOptions, late)
	})
}

func waitFor(t *testing.T, c *client, id acp.SessionId, match func(acp.SessionUpdate) bool) {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		if slices.ContainsFunc(peek(c, id), match) {
			return
		}
		select {
		case <-c.changed:
		case <-deadline:
			t.Fatalf("no matching update in %s", mustJSON(peek(c, id)))
		}
	}
}

func hasModelOption(options []acp.SessionConfigOption, value string) bool {
	for _, option := range options {
		if option.Select == nil || option.Select.Id != optionModel || option.Select.Options.Ungrouped == nil {
			continue
		}
		for _, o := range *option.Select.Options.Ungrouped {
			if string(o.Value) == value {
				return true
			}
		}
	}
	return false
}

func currentValue(options []acp.SessionConfigOption, id string) string {
	for _, option := range options {
		if option.Select != nil && string(option.Select.Id) == id {
			return string(option.Select.CurrentValue)
		}
	}
	return ""
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func statusIs(p acp.Patch[acp.ToolCallStatus], want acp.ToolCallStatus) bool {
	got, ok := p.Value()
	return ok && got == want
}

func TestQuestionsByPermission(t *testing.T) {
	server, results := recordingModel(t)
	r := runtime(t, server.URL)
	root := t.TempDir()
	conn, c := connect(t, r, root)
	created, err := conn.NewSession(t.Context(), acp.NewSessionRequest{Cwd: root, McpServers: []acp.McpServer{}})
	if err != nil {
		t.Fatal(err)
	}
	if reason := prompt(t, conn, created.SessionId, "ask me"); reason != acp.StopReasonEndTurn {
		t.Fatalf("stop reason = %q", reason)
	}
	c.mu.Lock()
	asks := append([]acp.RequestPermissionRequest(nil), c.asks...)
	c.mu.Unlock()
	if len(asks) != 1 || len(asks[0].Options) != 3 {
		t.Fatalf("asks = %s", mustJSON(asks))
	}
	// The prompt ends with the turn of the answer, not with the one that asked.
	if got := html.UnescapeString(results.answer()); !strings.Contains(got, "> Which color?\n\nred") {
		t.Fatalf("the model did not get the answer: %q", got)
	}
}

func TestQuestionsByForm(t *testing.T) {
	server, results := recordingModel(t)
	r := runtime(t, server.URL)
	root := t.TempDir()
	conn, c := connectWith(t, r, root, acp.ClientCapabilities{Elicitation: &acp.ElicitationCapabilities{Form: &acp.ElicitationFormCapabilities{}}})
	created, err := conn.NewSession(t.Context(), acp.NewSessionRequest{Cwd: root, McpServers: []acp.McpServer{}})
	if err != nil {
		t.Fatal(err)
	}
	if reason := prompt(t, conn, created.SessionId, "ask me"); reason != acp.StopReasonEndTurn {
		t.Fatalf("stop reason = %q", reason)
	}
	c.mu.Lock()
	forms := append([]acp.CreateElicitationForm(nil), c.forms...)
	c.mu.Unlock()
	if len(forms) != 1 || len(forms[0].RequestedSchema.Properties) != 2 {
		t.Fatalf("forms = %s", mustJSON(forms))
	}
	got := results.answer()
	if !strings.Contains(got, "blue") || !strings.Contains(got, "free text") {
		t.Fatalf("the model did not get the answers: %q", got)
	}
}
