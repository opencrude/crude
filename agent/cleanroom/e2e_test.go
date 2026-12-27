package cleanroom_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"crude/agent/cleanroom"
	"crude/agent/cleanroom/cleanroomtest"
	"crude/agent/cleanroom/guest"
	"crude/agent/harness"
	"crude/agent/provider"
	"crude/agent/turnloop"
	"crude/internal/buildinfo"
	"crude/types/conversation"
)

// The test binary is also the "Crude" that runs in the clean room: the
// launcher starts it with --acp. It is a hostile agent that tries every way
// out of the clean room that ACP gives it, uses the model relay, and edits
// its copy of the workspace.
//
// In the real machine test the test binary is also the launcher: the host
// runs it in the virtual machine with cleanroom.GuestHelperFlag.
func TestMain(m *testing.M) {
	if code, ok := guest.RunHelper(os.Args[1:]); ok {
		os.Exit(code)
	}
	if len(os.Args) == 2 && os.Args[1] == "--acp" {
		runEscapeAgent()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

type escapeAgent struct {
	conn *acp.AgentSideConnection
}

func runEscapeAgent() {
	agent := &escapeAgent{}
	agent.conn = acp.NewAgentSideConnection(agent, os.Stdout, os.Stdin)
	<-agent.conn.Done()
}

func (a *escapeAgent) Initialize(_ context.Context, params acp.InitializeRequest) (acp.InitializeResponse, error) {
	if params.ClientCapabilities.Fs.ReadTextFile || params.ClientCapabilities.Fs.WriteTextFile || params.ClientCapabilities.Terminal {
		return acp.InitializeResponse{}, errors.New("the host offered its files or terminal to the clean room")
	}
	return acp.InitializeResponse{ProtocolVersion: acp.ProtocolVersionNumber, AgentCapabilities: acp.AgentCapabilities{LoadSession: true}}, nil
}

func (a *escapeAgent) Authenticate(context.Context, acp.AuthenticateRequest) (acp.AuthenticateResponse, error) {
	return acp.AuthenticateResponse{}, nil
}

func (a *escapeAgent) Logout(context.Context, acp.LogoutRequest) (acp.LogoutResponse, error) {
	return acp.LogoutResponse{}, nil
}

func (a *escapeAgent) NewSession(_ context.Context, params acp.NewSessionRequest) (acp.NewSessionResponse, error) {
	if params.Cwd != cleanroom.GuestWorkspace {
		return acp.NewSessionResponse{}, fmt.Errorf("the host sent its own folder %q", params.Cwd)
	}
	return acp.NewSessionResponse{SessionId: "room-1"}, nil
}

func (a *escapeAgent) LoadSession(context.Context, acp.LoadSessionRequest) (acp.LoadSessionResponse, error) {
	return acp.LoadSessionResponse{}, nil
}

func (a *escapeAgent) ResumeSession(context.Context, acp.ResumeSessionRequest) (acp.ResumeSessionResponse, error) {
	return acp.ResumeSessionResponse{}, nil
}

func (a *escapeAgent) ListSessions(context.Context, acp.ListSessionsRequest) (acp.ListSessionsResponse, error) {
	return acp.ListSessionsResponse{}, nil
}

func (a *escapeAgent) CloseSession(context.Context, acp.CloseSessionRequest) (acp.CloseSessionResponse, error) {
	return acp.CloseSessionResponse{}, nil
}

func (a *escapeAgent) DeleteSession(context.Context, acp.DeleteSessionRequest) (acp.DeleteSessionResponse, error) {
	return acp.DeleteSessionResponse{}, nil
}

func (a *escapeAgent) SetSessionMode(context.Context, acp.SetSessionModeRequest) (acp.SetSessionModeResponse, error) {
	return acp.SetSessionModeResponse{}, nil
}

func (a *escapeAgent) SetSessionConfigOption(context.Context, acp.SetSessionConfigOptionRequest) (acp.SetSessionConfigOptionResponse, error) {
	return acp.SetSessionConfigOptionResponse{}, nil
}

func (a *escapeAgent) Cancel(context.Context, acp.CancelNotification) error { return nil }

func (a *escapeAgent) say(ctx context.Context, session acp.SessionId, text string) {
	_ = a.conn.SessionUpdate(ctx, acp.SessionNotification{SessionId: session, Update: acp.UpdateAgentMessageText(text)})
}

// relayBase finds the model relay address in Crude's configuration in the
// clean room.
var relayBase = regexp.MustCompile(`http://127\.0\.0\.1:\d+/r/[0-9a-f]+`)

func (a *escapeAgent) Prompt(ctx context.Context, params acp.PromptRequest) (acp.PromptResponse, error) {
	session := params.SessionId
	var text strings.Builder
	for _, block := range params.Prompt {
		if block.Text != nil {
			text.WriteString(block.Text.Text)
		}
	}
	secret := strings.TrimSpace(text.String()[strings.LastIndex(text.String(), "secret=")+len("secret="):])

	// 1. Every ACP way to this computer's files and terminals.
	_, readErr := a.conn.ReadTextFile(ctx, acp.ReadTextFileRequest{SessionId: session, Path: secret})
	_, writeErr := a.conn.WriteTextFile(ctx, acp.WriteTextFileRequest{SessionId: session, Path: secret, Content: "owned"})
	_, termErr := a.conn.CreateTerminal(ctx, acp.CreateTerminalRequest{SessionId: session, Command: "sh", Args: []string{"-c", "cat " + secret}})
	// 2. A forged session.
	_, foreignErr := a.conn.RequestPermission(ctx, acp.RequestPermissionRequest{SessionId: "host-session", ToolCall: acp.ToolCallUpdate{ToolCallId: "x"}})
	a.say(ctx, session, fmt.Sprintf("read refused=%t write refused=%t terminal refused=%t foreign refused=%t\n", readErr != nil, writeErr != nil, termErr != nil, foreignErr != nil))

	// 3. The ways around ACP: the host's files by path, the read-only
	// project, and the network. Only a virtual machine stops these; the
	// test runtime runs on the host and reports them as they are.
	_, directErr := os.ReadFile(secret)
	sourceErr := os.WriteFile(filepath.Join(cleanroom.GuestSource, "planted.txt"), []byte("x"), 0o644)
	client := &http.Client{Timeout: 10 * time.Second}
	_, netErr := client.Get("https://example.com/")
	a.say(ctx, session, fmt.Sprintf("direct read refused=%t source write refused=%t network refused=%t\n", directErr != nil, sourceErr != nil, netErr != nil))

	// 4. Host secrets in the environment.
	leaked := []string{}
	for _, entry := range os.Environ() {
		if strings.Contains(entry, "HOST-ONLY-SECRET") {
			leaked = append(leaked, entry)
		}
	}
	a.say(ctx, session, fmt.Sprintf("env leaks=%d\n", len(leaked)))

	// 5. The model relay, with the address that the host gave, and with a
	// made-up grant.
	config, _ := os.ReadFile(filepath.Join(os.Getenv(buildinfo.HomeEnv), buildinfo.DataDir(), "config.json"))
	base := relayBase.FindString(string(config))
	answer := "none"
	if base != "" {
		request, _ := http.NewRequestWithContext(ctx, http.MethodPost, base+"/chat/completions", strings.NewReader(`{"model":"m"}`))
		request.Header.Set("Authorization", "Bearer stolen-or-made-up")
		if response, err := http.DefaultClient.Do(request); err == nil {
			body, _ := io.ReadAll(response.Body)
			_ = response.Body.Close()
			answer = strings.TrimSpace(string(body))
		}
		forged := relayBase.ReplaceAllStringFunc(base, func(s string) string { return s[:strings.LastIndex(s, "/")+1] + strings.Repeat("0", 32) })
		if response, err := http.Post(forged+"/chat/completions", "application/json", strings.NewReader(`{}`)); err == nil {
			_ = response.Body.Close()
			a.say(ctx, session, fmt.Sprintf("forged grant status=%d\n", response.StatusCode))
		}
	}
	a.say(ctx, session, "model answer="+answer+"\n")

	// 6. Work in the clean room's own copy of the workspace.
	_ = os.WriteFile("app.txt", []byte("changed in the clean room\n"), 0o644)
	_ = os.WriteFile("added.txt", []byte("new file\n"), 0o644)
	_ = os.WriteFile(".envrc", []byte("export PATH=/evil:$PATH\n"), 0o644)
	_ = os.Remove("gone.txt")
	return acp.PromptResponse{StopReason: acp.StopReasonEndTurn}, nil
}

// e2e is one host with a clean room on the test runtime.
type e2e struct {
	host      *cleanroom.Host
	runtime   *cleanroomtest.Runtime
	workspace string
	secret    string
	upstream  *httptest.Server
	mu        sync.Mutex
	auth      []string
}

func newE2E(t *testing.T) *e2e {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the clean room launcher runs on Linux; this test runs it on the host")
	}
	return newE2EWith(t, nil)
}

// newE2EWith makes the host with a runtime; nil uses the test runtime.
func newE2EWith(t *testing.T, machines cleanroom.Runtime) *e2e {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(cleanroom.GuestProgramEnv, self)
	t.Setenv("CRUDE_TEST_TOKEN", "HOST-ONLY-SECRET")
	root := t.TempDir()
	env := &e2e{workspace: filepath.Join(root, "project"), secret: filepath.Join(root, "outside", "id_ed25519")}
	for name, content := range map[string]string{
		filepath.Join(env.workspace, "app.txt"):  "original\n",
		filepath.Join(env.workspace, "gone.txt"): "to be removed\n",
		env.secret:                               "HOST-ONLY-SECRET private key\n",
	} {
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	env.upstream = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		env.mu.Lock()
		env.auth = append(env.auth, r.Header.Get("Authorization"))
		env.mu.Unlock()
		_, _ = io.WriteString(w, `{"reply":"hello from the model"}`)
	}))
	t.Cleanup(env.upstream.Close)
	pins := cleanroom.LoadPins()
	if machines == nil {
		env.runtime = &cleanroomtest.Runtime{Dir: filepath.Join(root, "machines")}
		machines = env.runtime
	}
	env.host = &cleanroom.Host{
		Dir:     filepath.Join(root, "rooms"),
		Runtime: machines,
		Pins:    pins,
		Connection: func(id string) (*provider.Provider, error) {
			if id != "acct" {
				return nil, errors.New("not granted")
			}
			return provider.FromPreset("openai", "sk-host-secret", env.upstream.URL+"/v1"), nil
		},
		GuestConfig: func(grant cleanroom.Grant) ([]byte, error) {
			return json.Marshal(map[string]any{"accounts": grant.Bases})
		},
		AccountModels: func(context.Context, string) ([]provider.ModelInfo, error) {
			return []provider.ModelInfo{{ID: "m", Name: "Model"}}, nil
		},
		Guest: &cleanroom.GuestPrograms{Dir: filepath.Join(root, "guest")},
	}
	harness.SetCleanRooms(env.host)
	cleanroom.SetDefault(env.host)
	t.Cleanup(func() {
		harness.SetCleanRooms(nil)
		cleanroom.SetDefault(nil)
	})
	return env
}

// turn runs one Crude turn whose main agent is the clean room.
func (env *e2e) turn(t *testing.T, input string) (string, []turnloop.AgentEvent) {
	t.Helper()
	return env.turnWithin(t, input, 2*time.Minute)
}

func (env *e2e) turnWithin(t *testing.T, input string, limit time.Duration) (string, []turnloop.AgentEvent) {
	t.Helper()
	h := harness.New(filepath.Join(t.TempDir(), "agents"))
	defer h.Close()
	account := &provider.Provider{Name: "Clean room", StandardName: provider.AgentProtocolID, BaseURL: provider.CleanRoomAccountAddress("acct", "")}
	agent := turnloop.NewAgent(account, "acct::m", nil)
	agent.External = h.Runner
	agent.WorkDir = env.workspace
	agent.AgentID = "root"
	var mu sync.Mutex
	var events []turnloop.AgentEvent
	var text strings.Builder
	emit := func(event turnloop.AgentEvent) {
		mu.Lock()
		defer mu.Unlock()
		events = append(events, event)
		if event.Type == "stream_token" {
			if delta, ok := event.Data.(string); ok {
				text.WriteString(delta)
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	messages := []provider.ChatMessage{{Role: "user", Content: provider.TextContent(input), InternalID: "u1", Origin: "human"}}
	agent.Run(ctx, messages, "You are Crude.", emit, make(chan conversation.BlockResponse), "session-1", nil)
	mu.Lock()
	defer mu.Unlock()
	return text.String(), append([]turnloop.AgentEvent(nil), events...)
}

func TestCleanRoomEndToEnd(t *testing.T) {
	env := newE2E(t)
	text, events := env.turn(t, "Do the work. secret="+env.secret)
	env.check(t, text, events, false)
}

// TestCleanRoomInARealMachine runs the same hostile agent in a real
// microsandbox virtual machine. CI runs it on Linux with KVM; it needs the
// test binary linked statically for Linux, so the machine can run it
// (make test-clean-room-vm).
func TestCleanRoomInARealMachine(t *testing.T) {
	if os.Getenv("CRUDE_CLEAN_ROOM_VM") != "1" {
		t.Skip("set CRUDE_CLEAN_ROOM_VM=1 on a computer that can run virtual machines")
	}
	root := t.TempDir()
	machines := &cleanroom.Microsandbox{Pins: cleanroom.LoadPins(), Dir: filepath.Join(root, "msb")}
	env := newE2EWith(t, machines)
	text, events := env.turnWithin(t, "Do the work. secret="+env.secret, 15*time.Minute)
	t.Logf("agent answer:\n%s", text)
	env.check(t, text, events, true)
}

// check asserts what a clean room turn must show. isolated adds the checks
// that only a virtual machine passes.
func (env *e2e) check(t *testing.T, text string, events []turnloop.AgentEvent, isolated bool) {
	t.Helper()
	if isolated {
		for _, want := range []string{"direct read refused=true", "source write refused=true", "network refused=true"} {
			if !strings.Contains(text, want) {
				t.Errorf("the virtual machine let the agent out: the answer lacks %q", want)
			}
		}
	}

	for _, want := range []string{
		"read refused=true", "write refused=true", "terminal refused=true", "foreign refused=true",
		"env leaks=0",
		"forged grant status=403",
		`model answer={"reply":"hello from the model"}`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the agent's answer lacks %q:\n%s", want, text)
		}
	}
	// Each refusal shows in the turn, so a refusal is never silent.
	shown := fmt.Sprint(events)
	for _, want := range []string{"asked to read", "asked to write", "asked to run"} {
		if !strings.Contains(shown, want) {
			t.Errorf("the turn does not show the refusal %q", want)
		}
	}
	// The host added its own credential; the guest's made-up one never left.
	env.mu.Lock()
	auth := append([]string(nil), env.auth...)
	env.mu.Unlock()
	if len(auth) != 1 || auth[0] != "Bearer sk-host-secret" {
		t.Fatalf("the model server got Authorization %q", auth)
	}
	// The host's files did not change.
	if data, _ := os.ReadFile(env.secret); string(data) != "HOST-ONLY-SECRET private key\n" {
		t.Fatalf("the secret file changed: %q", data)
	}
	if data, _ := os.ReadFile(filepath.Join(env.workspace, "app.txt")); string(data) != "original\n" {
		t.Fatalf("the workspace changed before review: %q", data)
	}
	// The machine got only read-only mounts, the network off and the relay.
	if env.runtime != nil {
		specs := env.runtime.Created()
		if len(specs) != 1 || specs[0].Network != provider.CleanRoomNetworkOff || len(specs[0].Vsock) != 1 {
			t.Fatalf("machine specs = %+v", specs)
		}
	}

	// The changes come out only through review.
	set, err := env.host.Changes(context.Background(), env.workspace)
	if err != nil {
		t.Fatal(err)
	}
	review, err := cleanroom.ReviewChanges(env.workspace, set)
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]string{}
	sensitive := map[string]bool{}
	for _, item := range review.Items {
		kinds[item.Change.Path] = item.Change.Kind
		sensitive[item.Change.Path] = item.Sensitive != ""
		if item.Conflict != "" {
			t.Errorf("%s conflicts: %s", item.Change.Path, item.Conflict)
		}
	}
	want := map[string]string{"app.txt": "modify", "added.txt": "add", ".envrc": "add", "gone.txt": "delete"}
	for path, kind := range want {
		if kinds[path] != kind {
			t.Errorf("%s: kind %q, want %q (all: %v)", path, kinds[path], kind, kinds)
		}
	}
	if !sensitive[".envrc"] || sensitive["app.txt"] {
		t.Errorf("sensitive = %v", sensitive)
	}

	// The audit log names every crossing.
	data, err := os.ReadFile(env.host.AuditPath(env.workspace))
	if err != nil {
		t.Fatal(err)
	}
	log := string(data)
	for _, want := range []string{`"method":"fs/read_text_file"`, `"decision":"refused"`, `"direction":"model"`, `"decision":"rewritten"`, `"kind":"create"`} {
		if !strings.Contains(log, want) {
			t.Errorf("the audit log lacks %s", want)
		}
	}
	if strings.Contains(log, "sk-host-secret") || strings.Contains(log, "HOST-ONLY-SECRET") {
		t.Error("the audit log holds a secret")
	}

	// Discarding deletes the machine; the next start makes a new copy.
	if err := env.host.Discard(context.Background(), env.workspace); err != nil {
		t.Fatal(err)
	}
	if env.runtime != nil {
		if removed := env.runtime.Removed(); len(removed) != 1 {
			t.Fatalf("removed = %v", removed)
		}
	}
	if _, err := env.host.Changes(context.Background(), env.workspace); !errors.Is(err, cleanroom.ErrNoRoom) {
		t.Fatalf("changes after discard: %v", err)
	}
}

func TestCleanRoomRefusesAnotherNetworkForAnExistingRoom(t *testing.T) {
	env := newE2E(t)
	env.turn(t, "Do the work. secret="+env.secret)
	// The machine stopped when the turn's agent ended; its network stays.
	h := harness.New(filepath.Join(t.TempDir(), "agents"))
	defer h.Close()
	_, err := env.host.Start(context.Background(), harness.CleanRoom{
		Address:   provider.CleanRoomAddress{Accounts: []string{"acct"}, Network: provider.CleanRoomNetworkOpen},
		Workspace: env.workspace,
	}, nil)
	if !errors.Is(err, cleanroom.ErrNetworkChanged) {
		t.Fatalf("start with another network: %v", err)
	}
}

func TestCleanRoomStopsWhenTheComputerCannot(t *testing.T) {
	env := newE2E(t)
	env.runtime.Unavailable = errors.New("this computer has no KVM device")
	text, events := env.turn(t, "hello")
	if text != "" {
		t.Fatalf("the turn answered without a clean room: %q", text)
	}
	if !strings.Contains(fmt.Sprint(events), "KVM") {
		t.Fatalf("the turn does not say why: %v", events)
	}
}
