package mcphost

import (
	"context"
	"net"
	"net/http"
	"path/filepath"
	"strings"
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

func readFileTool(t *testing.T) provider.ToolDef {
	t.Helper()
	for _, def := range tools.AgentTools {
		if def.Function.Name == "read_file" {
			return provider.ToolDef{Type: "function", Function: provider.FunctionDef{Name: def.Function.Name, Description: def.Function.Description, Parameters: def.Function.Parameters}}
		}
	}
	t.Fatal("read_file is not an agent tool")
	return provider.ToolDef{}
}

type stepResult struct {
	reply turnloop.DrivenReply
	err   error
}

func runStep(ctx context.Context, h *Host, step *turnloop.DrivenStep) <-chan stepResult {
	out := make(chan stepResult, 1)
	go func() {
		reply, err := h.Step(ctx, step)
		out <- stepResult{reply, err}
	}()
	return out
}

func drivenStep(model string, tool provider.ToolDef, messages ...provider.ChatMessage) *turnloop.DrivenStep {
	p := provider.FromPreset(provider.DrivenTemplateID, testKey, "")
	p.AccountID, p.Model = "acct", model
	return &turnloop.DrivenStep{
		Provider: p, Model: model, SessionID: "session-1", AgentID: "agent-1",
		Messages: append([]provider.ChatMessage{provider.NewTextMessage("system", "system")}, messages...),
		Tools:    []provider.ToolDef{tool},
	}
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

// An app's tool call runs as a step of the Crude agent: the app sees the
// agent's own tools, its call becomes the step's tool call, the result goes
// back to the app with the person's message, and the turn ends when the app
// leaves.
func TestClientDrivesTheAgentThroughItsSteps(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		name := "sessionless"
		if legacy {
			name = "initialize"
		}
		t.Run(name, func(t *testing.T) {
			h, address := newTestHost(t)
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			tool := readFileTool(t)
			first := runStep(ctx, h, drivenStep("gemini", tool, provider.NewTextMessage("user", "Please read notes.txt")))

			session := connect(t, ctx, address.Endpoint(testKey), "Gemini", legacy)
			listed, err := session.ListTools(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(listed.Tools) != 1 || listed.Tools[0].Name != "read_file" {
				t.Fatalf("tools = %+v", listed.Tools)
			}
			called := make(chan *mcp.CallToolResult, 1)
			go func() {
				result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "read_file", Arguments: map[string]any{"path": "notes.txt"}})
				if err != nil {
					t.Errorf("call: %v", err)
					called <- nil
					return
				}
				called <- result
			}()
			var out stepResult
			select {
			case out = <-first:
			case <-ctx.Done():
				t.Fatal("the step got no call")
			}
			if out.err != nil || len(out.reply.ToolCalls) != 1 {
				t.Fatalf("first step = %+v, %v", out.reply, out.err)
			}
			call := out.reply.ToolCalls[0]
			if call.Function.Name != "read_file" || !strings.Contains(call.Function.Arguments, "notes.txt") {
				t.Fatalf("call = %+v", call)
			}
			second := runStep(ctx, h, drivenStep("gemini", tool,
				provider.NewTextMessage("user", "Please read notes.txt"),
				provider.ChatMessage{Role: "assistant", ToolCalls: []provider.ToolCall{call}},
				provider.ChatMessage{Role: "tool", ToolCallID: call.ID, Content: provider.TextContent("line one")},
			))
			result := <-called
			if result == nil {
				t.FailNow()
			}
			text := resultText(result)
			if result.IsError || !strings.Contains(text, "line one") || !strings.Contains(text, "The person in Crude wrote: Please read notes.txt") {
				t.Fatalf("result = %q (error %v)", text, result.IsError)
			}
			_ = session.Close()
			select {
			case out = <-second:
			case <-ctx.Done():
				t.Fatal("the turn did not end when the app left")
			}
			if out.err != nil || len(out.reply.ToolCalls) != 0 || !strings.HasSuffix(out.reply.Text, "disconnected.") {
				t.Fatalf("last step = %+v, %v", out.reply, out.err)
			}
			models, err := h.listModels(ctx, drivenStep("gemini", tool).Provider)
			if err != nil || len(models) != 1 || models[0].ID != "gemini" {
				t.Fatalf("models = %+v, %v", models, err)
			}
		})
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

func TestStepEndsWhenTheClientNeverConnects(t *testing.T) {
	h, _ := newTestHost(t)
	h.timing.connectWait = 50 * time.Millisecond
	reply, err := h.Step(t.Context(), drivenStep("chatgpt", readFileTool(t), provider.NewTextMessage("user", "hello")))
	if err != nil || !strings.Contains(reply.Text, "is not connected") {
		t.Fatalf("reply = %+v, %v", reply, err)
	}
}

func TestStepStopsWithThePersonsCancel(t *testing.T) {
	h, address := newTestHost(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tool := readFileTool(t)
	step := runStep(ctx, h, drivenStep("gemini", tool))
	session := connect(t, context.Background(), address.Endpoint(testKey), "gemini", true)
	defer session.Close()
	cancel()
	out := <-step
	if out.err == nil {
		t.Fatal("a cancelled step did not stop")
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
