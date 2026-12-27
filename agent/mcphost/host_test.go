package mcphost

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"crude/agent/provider"
	"crude/agent/tools"
	"crude/agent/turnloop"
)

const testKey = "test-access-key-0123456789"

func freeAddress(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := ln.Addr().String()
	_ = ln.Close()
	return address
}

func newTestHost(t *testing.T) (*Host, provider.DrivenAddress) {
	t.Helper()
	h := New(Options{StorePath: filepath.Join(t.TempDir(), "mcp-clients.json"), Home: t.TempDir(), Version: "test"})
	h.timing.presenceWindow, h.timing.detachGrace, h.timing.presenceCheck, h.timing.toolsWait = 300*time.Millisecond, 50*time.Millisecond, 20*time.Millisecond, 10*time.Second
	t.Cleanup(h.Close)
	address := provider.DrivenAddress{Listen: freeAddress(t)}
	err := h.Configure(map[string]provider.Account{"acct": {
		ID: "acct", Label: "Web apps", APIKey: testKey, ProviderID: provider.DrivenTemplateID,
		Connection: provider.Template{APIStandard: provider.DrivenProtocolID, ProviderURL: address.String()},
	}})
	if err != nil {
		t.Fatal(err)
	}
	return h, address
}

// drivenRun is one run of a Crude agent on the MCP client account.
type drivenRun struct {
	agent   *turnloop.Agent
	runtime chan turnloop.RuntimeMessage
	done    chan string // the text that ended the run
	cancel  context.CancelFunc
}

// startRun runs an agent whose tools run with tool.
func startRun(t *testing.T, model, input string, tool func(ctx context.Context, name string, params map[string]any) (tools.ToolResult, error)) *drivenRun {
	t.Helper()
	p := provider.FromPreset(provider.DrivenTemplateID, testKey, "")
	p.AccountID, p.Model = "acct", model
	a := turnloop.NewAgent(p, model, nil)
	a.AgentID, a.RunID = "agent-1", "run-1"
	for _, def := range tools.AgentTools {
		if slices.Contains([]string{"read_file", "list_directory", "wait"}, def.Function.Name) {
			a.FilteredTools = append(a.FilteredTools, def)
		}
	}
	a.ToolFn = tool
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	run := &drivenRun{agent: a, runtime: make(chan turnloop.RuntimeMessage, 4), done: make(chan string, 1), cancel: cancel}
	message := provider.NewTextMessage("user", input)
	message.Origin, message.InternalID = provider.OriginHuman, "input-1"
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		messages := a.Run(ctx, []provider.ChatMessage{message}, "system", nil, nil, "session-1", run.runtime)
		run.done <- messages[len(messages)-1].ContentString()
	}()
	t.Cleanup(func() {
		cancel()
		<-stopped
	})
	return run
}

func (r *drivenRun) end(t *testing.T) string {
	t.Helper()
	select {
	case text := <-r.done:
		return text
	case <-time.After(10 * time.Second):
		t.Fatal("the turn did not end")
		return ""
	}
}

func echoTool(_ context.Context, name string, params map[string]any) (tools.ToolResult, error) {
	return tools.ToolResult{Content: fmt.Sprintf("%s read %v", name, params["path"])}, nil
}

func connect(t *testing.T, ctx context.Context, endpoint, name string, legacy bool) *mcp.ClientSession {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: name, Version: "1"}, nil)
	var opts *mcp.ClientSessionOptions
	if legacy {
		opts = &mcp.ClientSessionOptions{ProtocolVersion: "2025-06-18"}
	}
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: endpoint, MaxRetries: -1}, opts)
	if err != nil {
		t.Fatalf("connect %s: %v", endpoint, err)
	}
	return session
}

func resultText(result *mcp.CallToolResult) string {
	var parts []string
	for _, content := range result.Content {
		if text, ok := content.(*mcp.TextContent); ok {
			parts = append(parts, text.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func callTool(t *testing.T, ctx context.Context, session *mcp.ClientSession, name string, arguments map[string]any) string {
	t.Helper()
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: arguments})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return resultText(result)
}

// An app's tool call runs in the turn of the Crude agent: the app sees the
// agent's own tools, the result goes back to the app with the person's
// message, and the turn ends when the app leaves.
func TestClientDrivesTheAgentInItsTurn(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		name := "sessionless"
		if legacy {
			name = "initialize"
		}
		t.Run(name, func(t *testing.T) {
			h, address := newTestHost(t)
			ctx := t.Context()
			run := startRun(t, "gemini", "Please read notes.txt", echoTool)
			session := connect(t, ctx, address.Endpoint(testKey), "Gemini", legacy)
			if version := session.InitializeResult().ProtocolVersion; version >= "2026-07-28" == legacy {
				t.Fatalf("the app speaks version %q", version)
			}
			listed, err := session.ListTools(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(listed.Tools) != 3 {
				t.Fatalf("tools = %+v", listed.Tools)
			}
			for _, tool := range listed.Tools {
				if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint || tool.Annotations.Title == "" {
					t.Fatalf("%s does not say that it only reads: %+v", tool.Name, tool.Annotations)
				}
			}
			text := callTool(t, ctx, session, "read_file", map[string]any{"path": "notes.txt"})
			if !strings.Contains(text, "read_file read notes.txt") || !strings.Contains(text, "The person in Crude wrote: Please read notes.txt") {
				t.Fatalf("result = %q", text)
			}
			if text = callTool(t, ctx, session, "read_file", map[string]any{"path": "b.txt"}); strings.Contains(text, "Please read") {
				t.Fatalf("the app got the message twice: %q", text)
			}
			_ = session.Close()
			if text := run.end(t); !strings.HasSuffix(text, "disconnected.") {
				t.Fatalf("last text = %q", text)
			}
			models, err := h.listModels(ctx, run.agent.Provider)
			if err != nil || len(models) != 1 || models[0].ID != "gemini" {
				t.Fatalf("models = %+v, %v", models, err)
			}
		})
	}
}

// A call that runs longer than the app waits is not lost and does not run
// twice: the app hears that it still runs, and the same call gets the result.
func TestLongCallAnswersInTimeAndRunsOnce(t *testing.T) {
	h, address := newTestHost(t)
	h.timing.answerWait = 100 * time.Millisecond
	ready := make(chan struct{})
	var runs atomic.Int32
	startRun(t, "gemini", "go", func(ctx context.Context, name string, params map[string]any) (tools.ToolResult, error) {
		if params["path"] == "slow.txt" {
			runs.Add(1)
			select {
			case <-ready:
			case <-ctx.Done():
			}
		}
		return echoTool(ctx, name, params)
	})
	session := connect(t, t.Context(), address.Endpoint(testKey), "Gemini", true)
	defer session.Close()
	slow := map[string]any{"path": "slow.txt"}
	if text := callTool(t, t.Context(), session, "read_file", slow); !strings.Contains(text, "still runs") {
		t.Fatalf("first answer = %q", text)
	}
	// Other work goes on beside it.
	if text := callTool(t, t.Context(), session, "list_directory", map[string]any{"path": "."}); !strings.Contains(text, "list_directory read .") || strings.Contains(text, "slow") {
		t.Fatalf("other call = %q", text)
	}
	if text := callTool(t, t.Context(), session, "read_file", slow); !strings.Contains(text, "still runs") {
		t.Fatalf("second answer = %q", text)
	}
	close(ready)
	if text := callTool(t, t.Context(), session, "read_file", slow); !strings.Contains(text, "read_file read slow.txt") {
		t.Fatalf("last answer = %q", text)
	}
	if got := runs.Load(); got != 1 {
		t.Fatalf("the tool ran %d times", got)
	}
	// The result was taken, so the same call is a new one now.
	if text := callTool(t, t.Context(), session, "read_file", slow); !strings.Contains(text, "read_file read slow.txt") || runs.Load() != 2 {
		t.Fatalf("a new call = %q, %d runs", text, runs.Load())
	}
}

// A tunnel can hide that the app closed its request. The app's second request
// for the same call joins the first one, and gets what waits for the app. Equal
// calls of one batch stay two calls.
func TestCallAskedAgainThroughATunnelRunsOnce(t *testing.T) {
	h, address := newTestHost(t)
	h.timing.batchWait = 200 * time.Millisecond
	var runs atomic.Int32
	release := make(chan struct{})
	run := startRun(t, "gemini", "go", func(ctx context.Context, name string, params map[string]any) (tools.ToolResult, error) {
		runs.Add(1)
		select {
		case <-release:
		case <-ctx.Done():
		}
		return echoTool(ctx, name, params)
	})
	session := connect(t, t.Context(), address.Endpoint(testKey), "Gemini", true)
	defer session.Close()
	answers := make(chan string, 4)
	ask := func(path string) {
		go func() {
			result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "read_file", Arguments: map[string]any{"path": path}})
			if err != nil {
				answers <- err.Error()
				return
			}
			answers <- resultText(result)
		}()
	}
	await := func(want int32) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); runs.Load() < want; time.Sleep(5 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("%d calls run, want %d", runs.Load(), want)
			}
		}
	}
	ask("a.txt")
	await(1)
	time.Sleep(300 * time.Millisecond)
	ask("a.txt") // the app asks again; the first request still looks open
	time.Sleep(200 * time.Millisecond)
	message := provider.NewTextMessage("user", "use the blue one")
	message.Origin, message.InternalID = provider.OriginHumanSteering, "input-2"
	run.runtime <- turnloop.RuntimeMessage{Message: message}
	close(release)
	first, second := <-answers, <-answers
	if runs.Load() != 1 || !strings.Contains(first, "read a.txt") || !strings.Contains(second, "read a.txt") {
		t.Fatalf("%d runs: %q, %q", runs.Load(), first, second)
	}
	// The message goes with one answer only. On a busy machine the result can
	// overtake it, and then it goes with a later answer.
	all := first + second
	for deadline := time.Now().Add(10 * time.Second); !strings.Contains(all, "use the blue one") && time.Now().Before(deadline); {
		runs.Add(-1) // this call only asks for news
		ask("news.txt")
		all += <-answers
	}
	if strings.Count(all, "use the blue one") != 1 {
		t.Fatalf("the person's message: %q", all)
	}
	ask("b.txt")
	ask("b.txt")
	<-answers
	<-answers
	if runs.Load() != 3 {
		t.Fatalf("two equal calls of a batch made %d runs", runs.Load()-1)
	}
}

// waitsForAnswer reports whether the app still waits for a call of a tool.
func waitsForAnswer(h *Host, tool string) bool {
	h.mu.Lock()
	acct := h.accounts["acct"]
	h.mu.Unlock()
	c := acct.client("gemini", "Gemini")
	c.mu.Lock()
	defer c.mu.Unlock()
	for running := range c.calls {
		if running.name == tool && running.waits {
			return true
		}
	}
	return false
}

// An app that closes a request, for example at its own time limit, gets the
// result with its next answer. Crude learns the limit and answers before it.
func TestClosedRequestKeepsItsResult(t *testing.T) {
	h, address := newTestHost(t)
	h.timing.limitFloor = 100 * time.Millisecond
	began, release := make(chan struct{}, 4), make(chan struct{}, 4)
	startRun(t, "gemini", "go", func(ctx context.Context, name string, params map[string]any) (tools.ToolResult, error) {
		if strings.HasPrefix(fmt.Sprint(params["path"]), "slow") {
			began <- struct{}{}
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
		return echoTool(ctx, name, params)
	})
	session := connect(t, t.Context(), address.Endpoint(testKey), "Gemini", true)
	defer session.Close()
	for _, path := range []string{"slow1.txt", "slow2.txt"} {
		// The app gives up the same time after its call began.
		ctx, cancel := context.WithCancel(t.Context())
		go func() {
			<-began
			time.Sleep(400 * time.Millisecond)
			cancel()
		}()
		if _, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "read_file", Arguments: map[string]any{"path": path}}); err == nil {
			t.Fatal("the slow call answered")
		}
		// The server hears of the closed request a moment after the app
		// closed it, and the tool ends after that.
		deadline := time.Now().Add(5 * time.Second)
		for waitsForAnswer(h, "read_file") {
			if time.Now().After(deadline) {
				t.Fatal("Crude did not see that the app closed the request")
			}
			time.Sleep(time.Millisecond)
		}
		release <- struct{}{}
		for {
			text := callTool(t, t.Context(), session, "list_directory", map[string]any{"path": "."})
			if strings.Contains(text, "tool_result_late") && strings.Contains(text, "read_file read "+path) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("the late result did not come: %q", text)
			}
		}
	}
	deadline := time.Now().Add(5 * time.Second)
	for h.store.account("acct").Clients["gemini"].AnswerLimit == 0 {
		if time.Now().After(deadline) {
			t.Fatal("Crude did not learn the app's limit")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if limit := h.store.account("acct").Clients["gemini"].AnswerLimit; limit < 250*time.Millisecond || limit > time.Second {
		t.Fatalf("limit = %v", limit)
	}
	if text := callTool(t, t.Context(), session, "read_file", map[string]any{"path": "slow3.txt"}); !strings.Contains(text, "still runs") {
		t.Fatalf("answer after the limit is known = %q", text)
	}
}

// A late result can be a picture. The app gets the picture itself.
func TestLateResultKeepsItsPicture(t *testing.T) {
	h, address := newTestHost(t)
	began, release := make(chan struct{}, 1), make(chan struct{})
	startRun(t, "gemini", "go", func(ctx context.Context, name string, params map[string]any) (tools.ToolResult, error) {
		if params["path"] != "slow.png" {
			return echoTool(ctx, name, params)
		}
		began <- struct{}{}
		<-release
		return tools.ToolResult{Content: "a picture", ContentParts: []provider.ContentPart{
			{Type: "text", Text: "a picture"}, {Type: "image", MimeType: "image/png", Data: []byte("png-bytes")},
		}}, nil
	})
	session := connect(t, t.Context(), address.Endpoint(testKey), "Gemini", true)
	defer session.Close()
	ctx, cancel := context.WithCancel(t.Context())
	go func() { <-began; cancel() }()
	if _, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "read_file", Arguments: map[string]any{"path": "slow.png"}}); err == nil {
		t.Fatal("the slow call answered")
	}
	deadline := time.Now().Add(5 * time.Second)
	for waitsForAnswer(h, "read_file") && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	close(release)
	for time.Now().Before(deadline) {
		result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "list_directory", Arguments: map[string]any{"path": "."}})
		if err != nil {
			t.Fatal(err)
		}
		for _, content := range result.Content {
			if picture, ok := content.(*mcp.ImageContent); ok && string(picture.Data) == "png-bytes" {
				return
			}
		}
	}
	t.Fatal("the picture did not come")
}

// What the person writes while the app works goes to the app with the next
// result.
func TestMessageDuringTheTurnGoesWithTheNextResult(t *testing.T) {
	_, address := newTestHost(t)
	run := startRun(t, "gemini", "go", echoTool)
	session := connect(t, t.Context(), address.Endpoint(testKey), "Gemini", true)
	defer session.Close()
	callTool(t, t.Context(), session, "read_file", map[string]any{"path": "a.txt"})
	message := provider.NewTextMessage("user", "use tabs")
	message.Origin, message.InternalID = provider.OriginHuman, "input-2"
	run.runtime <- turnloop.RuntimeMessage{Message: message}
	deadline := time.Now().Add(5 * time.Second)
	for {
		text := callTool(t, t.Context(), session, "read_file", map[string]any{"path": "b.txt"})
		if strings.Contains(text, "The person in Crude wrote: use tabs") {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("result = %q", text)
		}
	}
}

func TestServerRefusesAWrongKey(t *testing.T) {
	_, address := newTestHost(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "intruder", Version: "1"}, nil)
	if _, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: address.Endpoint("wrong-key-wrong-key-wrong"), MaxRetries: -1}, nil); err == nil {
		t.Fatal("a client with a wrong key connected")
	}
}

// Some clients name their protocol version in each request too. An older version
// there must not send the client away.
func TestClientThatRepeatsItsVersionConnects(t *testing.T) {
	_, address := newTestHost(t)
	startRun(t, "goose", "go", echoTool)
	id := ""
	send := func(body string) string {
		t.Helper()
		request, err := http.NewRequest(http.MethodPost, address.Endpoint(testKey), strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Accept", "application/json, text/event-stream")
		if id != "" {
			request.Header.Set("Mcp-Session-Id", id)
			request.Header.Set("Mcp-Protocol-Version", "2025-11-25")
		}
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = response.Body.Close() }()
		raw, _ := io.ReadAll(response.Body)
		if id == "" {
			id = response.Header.Get("Mcp-Session-Id")
		}
		return string(raw)
	}
	const meta = `"_meta":{"io.modelcontextprotocol/protocolVersion":"2025-11-25"}`
	send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"goose","version":"1"}}}`)
	send(`{"jsonrpc":"2.0","method":"notifications/initialized","params":{` + meta + `}}`)
	if got := send(`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{` + meta + `}}`); !strings.Contains(got, `"read_file"`) {
		t.Fatalf("tools/list = %s", got)
	}
	if got := send(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"read_file","arguments":{"path":"a.txt"},` + meta + `}}`); !strings.Contains(got, "read_file read a.txt") {
		t.Fatalf("tools/call = %s", got)
	}
}

func TestTurnEndsWhenTheClientNeverConnects(t *testing.T) {
	h, _ := newTestHost(t)
	h.timing.connectWait = 50 * time.Millisecond
	if text := startRun(t, "chatgpt", "hello", echoTool).end(t); !strings.Contains(text, "is not connected") {
		t.Fatalf("text = %q", text)
	}
}

// Stop in Crude ends the call that runs, and the app hears why.
func TestStopEndsTheCallOfTheApp(t *testing.T) {
	_, address := newTestHost(t)
	started := make(chan struct{})
	run := startRun(t, "gemini", "go", func(ctx context.Context, _ string, _ map[string]any) (tools.ToolResult, error) {
		close(started)
		<-ctx.Done()
		return tools.ToolResult{}, ctx.Err()
	})
	session := connect(t, t.Context(), address.Endpoint(testKey), "gemini", true)
	defer session.Close()
	go func() {
		<-started
		run.cancel()
	}()
	if text := callTool(t, t.Context(), session, "read_file", map[string]any{"path": "a.txt"}); !strings.Contains(text, "stopped this agent") {
		t.Fatalf("result = %q", text)
	}
	run.end(t)
}

// The app gets the project folder and the names of its rule files.
func TestInstructionsNameTheProjectRules(t *testing.T) {
	h, address := newTestHost(t)
	if err := os.WriteFile(filepath.Join(h.opts.Home, "AGENTS.md"), []byte("Use tabs.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	session := connect(t, t.Context(), address.Endpoint(testKey), "Gemini", true)
	defer session.Close()
	if text := session.InitializeResult().Instructions; !strings.Contains(text, h.opts.Home) || !strings.Contains(text, "AGENTS.md") {
		t.Fatalf("instructions = %q", text)
	}
}

func TestModelNameKeepsOnlySafeCharacters(t *testing.T) {
	for in, want := range map[string]string{"Gemini Web": "gemini-web", "  ": "client", "ChatGPT/4o": "chatgpt-4o", "a.b_c": "a.b_c"} {
		if got := modelName(in); got != want {
			t.Errorf("modelName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestServerAnswersABrowserPreflight(t *testing.T) {
	_, address := newTestHost(t)
	request, err := http.NewRequest(http.MethodOptions, address.Endpoint(testKey), nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Origin", "https://app.example")
	request.Header.Set("Access-Control-Request-Method", "POST")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusNoContent || response.Header.Get("Access-Control-Allow-Origin") != "*" ||
		!strings.Contains(response.Header.Get("Access-Control-Allow-Headers"), "Mcp-Session-Id") {
		t.Fatalf("preflight = %d %v", response.StatusCode, response.Header)
	}
	other, err := http.Get(strings.Replace(address.Endpoint(testKey), "/mcp/", "/other/", 1))
	if err != nil {
		t.Fatal(err)
	}
	_ = other.Body.Close()
	if other.StatusCode != http.StatusNotFound {
		t.Fatalf("a path outside /mcp = %d", other.StatusCode)
	}
}
