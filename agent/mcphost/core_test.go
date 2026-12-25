package mcphost

import (
	"context"
	"maps"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"crude/agent/provider"
	"crude/agent/session"
	"crude/core"
	"crude/core/coreclient"
	"crude/internal/providersim"
	"crude/internal/testhome"
	"crude/types/setting"
	"crude/workspace"
)

func TestMain(m *testing.M) { testhome.Run(m) }

// An app that connects to Crude's MCP server gets a real Crude session: the
// host starts it in the core like a shell does, the session's own turn loop
// gives its steps to the app, and the app's tool call runs with the agent's
// own tools on the project.

type coreFixture struct {
	core    *core.Runtime
	h       *Host
	address provider.DrivenAddress
	folder  string
	ctx     context.Context
}

func newCoreFixture(t *testing.T) coreFixture { return newCoreFixtureWith(t, func(*session.Config) {}) }

func newCoreFixtureWith(t *testing.T, change func(*session.Config)) coreFixture {
	t.Helper()
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "notes.txt"), []byte("the secret word is lantern\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	address := provider.DrivenAddress{Listen: freeAddress(t), Folder: folder}
	accounts := map[string]provider.Account{"web": {ID: "web", ProviderID: provider.DrivenTemplateID, Label: "Web apps", APIKey: testKey,
		Connection: provider.Template{Name: "MCP client", ProviderURL: address.String(), APIStandard: provider.DrivenProtocolID, AuthType: provider.AuthNone}}}
	home := t.TempDir()
	agents := session.DefaultAgentsConfig()
	profile := agents.Profiles["default"]
	profile.Categories["default"] = session.CategoryConfig{AccountID: "web", Model: "gemini"}
	agents.Profiles["default"] = profile
	cfg := &session.Config{Accounts: maps.Clone(accounts), Agents: agents}
	change(cfg)
	runtime, err := core.New(func(root string) (*workspace.Workspace, error) {
		ws := workspace.NewWorkspace(root, "gemini", "tester", setting.Settings{}, nil)
		ws.SetAppDefaults(setting.App{LocalHistory: setting.LocalHistory{Enabled: "off"}})
		ws.SetBackendConfig(cfg, home)
		return ws, nil
	}, filepath.Join(home, "receipts.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = runtime.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	h := New(Options{
		StorePath: filepath.Join(t.TempDir(), "mcp-clients.json"), Home: t.TempDir(), Version: "test", Logger: testLogger{t},
		Dial: func(ctx context.Context, id string) (*coreclient.Client, error) {
			peer, wire := net.Pipe()
			go func() { _ = core.ServeConnection(context.Background(), runtime, peer) }()
			return coreclient.Dial(ctx, coreclient.SingleCarrier(wire), id)
		},
	})
	h.timing.detachGrace, h.timing.presenceCheck = 100*time.Millisecond, 20*time.Millisecond
	t.Cleanup(h.Close)
	if err := h.Configure(accounts); err != nil {
		t.Fatal(err)
	}

	return coreFixture{core: runtime, h: h, address: address, folder: folder, ctx: ctx}
}

func TestClientDrivesARealCrudeSession(t *testing.T) {
	f := newCoreFixture(t)
	h, address, folder, ctx := f.h, f.address, f.folder, f.ctx
	session := connect(t, ctx, address.Endpoint(testKey), "Gemini", true)
	listed, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range listed.Tools {
		names = append(names, tool.Name)
	}
	if !strings.Contains(" "+strings.Join(names, " ")+" ", " read_file ") {
		t.Fatalf("the app does not see the agent's tools: %v", names)
	}
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "read_file", Arguments: map[string]any{"path": "notes.txt"}})
	if err != nil {
		t.Fatal(err)
	}
	if text := resultText(result); result.IsError || !strings.Contains(text, "lantern") {
		t.Fatalf("read_file result = %q (error %v)", text, result.IsError)
	}
	saved := h.store.account("web").Clients["gemini"]
	if saved.Session == "" || saved.Folder != folder {
		t.Fatalf("the host did not keep the client's session: %+v", saved)
	}
	_ = session.Close()

	// A new connection of the same app continues the same session.
	again := connect(t, ctx, address.Endpoint(testKey), "Gemini", true)
	defer again.Close()
	result, err = again.CallTool(ctx, &mcp.CallToolParams{Name: "read_file", Arguments: map[string]any{"path": "notes.txt"}})
	if err != nil {
		t.Fatal(err)
	}
	if text := resultText(result); result.IsError || !strings.Contains(text, "lantern") {
		t.Fatalf("second read_file result = %q (error %v)", text, result.IsError)
	}
	if next := h.store.account("web").Clients["gemini"]; next.Session != saved.Session {
		t.Fatalf("the app's second connection started another session: %s, then %s", saved.Session, next.Session)
	}
}

// An app that is connected but runs nothing holds neither the agent nor the
// core, so that a person can stop Crude or restart it for a new version.
func TestReleaseEndsAWaitingTurn(t *testing.T) {
	f := newCoreFixture(t)
	session := connect(t, f.ctx, f.address.Endpoint(testKey), "Gemini", true)
	defer session.Close()
	read := func() {
		t.Helper()
		if text := callTool(t, f.ctx, session, "read_file", map[string]any{"path": "notes.txt"}); !strings.Contains(text, "lantern") {
			t.Fatalf("read_file = %q", text)
		}
	}
	read()
	if !f.h.Release() {
		t.Fatal("the host held nothing")
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		status, err := f.core.Status(f.ctx)
		if err == nil && status.Clients == 0 && len(core.BusyWorkspaces(status)) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the app still holds the core: %+v %v", status, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if f.h.Release() {
		t.Fatal("the host released twice")
	}
	read() // the same connection goes on
}

type testLogger struct{ t *testing.T }

func (l testLogger) Info(area, event string, kv ...any) {
	l.t.Log(append([]any{area, event}, kv...)...)
}
func (l testLogger) Warn(area, event string, kv ...any) {
	l.t.Log(append([]any{"WARN", area, event}, kv...)...)
}

// A decision of the driven agent goes to the person in the app as an MCP
// form when the app takes forms; their answer is the person's answer in
// Crude.
func TestAppAnswersTheAgentsApproval(t *testing.T) {
	for _, answer := range []string{"Allow once", "decline"} {
		t.Run(answer, func(t *testing.T) {
			f := newCoreFixture(t)
			asked := make(chan string, 4)
			client := mcp.NewClient(&mcp.Implementation{Name: "Gemini", Version: "1"}, &mcp.ClientOptions{
				ElicitationHandler: func(_ context.Context, request *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
					asked <- request.Params.Message
					if answer == "decline" {
						return &mcp.ElicitResult{Action: "decline"}, nil
					}
					return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"answer": answer}}, nil
				},
			})
			session, err := client.Connect(f.ctx, &mcp.StreamableClientTransport{Endpoint: f.address.Endpoint(testKey), MaxRetries: -1}, &mcp.ClientSessionOptions{ProtocolVersion: "2025-06-18"})
			if err != nil {
				t.Fatal(err)
			}
			defer session.Close()
			if _, err := session.ListTools(f.ctx, nil); err != nil {
				t.Fatal(err)
			}
			result, err := session.CallTool(f.ctx, &mcp.CallToolParams{Name: "write_file", Arguments: map[string]any{"path": "out.txt", "content": "written over MCP\n"}})
			if err != nil {
				t.Fatal(err)
			}
			select {
			case message := <-asked:
				if !strings.Contains(message, "Crude asks you") {
					t.Fatalf("form message = %q", message)
				}
			default:
				t.Fatal("the app was not asked")
			}
			_, statErr := os.Stat(filepath.Join(f.folder, "out.txt"))
			text := resultText(result)
			if answer == "decline" {
				if statErr == nil || !result.IsError {
					t.Fatalf("a declined write ran: %q (error %v)", text, result.IsError)
				}
				return
			}
			if statErr != nil || result.IsError {
				t.Fatalf("an allowed write did not run: %q (error %v, stat %v)", text, result.IsError, statErr)
			}
		})
	}
}

// The person gives the work to the app, so Auto Review does not see what they
// asked for. It hears that an app gives the work, and Crude's own start message
// is not shown to it as a request of the person.
func TestReviewKnowsThatAnAppGivesTheWork(t *testing.T) {
	seen := make(chan string, 4)
	server := providersim.New(t)
	server.Respond(func(request providersim.Request) providersim.Turn {
		seen <- string(request.Raw)
		return providersim.Text(`{"risk_level":"medium","user_authorization":"unknown","outcome":"allow","rationale":"Ordinary project work."}`)
	})
	f := newCoreFixtureWith(t, func(cfg *session.Config) {
		cfg.Accounts["review"] = provider.Account{ID: "review", ProviderID: "openai", APIKey: "review-key", Label: "Review",
			Connection: provider.Template{Name: "review", ProviderURL: server.BaseURL(providersim.Chat), APIStandard: "openai", AuthType: provider.AuthProtocol}}
		cfg.Safety.AutoPermission = setting.AutoPermission{Enabled: "on", AccountID: "review", Model: "review-model", MaxAttempts: 1}
	})
	app := connect(t, f.ctx, f.address.Endpoint(testKey), "Gemini", true)
	defer app.Close()
	result, err := app.CallTool(f.ctx, &mcp.CallToolParams{Name: "write_file", Arguments: map[string]any{"path": "out.txt", "content": "written over MCP\n"}})
	if err != nil || result.IsError {
		t.Fatalf("write_file = %+v %v", result, err)
	}
	if _, err := os.Stat(filepath.Join(f.folder, "out.txt")); err != nil {
		t.Fatal(err)
	}
	select {
	case request := <-seen:
		// The request holds the review as JSON text, so its quotes are escaped.
		if plain := strings.ReplaceAll(request, `\`, ""); !strings.Contains(plain, `"driven_by_app":true`) || strings.Contains(plain, "connected over MCP") {
			t.Fatalf("the reviewer saw %s", request)
		}
	default:
		t.Fatal("Auto Review did not run")
	}
}
