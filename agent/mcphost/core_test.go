package mcphost

import (
	"context"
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
	"crude/internal/testhome"
	"crude/types/setting"
	"crude/workspace"
)

func TestMain(m *testing.M) { testhome.Run(m) }

// An app that connects to Crude's MCP server gets a real Crude session: the
// host starts it in the core like a shell does, the session's own turn loop
// gives its steps to the app, and the app's tool call runs with the agent's
// own tools on the project.
func TestClientDrivesARealCrudeSession(t *testing.T) {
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
	cfg := &session.Config{Accounts: accounts, Agents: agents}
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
	defer cancel()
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

type testLogger struct{ t *testing.T }

func (l testLogger) Info(area, event string, kv ...any) {
	l.t.Log(append([]any{area, event}, kv...)...)
}
func (l testLogger) Warn(area, event string, kv ...any) {
	l.t.Log(append([]any{"WARN", area, event}, kv...)...)
}
