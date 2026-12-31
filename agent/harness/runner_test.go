package harness

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"crude/agent/provider"
	"crude/agent/tools"
	"crude/agent/turnloop"
	"crude/types/conversation"
)

// fakeRun is one Crude agent connected to the fake ACP agent.
type fakeRun struct {
	t        *testing.T
	harness  *Harness
	agent    *turnloop.Agent
	logPath  string
	workDir  string
	mu       sync.Mutex
	toolRuns []string
	writes   map[string]string
	// session is the Crude session of the turns. Empty is "session-1".
	session string
}

// sibling is a second Crude session on the same harness and agent program.
func (r *fakeRun) sibling(session string) *fakeRun {
	other := &fakeRun{t: r.t, harness: r.harness, logPath: r.logPath, workDir: r.workDir, writes: map[string]string{}, session: session}
	other.agent = other.newAgent(r.agent.Provider)
	return other
}

func newFakeRun(t *testing.T, dir string) *fakeRun {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if dir == "" {
		dir = t.TempDir()
	}
	run := &fakeRun{t: t, logPath: filepath.Join(dir, "agent.log"), workDir: dir, writes: map[string]string{}}
	values := url.Values{"path": {self}, "env": {fakeAgentEnv + "=1", fakeLogEnv + "=" + run.logPath}}
	account := &provider.Provider{Name: "Fake agent", StandardName: provider.AgentProtocolID, BaseURL: "acp:command?" + values.Encode()}
	run.harness = New(filepath.Join(dir, "agents"))
	// A download of the registry in the background would replace the agents
	// that a test sets with the real ones, and then Crude installs them.
	run.harness.Catalog.Dir = ""
	t.Cleanup(run.harness.Close)
	run.agent = run.newAgent(account)
	return run
}

func (r *fakeRun) newAgent(account *provider.Provider) *turnloop.Agent {
	a := turnloop.NewAgent(account, "deep", nil)
	a.External = r.harness.Runner
	a.WorkDir = r.workDir
	a.AgentID = "root"
	a.RunID = "run-1"
	a.ToolFn = func(ctx context.Context, tool string, params map[string]any) (tools.ToolResult, error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.toolRuns = append(r.toolRuns, tool)
		if tool == "write_file" {
			// A session refuses a write that names no agent, run and call.
			if by, _ := ctx.Value(tools.ExecutionIdentityKey{}).(tools.ExecutionIdentity); by.AgentID != "root" || by.RunID != "run-1" || by.ToolCallID == "" || by.MessageID == "" {
				return tools.ToolResult{Content: "Error: the write has no owner"}, nil
			}
			path, _ := params["path"].(string)
			content, _ := params["content"].(string)
			r.writes[path] = content
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				return tools.ToolResult{Content: "Error: " + err.Error()}, nil
			}
			return tools.ToolResult{Content: "Wrote " + path}, nil
		}
		return tools.ToolResult{Content: "ok"}, nil
	}
	return a
}

type runResult struct {
	messages []provider.ChatMessage
	events   []turnloop.AgentEvent
}

func (r runResult) text() string {
	var text strings.Builder
	for _, event := range r.events {
		if event.Type == "stream_token" {
			if delta, ok := event.Data.(string); ok {
				text.WriteString(delta)
			}
		}
	}
	return text.String()
}

func (r runResult) ofType(kind string) []turnloop.AgentEvent {
	var out []turnloop.AgentEvent
	for _, event := range r.events {
		if event.Type == kind {
			out = append(out, event)
		}
	}
	return out
}

func (r runResult) doneReason() string {
	done := r.ofType("done")
	if len(done) == 0 {
		return ""
	}
	data, _ := done[len(done)-1].Data.(map[string]any)
	reason, _ := data["reason"].(string)
	return reason
}

// turn runs one Crude turn. answer, when it is not empty, answers each
// permission question.
func (r *fakeRun) turn(ctx context.Context, history []provider.ChatMessage, input, answer string) runResult {
	r.t.Helper()
	return r.turnWith(ctx, history, input, func(map[string]string) string { return answer })
}

// turnWith runs one Crude turn. answer gets each permission question and
// returns the person's answer, or "" to give none.
func (r *fakeRun) turnWith(ctx context.Context, history []provider.ChatMessage, input string, answer func(map[string]string) string) runResult {
	r.t.Helper()
	messages := append(append([]provider.ChatMessage(nil), history...), provider.ChatMessage{
		Role: "user", Content: provider.TextContent(input), InternalID: "user-" + input, Origin: "human",
	})
	blocks := make(chan conversation.BlockResponse, 8)
	var mu sync.Mutex
	var events []turnloop.AgentEvent
	emit := func(event turnloop.AgentEvent) {
		mu.Lock()
		events = append(events, event)
		mu.Unlock()
		if event.Type == "blocking" {
			data, _ := event.Data.(map[string]string)
			if value := answer(data); value != "" {
				blocks <- conversation.BlockResponse{RequestID: data["block_id"], Outcome: conversation.BlockAnswered, Value: value}
			}
		}
	}
	session := r.session
	if session == "" {
		session = "session-1"
	}
	out := r.agent.Run(ctx, messages, "You are Crude.", emit, blocks, session, nil)
	mu.Lock()
	defer mu.Unlock()
	return runResult{messages: out, events: append([]turnloop.AgentEvent(nil), events...)}
}

func TestRunnerDrivesAnACPAgentThroughAFullTurn(t *testing.T) {
	run := newFakeRun(t, "")
	target := filepath.Join(run.workDir, "notes.txt")
	if err := os.WriteFile(target, []byte("old text\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	first := run.turn(ctx, nil, "please edit "+target, turnloop.PermissionAllow)
	if reason := first.doneReason(); reason != "completed" {
		t.Fatalf("done reason %q, events %+v", reason, first.events)
	}
	if got := first.text(); !strings.Contains(got, "I will edit the file.") || !strings.Contains(got, "Done, exit 3.") {
		t.Fatalf("streamed text %q", got)
	}
	if len(first.ofType("thinking")) == 0 {
		t.Fatal("the agent's thought did not reach Crude")
	}
	// One question for the edit and one for the command: the command's
	// approval covers the terminal, so Crude does not ask a third time.
	if len(first.ofType("blocking")) != 2 || len(first.ofType("blocking_complete")) != 2 {
		t.Fatalf("permission flow: %d blocking, %d complete", len(first.ofType("blocking")), len(first.ofType("blocking_complete")))
	}
	if got, _ := os.ReadFile(target); string(got) != "new text\n" {
		t.Fatalf("file after the turn: %q", got)
	}
	run.mu.Lock()
	wrote := run.writes[target]
	toolRuns := strings.Join(run.toolRuns, ",")
	run.mu.Unlock()
	if wrote != "new text\n" {
		t.Fatalf("the agent's write did not go through Crude's file tool: %q", wrote)
	}
	if !strings.Contains(toolRuns, "update_plan") {
		t.Fatalf("the agent's plan did not reach Crude's plan: tool runs %s", toolRuns)
	}
	if len(first.ofType("usage")) == 0 {
		t.Fatal("no usage event")
	}

	// The transcript holds the tool calls in order, each with its result.
	var calls []string
	results := map[string]string{}
	for _, message := range first.messages {
		for _, call := range message.ToolCalls {
			calls = append(calls, call.Function.Name)
		}
		if message.Role == "tool" {
			results[message.ToolCallID] = message.Content.String()
		}
	}
	joined := strings.Join(calls, ",")
	if !strings.Contains(joined, "acp_edit") || !strings.Contains(joined, "acp_execute") ||
		strings.Index(joined, "acp_edit") > strings.Index(joined, "acp_execute") {
		t.Fatalf("tool calls in the transcript: %s", joined)
	}
	foundOutput := false
	for _, content := range results {
		if strings.Contains(content, "check output") {
			foundOutput = true
		}
	}
	if !foundOutput {
		t.Fatalf("terminal output is missing from the tool results: %v", results)
	}

	// The model of the account went to the agent as a config option.
	entries := readFakeLog(t, run.logPath)
	configured := false
	for _, entry := range entries {
		if entry.Method == "config" && entry.Text == "model" && entry.Value == "deep" {
			configured = true
		}
	}
	if !configured {
		t.Fatalf("the model was not set in the agent: %+v", entries)
	}

	// The second turn reuses the agent session and sends only the new input.
	second := run.turn(ctx, first.messages, "and the next thing", "")
	if reason := second.doneReason(); reason != "completed" {
		t.Fatalf("second turn done reason %q", reason)
	}
	if !strings.Contains(second.text(), "Reply to and the next thing.") {
		t.Fatalf("second turn text %q", second.text())
	}
	entries = readFakeLog(t, run.logPath)
	var prompts []fakeLogEntry
	news := 0
	for _, entry := range entries {
		switch entry.Method {
		case "prompt":
			prompts = append(prompts, entry)
		case "new":
			news++
		}
	}
	if news != 1 || len(prompts) != 2 {
		t.Fatalf("want one agent session and two prompts, log %+v", entries)
	}
	if strings.Contains(prompts[1].Text, "please edit") {
		t.Fatalf("the second prompt sent history that the agent already holds: %q", prompts[1].Text)
	}
	binding, ok := run.harness.Bindings.Get("session-1", "root", mustAddress(t, run.agent.Provider))
	if !ok || binding.Session != prompts[0].Session || binding.Synced == "" || !binding.CostKnown || binding.Cost != 0.25 {
		t.Fatalf("binding %+v ok=%v", binding, ok)
	}
}

func mustAddress(t *testing.T, p *provider.Provider) string {
	t.Helper()
	address, err := p.AgentAddress()
	if err != nil {
		t.Fatal(err)
	}
	return address.ID()
}

func TestRunnerResumesTheAgentSessionInANewProcess(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	first := newFakeRun(t, dir)
	one := first.turn(ctx, nil, "hello", "")
	if one.doneReason() != "completed" {
		t.Fatalf("first turn: %+v", one.events)
	}
	first.harness.Close()

	// A new Crude process reads the same bindings and resumes the session.
	second := newFakeRun(t, dir)
	two := second.turn(ctx, one.messages, "again", "")
	if !strings.Contains(two.text(), "Reply to again.") {
		t.Fatalf("second turn text %q", two.text())
	}
	entries := readFakeLog(t, second.logPath)
	resumed := false
	for _, entry := range entries {
		if entry.Method == "resume" {
			resumed = true
		}
	}
	if !resumed {
		t.Fatalf("the agent session was not resumed: %+v", entries)
	}
	last := entries[len(entries)-1]
	if last.Method != "prompt" || strings.Contains(last.Text, "hello") {
		t.Fatalf("the resumed prompt resent old history: %+v", last)
	}
}

func TestRunnerStartsAFreshSessionWithHistoryAfterARewind(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	run := newFakeRun(t, "")
	one := run.turn(ctx, nil, "hello", "")
	if one.doneReason() != "completed" {
		t.Fatalf("first turn: %+v", one.events)
	}
	// Crude rewound: the synced message is gone, and other history exists.
	history := []provider.ChatMessage{
		{Role: "user", Content: provider.TextContent("older question"), InternalID: "u-old", Origin: "human"},
		{Role: "assistant", Content: provider.TextContent("older answer"), InternalID: "a-old"},
	}
	two := run.turn(ctx, history, "new question", "")
	if !strings.Contains(two.text(), "Reply to new question.") {
		t.Fatalf("text %q", two.text())
	}
	entries := readFakeLog(t, run.logPath)
	news := 0
	var last fakeLogEntry
	for _, entry := range entries {
		if entry.Method == "new" {
			news++
		}
		if entry.Method == "prompt" {
			last = entry
		}
	}
	if news != 2 {
		t.Fatalf("want a new agent session after the rewind, log %+v", entries)
	}
	if !strings.Contains(last.Text, "older question") || !strings.Contains(last.Text, "older answer") {
		t.Fatalf("the fresh session did not get Crude's history: %q", last.Text)
	}
}

func TestRunnerDeniedPermissionStopsTheEdit(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	run := newFakeRun(t, "")
	target := filepath.Join(run.workDir, "notes.txt")
	if err := os.WriteFile(target, []byte("old text\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	result := run.turn(ctx, nil, "please edit "+target, turnloop.PermissionDeny)
	if result.doneReason() != "completed" || !strings.Contains(result.text(), "The edit was rejected.") {
		t.Fatalf("text %q reason %q", result.text(), result.doneReason())
	}
	if got, _ := os.ReadFile(target); string(got) != "old text\n" {
		t.Fatalf("a denied edit changed the file: %q", got)
	}
}

func TestRunnerShowsPlanUpdatesAndCompaction(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	run := newFakeRun(t, "")
	result := run.turn(ctx, nil, "please compact", "")
	if result.doneReason() != "completed" || !strings.Contains(result.text(), "Compacted.") {
		t.Fatalf("text %q reason %q", result.text(), result.doneReason())
	}
	run.mu.Lock()
	toolRuns := strings.Join(run.toolRuns, ",")
	run.mu.Unlock()
	if !strings.Contains(toolRuns, "update_plan") {
		t.Fatalf("the plan update did not reach Crude's plan: tool runs %s", toolRuns)
	}
	if !strings.Contains(fmt.Sprint(result.ofType("thinking")), "shorter") {
		t.Fatalf("the compaction did not show: %+v", result.ofType("thinking"))
	}
}

func TestRunnerCancelStopsTheAgentPrompt(t *testing.T) {
	run := newFakeRun(t, "")
	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		deadline := time.Now().Add(20 * time.Second)
		for time.Now().Before(deadline) {
			for _, entry := range readFakeLog(t, run.logPath) {
				if entry.Method == "prompt" {
					cancel()
					return
				}
			}
			time.Sleep(20 * time.Millisecond)
		}
		cancel()
	}()
	result := run.turn(ctx, nil, "please wait", "")
	if result.doneReason() != "cancelled" {
		t.Fatalf("done reason %q", result.doneReason())
	}
	// The SDK ends the agent's prompt before it calls the agent's Cancel
	// handler, so the turn can end before the log has the cancel entry.
	deadline := time.Now().Add(10 * time.Second)
	for {
		for _, entry := range readFakeLog(t, run.logPath) {
			if entry.Method == "cancel" {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("Crude did not send session/cancel to the agent")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestAgentStartsOutsideTheCoreFolder(t *testing.T) {
	run := newFakeRun(t, "")
	coreDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := run.harness.ListModels(t.Context(), run.agent.Provider); err != nil {
		t.Fatal(err)
	}
	if result := run.turn(turnContext(t), nil, "hello", ""); result.doneReason() != "completed" {
		t.Fatal(result.errorText())
	}
	var start string
	var folders []string
	for _, entry := range readFakeLog(t, run.logPath) {
		switch entry.Method {
		case "initialize":
			start = entry.Text
		case "new":
			folders = append(folders, entry.Text)
		}
	}
	if start == "" || start == coreDir || start == run.workDir {
		t.Fatalf("the agent started in %q, not a private launch folder", start)
	}
	if len(folders) != 2 || folders[0] != start || folders[1] != run.workDir {
		t.Fatalf("model discovery and project folders = %q, want %q and %q", folders, start, run.workDir)
	}
	run.harness.Close()
	if _, err := os.Stat(start); !os.IsNotExist(err) {
		t.Fatalf("empty launch folder left after shutdown: %s (%v)", start, err)
	}
}

func TestListModelsReadsTheAgentModelOption(t *testing.T) {
	run := newFakeRun(t, "")
	models, err := run.harness.ListModels(t.Context(), run.agent.Provider)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, model := range models {
		ids = append(ids, model.ID)
	}
	if strings.Join(ids, ",") != DefaultModel+",fast,deep" {
		t.Fatalf("models %v", ids)
	}
}

// errorText is the text of the turn's error events.
func (r runResult) errorText() string {
	var text strings.Builder
	for _, event := range r.events {
		if strings.Contains(event.Type, "error") || event.Type == "done" {
			fmt.Fprintf(&text, "%v\n", event.Data)
		}
	}
	return text.String()
}

func TestRunnerReportsOnlyFirstProgramSessionTitle(t *testing.T) {
	run := newFakeRun(t, "")
	titles := make(chan string, 8)
	run.agent.ReportSessionTitle = func(title string) { titles <- title }
	result := run.turn(t.Context(), nil, "please title", "")
	if result.text() != "Reported." || len(titles) != 1 || <-titles != "Login repair" {
		t.Fatalf("reply %q, pending titles %d", result.text(), len(titles))
	}
}
