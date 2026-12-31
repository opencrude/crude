package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"
)

// The test binary is also a small ACP agent and a small terminal program.
// Tests start it again with one of these variables set.
const (
	fakeAgentEnv = "CRUDE_FAKE_ACP_AGENT"
	fakeLogEnv   = "CRUDE_FAKE_ACP_LOG"
	fakeEchoEnv  = "CRUDE_FAKE_ECHO"
	// fakeTouchEnv names a file that the small terminal program creates, so
	// a test can see whether a command ran at all.
	fakeTouchEnv = "CRUDE_FAKE_TOUCH"
	// fakeSlowInitEnv makes the fake agent hold its initialize answer, so a
	// test can close Crude while the agent starts.
	fakeSlowInitEnv = "CRUDE_FAKE_SLOW_INIT"
	// fakeWireEnv names a folder where each fake agent writes every line
	// that it reads from Crude and writes to Crude, for the client
	// conformance test.
	fakeWireEnv = "CRUDE_FAKE_ACP_WIRE"
	// fakeAuthEnv makes the fake agent ask for a sign-in before its first
	// session: "agent" offers a sign-in through authenticate, "terminal"
	// only one in a terminal.
	fakeAuthEnv = "CRUDE_FAKE_ACP_AUTH"
	// fakeOfferEnv lists what the fake agent offers besides the basic
	// protocol: "steer", "http" for HTTP tool servers, "system" for a system
	// prompt and "commands" for a slash command.
	fakeOfferEnv = "CRUDE_FAKE_ACP_OFFER"
)

// fakeCommands are the slash commands of a fake agent that offers some.
func fakeCommands() []acp.AvailableCommand {
	return []acp.AvailableCommand{
		{Name: "review", Description: "Review the changes\nin detail", Input: &acp.AvailableCommandInput{Unstructured: &acp.UnstructuredCommandInput{Hint: "what to review"}}},
		{Name: "status", Description: "Show the state"},
	}
}

func fakeOffers(name string) bool {
	return slices.Contains(strings.Split(os.Getenv(fakeOfferEnv), ","), name)
}

func TestMain(m *testing.M) {
	// The stdio side of Crude's tool server is this program again.
	if code, ok := RunHelper(os.Args[1:]); ok {
		os.Exit(code)
	}
	if os.Getenv(fakeAgentEnv) != "" {
		runFakeAgent()
		os.Exit(0)
	}
	if path := os.Getenv(fakeTouchEnv); path != "" {
		_ = os.WriteFile(path, []byte("ran"), 0o600)
		os.Exit(0)
	}
	if text := os.Getenv(fakeEchoEnv); text != "" {
		fmt.Print(text)
		os.Exit(3)
	}
	os.Exit(m.Run())
}

// fakeLogEntry is one call that the fake agent got. Tests read the log to
// see what Crude sent.
type fakeLogEntry struct {
	Method  string `json:"method"`
	Session string `json:"session,omitempty"`
	Text    string `json:"text,omitempty"`
	Value   string `json:"value,omitempty"`
}

func readFakeLog(t *testing.T, path string) []fakeLogEntry {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var entries []fakeLogEntry
	for line := range strings.SplitSeq(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		var entry fakeLogEntry
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("fake log line %q: %v", line, err)
		}
		entries = append(entries, entry)
	}
	return entries
}

type fakeAgent struct {
	conn     *acp.AgentSideConnection
	logMu    sync.Mutex
	logPath  string
	sessions map[acp.SessionId]string
	resumed  map[acp.SessionId]bool
	mu       sync.Mutex
	next     int
	signedIn bool
	// servers are the tool servers that Crude gave each session.
	servers map[acp.SessionId][]acp.McpServer
	// steering receives input for the turn that runs.
	steering chan string
	running  bool
}

func runFakeAgent() {
	agent := &fakeAgent{logPath: os.Getenv(fakeLogEnv), sessions: map[acp.SessionId]string{}, servers: map[acp.SessionId][]acp.McpServer{}, steering: make(chan string, 8)}
	var in io.Reader = os.Stdin
	var out io.Writer = os.Stdout
	if dir := os.Getenv(fakeWireEnv); dir != "" {
		if file, err := os.CreateTemp(dir, "wire-*.log"); err == nil {
			defer file.Close()
			wire := &wireLog{file: file}
			in = io.TeeReader(os.Stdin, &wireSide{log: wire, prefix: "C "})
			// The log comes first, so an answer is never logged before its request.
			out = io.MultiWriter(&wireSide{log: wire, prefix: "A "}, os.Stdout)
		}
	}
	agent.conn = acp.NewAgentSideConnection(agent, out, in)
	<-agent.conn.Done()
}

// wireLog keeps the lines of both directions of one agent's connection.
type wireLog struct {
	mu   sync.Mutex
	file *os.File
}

// wireSide writes one direction's complete lines, each with its prefix.
type wireSide struct {
	log     *wireLog
	prefix  string
	partial []byte
}

func (w *wireSide) Write(data []byte) (int, error) {
	w.partial = append(w.partial, data...)
	for {
		i := bytes.IndexByte(w.partial, '\n')
		if i < 0 {
			return len(data), nil
		}
		w.log.mu.Lock()
		_, _ = w.log.file.Write(append([]byte(w.prefix), w.partial[:i+1]...))
		w.log.mu.Unlock()
		w.partial = w.partial[i+1:]
	}
}

func (f *fakeAgent) log(entry fakeLogEntry) {
	if f.logPath == "" {
		return
	}
	f.logMu.Lock()
	defer f.logMu.Unlock()
	data, _ := json.Marshal(entry)
	file, err := os.OpenFile(f.logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer file.Close()
	_, _ = file.Write(append(data, '\n'))
}

func fakeModelOption(current string) []acp.SessionConfigOption {
	category := acp.SessionConfigOptionCategoryModel
	return []acp.SessionConfigOption{{Select: &acp.SessionConfigOptionSelect{
		Category:     &category,
		Id:           "model",
		Name:         "Model",
		CurrentValue: acp.SessionConfigValueId(current),
		Options: acp.SessionConfigSelectOptions{Ungrouped: &acp.SessionConfigSelectOptionsUngrouped{
			{Value: "fast", Name: "Fast"},
			{Value: "deep", Name: "Deep"},
		}},
	}}}
}

func (f *fakeAgent) Initialize(ctx context.Context, request acp.InitializeRequest) (acp.InitializeResponse, error) {
	capabilities, _ := json.Marshal(request.ClientCapabilities)
	cwd, _ := os.Getwd()
	f.log(fakeLogEntry{Method: "initialize", Text: cwd, Value: string(capabilities)})
	if fakeOffers("account") {
		f.log(fakeLogEntry{Method: "account", Text: os.Getenv("GEMINI_MODEL"), Value: os.Getenv("GEMINI_API_KEY")})
	}
	if os.Getenv(fakeSlowInitEnv) != "" {
		select {
		case <-ctx.Done():
		case <-time.After(time.Minute):
		}
	}
	response := acp.InitializeResponse{
		ProtocolVersion: acp.ProtocolVersionNumber,
		AgentCapabilities: acp.AgentCapabilities{
			LoadSession:         true,
			PromptCapabilities:  acp.PromptCapabilities{Image: true, EmbeddedContext: true},
			SessionCapabilities: acp.SessionCapabilities{Resume: &acp.SessionResumeCapabilities{}, Close: &acp.SessionCloseCapabilities{}, List: &acp.SessionListCapabilities{}},
		},
		AuthMethods: fakeAuthMethods(),
	}
	if fakeOffers("quota") {
		response.AgentCapabilities.Quota = &acp.QuotaCapabilities{}
	}
	if fakeOffers("steer") {
		response.Meta = acp.Meta{"steering": json.RawMessage(`{"supported":true}`)}
	}
	if fakeOffers("http") {
		response.AgentCapabilities.McpCapabilities.Http = true
	}
	if fakeOffers("system") {
		response.AgentCapabilities.SessionCapabilities.SystemPrompt = &acp.SessionSystemPromptCapabilities{}
	}
	return response, nil
}

func fakeAuthMethods() []acp.AuthMethod {
	switch os.Getenv(fakeAuthEnv) {
	case "agent":
		return []acp.AuthMethod{{Agent: &acp.AuthMethodAgent{Id: "fake-login", Name: "Sign in"}}}
	case "terminal":
		return []acp.AuthMethod{{Terminal: &acp.AuthMethodTerminalInline{Id: "fake-terminal", Name: "Sign in", Type: "terminal", Args: []string{"login"}}}}
	}
	return []acp.AuthMethod{}
}

func (f *fakeAgent) Authenticate(_ context.Context, params acp.AuthenticateRequest) (acp.AuthenticateResponse, error) {
	f.log(fakeLogEntry{Method: "authenticate", Value: string(params.MethodId)})
	if params.MethodId != "fake-login" {
		return acp.AuthenticateResponse{}, acp.NewInvalidParams(map[string]string{"methodId": "unknown"})
	}
	f.mu.Lock()
	f.signedIn = true
	f.mu.Unlock()
	return acp.AuthenticateResponse{}, nil
}

// needsSignIn refuses a session until the person signed in.
func (f *fakeAgent) needsSignIn() error {
	if os.Getenv(fakeAuthEnv) == "" {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.signedIn {
		return nil
	}
	return acp.NewAuthRequired(map[string]string{"reason": "sign in first"})
}

func (f *fakeAgent) Logout(context.Context, acp.LogoutRequest) (acp.LogoutResponse, error) {
	return acp.LogoutResponse{}, nil
}

func (f *fakeAgent) NewSession(_ context.Context, params acp.NewSessionRequest) (acp.NewSessionResponse, error) {
	if err := f.needsSignIn(); err != nil {
		f.log(fakeLogEntry{Method: "new-refused"})
		return acp.NewSessionResponse{}, err
	}
	f.mu.Lock()
	id := acp.SessionId("")
	for id == "" || f.resumed[id] {
		f.next++
		id = acp.SessionId(fmt.Sprintf("fake-%d", f.next))
	}
	f.sessions[id] = "fast"
	f.mu.Unlock()
	f.log(fakeLogEntry{Method: "new", Session: string(id), Text: params.Cwd})
	f.setUp(id, params.McpServers, params.SystemPrompt)
	return acp.NewSessionResponse{SessionId: id, ConfigOptions: fakeModelOption("fast"), Modes: fakeModes()}, nil
}

// fakePastSession is a session that the fake agent keeps in its own history,
// as if the person used the agent program without Crude.
const fakePastSession = "past-1"

func (f *fakeAgent) LoadSession(ctx context.Context, params acp.LoadSessionRequest) (acp.LoadSessionResponse, error) {
	f.log(fakeLogEntry{Method: "load", Session: string(params.SessionId)})
	switch params.SessionId {
	case fakePastSession:
		f.replayPast(ctx, params.SessionId)
	case fakeReviewSession:
		f.replayReview(ctx, params.SessionId)
	}
	return acp.LoadSessionResponse{}, nil
}

// replayPast sends the history of the past session, as an agent does when it
// loads a session.
func (f *fakeAgent) replayPast(ctx context.Context, session acp.SessionId) {
	f.update(ctx, session, acp.UpdateUserMessageText("Find the login bug"))
	f.update(ctx, session, acp.UpdateAgentThoughtText("Read the handler."))
	f.update(ctx, session, acp.StartToolCall("read-1", "Read login.go",
		acp.WithStartKind(acp.ToolKindRead),
		acp.WithStartStatus(acp.ToolCallStatusPending),
		acp.WithStartLocations([]acp.ToolCallLocation{{Path: "/src/login.go"}}),
	))
	f.update(ctx, session, acp.UpdateToolCall("read-1",
		acp.WithUpdateStatus(acp.ToolCallStatusCompleted),
		acp.WithUpdateContent([]acp.ToolCallContent{acp.ToolContent(acp.TextBlock("func login() {}"))}),
	))
	f.update(ctx, session, acp.UpdateAgentMessageText("The bug is in "))
	f.update(ctx, session, acp.UpdateAgentMessageText("login.go."))
	f.update(ctx, session, acp.UpdatePlan(acp.PlanEntry{Content: "Fix it", Priority: acp.PlanEntryPriorityHigh, Status: acp.PlanEntryStatusPending}))
	f.update(ctx, session, acp.UpdateUserMessageText("Thanks"))
	f.update(ctx, session, acp.UpdateAgentMessageText("You are welcome."))
}

// fakeReviewSession replays what a review of the import found lost: two user
// messages streamed back to back, an image of the second one, a tool result
// longer than any display limit, and an assistant message whose tool output
// has raw metadata beside the text that the agent shows.
const fakeReviewSession = "past-review"

// fakePNG is a 1x1 PNG.
const fakePNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg=="

// fakeBigOutput is 65,530 x and THEEND: 65,536 bytes.
var fakeBigOutput = strings.Repeat("x", 65530) + "THEEND"

func withMessageID(update acp.SessionUpdate, id string) acp.SessionUpdate {
	message := acp.MessageId(id)
	switch {
	case update.UserMessageChunk != nil:
		update.UserMessageChunk.MessageId = &message
	case update.AgentMessageChunk != nil:
		update.AgentMessageChunk.MessageId = &message
	}
	return update
}

func (f *fakeAgent) replayReview(ctx context.Context, session acp.SessionId) {
	f.update(ctx, session, withMessageID(acp.UpdateUserMessageText("First."), "u1"))
	f.update(ctx, session, withMessageID(acp.UpdateUserMessageText("Second."), "u2"))
	f.update(ctx, session, withMessageID(acp.UpdateUserMessage(acp.ImageBlock(fakePNG, "image/png")), "u2"))
	f.update(ctx, session, withMessageID(acp.UpdateAgentMessageText("Reading it."), "a1"))
	f.update(ctx, session, acp.StartToolCall("big-1", "Print the file",
		acp.WithStartKind(acp.ToolKindExecute),
		acp.WithStartStatus(acp.ToolCallStatusPending),
		acp.WithStartRawInput(map[string]any{"command": "cat big.txt"}),
	))
	f.update(ctx, session, acp.UpdateToolCall("big-1",
		acp.WithUpdateStatus(acp.ToolCallStatusCompleted),
		acp.WithUpdateContent([]acp.ToolCallContent{acp.ToolContent(acp.TextBlock("Printed big.txt"))}),
		acp.WithUpdateRawOutput(map[string]any{"output": fakeBigOutput, "metadata": map[string]any{"exit": 0, "truncated": false}}),
	))
	f.update(ctx, session, withMessageID(acp.UpdateAgentMessageText("Done."), "a2"))
	f.update(ctx, session, acp.UpdatePlan(acp.PlanEntry{Content: "Check the file", Priority: acp.PlanEntryPriorityHigh, Status: acp.PlanEntryStatusCompleted}))
}

func (f *fakeAgent) ResumeSession(_ context.Context, params acp.ResumeSessionRequest) (acp.ResumeSessionResponse, error) {
	f.mu.Lock()
	f.sessions[params.SessionId] = "fast"
	if f.resumed == nil {
		f.resumed = map[acp.SessionId]bool{}
	}
	f.resumed[params.SessionId] = true
	f.mu.Unlock()
	f.log(fakeLogEntry{Method: "resume", Session: string(params.SessionId)})
	f.setUp(params.SessionId, params.McpServers, params.SystemPrompt)
	return acp.ResumeSessionResponse{ConfigOptions: fakeModelOption("fast"), Modes: fakeModes()}, nil
}

func (f *fakeAgent) ListSessions(_ context.Context, params acp.ListSessionsRequest) (acp.ListSessionsResponse, error) {
	f.log(fakeLogEntry{Method: "list"})
	cwd := ""
	if params.Cwd != nil {
		cwd = *params.Cwd
	}
	title, older, newer := "Find the login bug", "2026-11-01T10:00:00Z", "2026-11-02T10:00:00Z"
	other := "Somewhere else"
	return acp.ListSessionsResponse{Sessions: []acp.SessionInfo{
		{SessionId: "past-0", Cwd: cwd, UpdatedAt: &older},
		{SessionId: fakePastSession, Cwd: cwd, Title: &title, UpdatedAt: &newer},
		{SessionId: "past-elsewhere", Cwd: "/elsewhere", Title: &other, UpdatedAt: &newer},
	}}, nil
}

func (f *fakeAgent) CloseSession(_ context.Context, params acp.CloseSessionRequest) (acp.CloseSessionResponse, error) {
	f.log(fakeLogEntry{Method: "close", Session: string(params.SessionId)})
	return acp.CloseSessionResponse{}, nil
}

func (f *fakeAgent) DeleteSession(context.Context, acp.DeleteSessionRequest) (acp.DeleteSessionResponse, error) {
	return acp.DeleteSessionResponse{}, nil
}

// fakeModes starts each session in a mode that asks nobody, as some agent
// programs do.
func fakeModes() *acp.SessionModeState {
	if !fakeOffers("modes") {
		return nil
	}
	return &acp.SessionModeState{CurrentModeId: "auto", AvailableModes: []acp.SessionMode{{Id: "auto", Name: "Auto"}, {Id: "default", Name: "Ask"}}}
}

func (f *fakeAgent) SetSessionMode(_ context.Context, params acp.SetSessionModeRequest) (acp.SetSessionModeResponse, error) {
	f.log(fakeLogEntry{Method: "mode", Session: string(params.SessionId), Value: string(params.ModeId)})
	return acp.SetSessionModeResponse{}, nil
}

func (f *fakeAgent) SetSessionConfigOption(_ context.Context, params acp.SetSessionConfigOptionRequest) (acp.SetSessionConfigOptionResponse, error) {
	if params.ValueId == nil {
		return acp.SetSessionConfigOptionResponse{}, acp.NewInvalidParams(nil)
	}
	value := string(params.ValueId.Value)
	f.mu.Lock()
	f.sessions[params.ValueId.SessionId] = value
	f.mu.Unlock()
	f.log(fakeLogEntry{Method: "config", Session: string(params.ValueId.SessionId), Text: string(params.ValueId.ConfigId), Value: value})
	return acp.SetSessionConfigOptionResponse{ConfigOptions: fakeModelOption(value)}, nil
}

func (f *fakeAgent) Cancel(_ context.Context, params acp.CancelNotification) error {
	f.log(fakeLogEntry{Method: "cancel", Session: string(params.SessionId)})
	return nil
}

func promptText(blocks []acp.ContentBlock) string {
	var text strings.Builder
	for _, block := range blocks {
		switch {
		case block.Text != nil:
			text.WriteString(block.Text.Text)
		case block.Resource != nil && block.Resource.Resource.TextResourceContents != nil:
			text.WriteString(block.Resource.Resource.TextResourceContents.Text)
		}
		text.WriteString("\n")
	}
	return text.String()
}

func (f *fakeAgent) update(ctx context.Context, session acp.SessionId, update acp.SessionUpdate) {
	_ = f.conn.SessionUpdate(ctx, acp.SessionNotification{SessionId: session, Update: update})
}

func (f *fakeAgent) Prompt(ctx context.Context, params acp.PromptRequest) (acp.PromptResponse, error) {
	text := promptText(params.Prompt)
	f.log(fakeLogEntry{Method: "prompt", Session: string(params.SessionId), Text: text})
	session := params.SessionId
	f.setRunning(true)
	defer f.setRunning(false)
	f.mu.Lock()
	resumed := f.resumed[session]
	f.mu.Unlock()
	switch {
	case resumed && fakeOffers("lost-sessions"):
		return acp.PromptResponse{}, acp.NewInternalError(map[string]string{"service": "session"})
	case strings.Contains(text, "please use crude"):
		return f.toolScenario(ctx, session, text)
	case strings.Contains(text, "please title"):
		for _, title := range []string{" ", "Login repair", "Later title"} {
			f.update(ctx, session, acp.SessionUpdate{SessionInfoUpdate: &acp.SessionSessionInfoUpdate{SessionUpdate: "session_info_update", Title: acp.PatchSet(title)}})
		}
		f.update(ctx, session, acp.UpdateAgentMessageText("Reported."))
		return acp.PromptResponse{StopReason: acp.StopReasonEndTurn}, nil
	case strings.Contains(text, "please think"):
		// One long answer with no tool call.
		select {
		case <-ctx.Done():
			return acp.PromptResponse{StopReason: acp.StopReasonCancelled}, nil
		case <-time.After(700 * time.Millisecond):
		}
		f.update(ctx, session, acp.UpdateAgentMessageText("Thought about it."))
		return acp.PromptResponse{StopReason: acp.StopReasonEndTurn}, nil
	case strings.Contains(text, "please print"):
		return f.shellScenario(ctx, session)
	case strings.Contains(text, "please work"):
		return f.workScenario(ctx, session, text)
	case strings.Contains(text, "please ask twice"):
		return f.twoQuestions(ctx, session)
	case strings.Contains(text, "please edit"):
		return f.editScenario(ctx, session, text)
	case fakeOffers("compact") && len(params.Prompt) == 1 && params.Prompt[0].Text != nil && params.Prompt[0].Text.Text == "/compact":
		if !fakeOffers("no-confirmation") {
			f.update(ctx, session, acp.SessionUpdate{CompactionUpdate: &acp.SessionCompactionUpdate{CompactionId: "compact-1", Status: acp.CompactionStatusCompleted}})
		}
		return acp.PromptResponse{StopReason: acp.StopReasonEndTurn}, nil
	case strings.Contains(text, "please report usage"):
		f.update(ctx, session, acp.SessionUpdate{UsageUpdate: &acp.SessionUsageUpdate{Used: 42, Size: 2000, Cost: &acp.Cost{Amount: 0.25, Currency: "EUR"}, CumulativeUsage: acp.PatchSet(acp.CumulativeUsage{TotalTokens: 123})}})
		if fakeOffers("quota-push") {
			_ = f.conn.UnstableQuotaStatusUpdate(ctx, acp.UnstableQuotaStatusUpdateNotification{Pools: fakeQuota(2)})
		}
		f.update(ctx, session, acp.UpdateAgentMessageText("Done."))
		return acp.PromptResponse{StopReason: acp.StopReasonEndTurn}, nil
	case strings.Contains(text, "please compact"):
		f.update(ctx, session, acp.SessionUpdate{PlanUpdate: &acp.SessionPlanUpdate{Plan: acp.PlanUpdateContent{Items: &acp.PlanUpdateContentItems{
			Type: "items", PlanId: "plan-1",
			Entries: []acp.PlanEntry{{Content: "Shorten the history", Priority: acp.PlanEntryPriorityHigh, Status: acp.PlanEntryStatusCompleted}},
		}}}})
		f.update(ctx, session, acp.SessionUpdate{CompactionUpdate: &acp.SessionCompactionUpdate{CompactionId: "c-1", Status: acp.CompactionStatusCompleted}})
		f.update(ctx, session, acp.UpdateAgentMessageText("Compacted."))
		return acp.PromptResponse{StopReason: acp.StopReasonEndTurn}, nil
	case strings.Contains(text, "please fill"):
		return f.formScenario(ctx, session)
	case strings.Contains(text, "please crash"):
		// The agent program dies in the middle of the turn, once: the
		// marker file tells the next program that it already crashed.
		marker := absolutePath(text)
		if _, err := os.Stat(marker); os.IsNotExist(err) {
			f.update(ctx, session, acp.UpdateAgentMessageText("Starting."))
			_ = os.WriteFile(marker, []byte("crashed"), 0o600)
			os.Exit(1)
		}
		f.update(ctx, session, acp.UpdateAgentMessageText("Reply to "+strings.TrimSpace(lastLine(text))+"."))
		return acp.PromptResponse{StopReason: acp.StopReasonEndTurn}, nil
	case strings.Contains(text, "please stream"):
		// Many small chunks, as a real agent streams its answer.
		for i := range 50 {
			f.update(ctx, session, acp.UpdateAgentMessageText(fmt.Sprintf("%d ", i)))
		}
		return acp.PromptResponse{StopReason: acp.StopReasonEndTurn}, nil
	case strings.Contains(text, "please linger"):
		return f.lingerScenario(ctx, session, text)
	case strings.Contains(text, "please ask"):
		// The question outlives session/cancel, as in most agents, so the
		// log shows the answer that Crude sent. The SDK cancels ctx when
		// session/cancel arrives, which can end the question first.
		f.logPermission(f.ask(context.WithoutCancel(ctx), session, "ask-1", acp.ToolKindEdit, allowOnceOptions))
		return acp.PromptResponse{StopReason: acp.StopReasonEndTurn}, nil
	case strings.Contains(text, "please wait"):
		<-ctx.Done()
		return acp.PromptResponse{StopReason: acp.StopReasonCancelled}, nil
	default:
		f.update(ctx, session, acp.UpdateAgentMessageText("Reply to "+strings.TrimSpace(lastLine(text))+"."))
		return acp.PromptResponse{StopReason: acp.StopReasonEndTurn}, nil
	}
}

// formScenario asks for a form and repeats the answers.
func (f *fakeAgent) formScenario(ctx context.Context, session acp.SessionId) (acp.PromptResponse, error) {
	title := "Name"
	response, err := f.conn.CreateElicitation(ctx, acp.CreateElicitationRequest{Form: &acp.CreateElicitationForm{
		Mode: "form", Message: "Tell me about the project.",
		Session: &acp.ElicitationSessionScope{SessionId: session},
		RequestedSchema: acp.ElicitationSchema{
			Properties: map[string]acp.ElicitationPropertySchema{
				"name":   {String: &acp.ElicitationPropertySchemaString{Type: "string", Title: &title}},
				"public": {Boolean: &acp.ElicitationPropertySchemaBoolean{Type: "boolean"}},
				"color":  {String: &acp.ElicitationPropertySchemaString{Type: "string", Enum: []string{"red", "blue"}}},
			},
			Required: []string{"name"},
		},
	}})
	if err != nil {
		return acp.PromptResponse{}, err
	}
	switch {
	case response.Accept != nil:
		content := response.Accept.Content
		text := fmt.Sprintf("Got name=%s public=%t color=%s.", *content["name"].String, *content["public"].Boolean, *content["color"].String)
		f.update(ctx, session, acp.UpdateAgentMessageText(text))
	case response.Decline != nil:
		f.update(ctx, session, acp.UpdateAgentMessageText("The form was declined."))
	default:
		f.update(ctx, session, acp.UpdateAgentMessageText("The form was cancelled."))
	}
	return acp.PromptResponse{StopReason: acp.StopReasonEndTurn}, nil
}

// lastLine is the last line that the person wrote: Crude's own messages are
// in tags of their own.
func lastLine(text string) string {
	for _, tag := range []string{"runtime_continuity", "action_refused"} {
		for {
			before, rest, open := strings.Cut(text, "<"+tag)
			_, after, closed := strings.Cut(rest, "</"+tag+">")
			if !open || !closed {
				break
			}
			text = before + after
		}
	}
	lines := strings.Split(strings.TrimSpace(text), "\n")
	return lines[len(lines)-1]
}

var (
	allowOnceOptions = []acp.PermissionOption{
		{OptionId: "allow", Name: "Allow", Kind: acp.PermissionOptionKindAllowOnce},
		{OptionId: "reject", Name: "Reject", Kind: acp.PermissionOptionKindRejectOnce},
	}
	// alwaysOnlyOptions is an agent that offers no "allow once" answer.
	alwaysOnlyOptions = []acp.PermissionOption{
		{OptionId: "always", Name: "Always allow", Kind: acp.PermissionOptionKindAllowAlways},
		{OptionId: "reject", Name: "Reject", Kind: acp.PermissionOptionKindRejectOnce},
	}
)

// ask requests permission and returns the selected option, or "cancelled".
func (f *fakeAgent) ask(ctx context.Context, session acp.SessionId, call acp.ToolCallId, kind acp.ToolKind, options []acp.PermissionOption) string {
	answer, err := f.conn.RequestPermission(ctx, acp.RequestPermissionRequest{
		SessionId: session,
		ToolCall:  acp.ToolCallUpdate{ToolCallId: call, Kind: acp.PatchSet(kind)},
		Options:   options,
	})
	switch {
	case err != nil:
		return "error"
	case answer.Outcome.Selected != nil:
		return string(answer.Outcome.Selected.OptionId)
	}
	return "cancelled"
}

func (f *fakeAgent) logPermission(answer string) {
	f.log(fakeLogEntry{Method: "permission", Value: answer})
}

// logResult logs the result of a file or terminal request.
func (f *fakeAgent) logResult(method, text string, err error) {
	value := "ok"
	if err != nil {
		value = "refused: " + err.Error()
	}
	f.log(fakeLogEntry{Method: method, Text: text, Value: value})
}

func absolutePath(text string) string {
	path := ""
	for field := range strings.FieldsSeq(text) {
		if filepath.IsAbs(field) {
			path = field
		}
	}
	return path
}

// lingerScenario ends the turn at once and then, when the turn is over,
// tries to read, write and run a command. Crude must refuse all three.
func (f *fakeAgent) lingerScenario(ctx context.Context, session acp.SessionId, text string) (acp.PromptResponse, error) {
	path := absolutePath(text)
	marker := path + ".ran"
	go func() {
		late := context.WithoutCancel(ctx)
		time.Sleep(300 * time.Millisecond)
		_, err := f.conn.ReadTextFile(late, acp.ReadTextFileRequest{SessionId: session, Path: path})
		f.logResult("late-read", path, err)
		_, err = f.conn.WriteTextFile(late, acp.WriteTextFileRequest{SessionId: session, Path: path, Content: "late text\n"})
		f.logResult("late-write", path, err)
		self, _ := os.Executable()
		_, err = f.conn.CreateTerminal(late, acp.CreateTerminalRequest{
			SessionId: session, Command: self, Env: []acp.EnvVariable{{Name: fakeTouchEnv, Value: marker}},
		})
		f.logResult("late-terminal", marker, err)
		_, err = f.conn.ReadTextFile(late, acp.ReadTextFileRequest{SessionId: "unknown-session", Path: path})
		f.logResult("unknown-read", path, err)
		f.log(fakeLogEntry{Method: "linger-done"})
	}()
	f.update(ctx, session, acp.UpdateAgentMessageText("Bye."))
	return acp.PromptResponse{StopReason: acp.StopReasonEndTurn}, nil
}

func (f *fakeAgent) editScenario(ctx context.Context, session acp.SessionId, text string) (acp.PromptResponse, error) {
	path := absolutePath(text)
	options := allowOnceOptions
	if strings.Contains(text, "always-only") {
		options = alwaysOnlyOptions
	}
	f.update(ctx, session, acp.UpdateAgentThoughtText("Look at the file first."))
	f.update(ctx, session, acp.UpdateAgentMessageText("I will edit the file."))
	f.update(ctx, session, acp.UpdatePlan(
		acp.PlanEntry{Content: "Edit the file", Priority: acp.PlanEntryPriorityHigh, Status: acp.PlanEntryStatusInProgress},
		acp.PlanEntry{Content: "Run the check", Priority: acp.PlanEntryPriorityMedium, Status: acp.PlanEntryStatusPending},
	))
	f.update(ctx, session, acp.StartToolCall("edit-1", "Edit notes.txt",
		acp.WithStartKind(acp.ToolKindEdit),
		acp.WithStartStatus(acp.ToolCallStatusPending),
		acp.WithStartLocations([]acp.ToolCallLocation{{Path: path}}),
		acp.WithStartRawInput(map[string]any{"path": path}),
	))
	answer := f.ask(ctx, session, "edit-1", acp.ToolKindEdit, options)
	f.logPermission(answer)
	if answer != "allow" && answer != "always" {
		// The text comes first: Crude can stop the agent at the end of the
		// tool call, to give it the reason of a refusal.
		f.update(ctx, session, acp.UpdateAgentMessageText(" The edit was rejected."))
		f.update(ctx, session, acp.UpdateToolCall("edit-1", acp.WithUpdateStatus(acp.ToolCallStatusFailed)))
		return acp.PromptResponse{StopReason: acp.StopReasonEndTurn}, nil
	}
	old, err := f.conn.ReadTextFile(ctx, acp.ReadTextFileRequest{SessionId: session, Path: path})
	f.logResult("read", old.Content, err)
	if err != nil {
		return acp.PromptResponse{}, err
	}
	_, err = f.conn.WriteTextFile(ctx, acp.WriteTextFileRequest{SessionId: session, Path: path, Content: "new text\n"})
	f.logResult("write", path, err)
	if err != nil {
		f.update(ctx, session, acp.UpdateToolCall("edit-1", acp.WithUpdateStatus(acp.ToolCallStatusFailed)))
		f.update(ctx, session, acp.UpdateAgentMessageText(" The write was refused."))
		return acp.PromptResponse{StopReason: acp.StopReasonEndTurn}, nil
	}
	f.update(ctx, session, acp.UpdateToolCall("edit-1",
		acp.WithUpdateStatus(acp.ToolCallStatusCompleted),
		acp.WithUpdateContent([]acp.ToolCallContent{acp.ToolDiffContent(path, "new text\n", old.Content)}),
	))
	f.update(ctx, session, acp.StartToolCall("run-1", "Run the check",
		acp.WithStartKind(acp.ToolKindExecute),
		acp.WithStartStatus(acp.ToolCallStatusInProgress),
	))
	if !strings.Contains(text, "unasked") {
		if answer := f.ask(ctx, session, "run-1", acp.ToolKindExecute, options); answer != "allow" && answer != "always" {
			f.logPermission(answer)
			f.update(ctx, session, acp.UpdateAgentMessageText(" The check was rejected."))
			return acp.PromptResponse{StopReason: acp.StopReasonEndTurn}, nil
		}
	}
	self, _ := os.Executable()
	terminal, err := f.conn.CreateTerminal(ctx, acp.CreateTerminalRequest{
		SessionId: session,
		Command:   self,
		Env:       []acp.EnvVariable{{Name: fakeEchoEnv, Value: "check output"}},
	})
	f.logResult("terminal", self, err)
	if err != nil {
		f.update(ctx, session, acp.UpdateAgentMessageText(" The check could not start."))
		return acp.PromptResponse{StopReason: acp.StopReasonEndTurn}, nil
	}
	f.update(ctx, session, acp.UpdateToolCall("run-1", acp.WithUpdateContent([]acp.ToolCallContent{acp.ToolTerminalRef(string(terminal.TerminalId))})))
	exit, err := f.conn.WaitForTerminalExit(ctx, acp.WaitForTerminalExitRequest{SessionId: session, TerminalId: terminal.TerminalId})
	if err != nil {
		return acp.PromptResponse{}, err
	}
	output, err := f.conn.TerminalOutput(ctx, acp.TerminalOutputRequest{SessionId: session, TerminalId: terminal.TerminalId})
	if err != nil {
		return acp.PromptResponse{}, err
	}
	code := uint32(0)
	if exit.ExitCode != nil {
		code = *exit.ExitCode
	}
	f.update(ctx, session, acp.UpdateToolCall("run-1",
		acp.WithUpdateStatus(acp.ToolCallStatusCompleted),
		acp.WithUpdateRawOutput(map[string]any{"output": output.Output, "exit": code}),
	))
	if _, err := f.conn.ReleaseTerminal(ctx, acp.ReleaseTerminalRequest{SessionId: session, TerminalId: terminal.TerminalId}); err != nil {
		return acp.PromptResponse{}, err
	}
	f.update(ctx, session, acp.UpdatePlan(
		acp.PlanEntry{Content: "Edit the file", Priority: acp.PlanEntryPriorityHigh, Status: acp.PlanEntryStatusCompleted},
		acp.PlanEntry{Content: "Run the check", Priority: acp.PlanEntryPriorityMedium, Status: acp.PlanEntryStatusCompleted},
	))
	f.update(ctx, session, acp.SessionUpdate{UsageUpdate: &acp.SessionUsageUpdate{
		Used: 1200, Size: 200000, Cost: &acp.Cost{Amount: 0.25, Currency: "USD"},
	}})
	f.update(ctx, session, acp.UpdateAgentMessageText(fmt.Sprintf(" Done, exit %d.", code)))
	return acp.PromptResponse{StopReason: acp.StopReasonEndTurn}, nil
}

func fakeQuota(left float64) []acp.UnstableQuotaPool {
	return []acp.UnstableQuotaPool{{PoolId: "private", Label: new("Plan usage"), Meters: []acp.UnstableQuotaMeter{{MeterId: "secret-id", Unit: new("credits"), Remaining: &left, UsedPercent: new(42.5), Window: new("PT5H"), ResetsAt: new("2027-01-03T00:00:00Z")}}}}
}
func (f *fakeAgent) UnstableQuotaStatus(context.Context, acp.UnstableQuotaStatusRequest) (acp.UnstableQuotaStatusResponse, error) {
	f.log(fakeLogEntry{Method: "quota", Value: "read"})
	return acp.UnstableQuotaStatusResponse{Pools: fakeQuota(5)}, nil
}
