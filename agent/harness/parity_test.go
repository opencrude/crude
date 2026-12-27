package harness

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"crude/agent/provider"
	"crude/agent/tools"
	"crude/agent/turnloop"
	"crude/types/conversation"
)

// offering is a run whose fake agent offers more than the basic protocol.
func offering(t *testing.T, offers ...string) *fakeRun {
	t.Helper()
	run := newFakeRun(t, "")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	values := url.Values{"path": {self}, "env": {
		fakeAgentEnv + "=1", fakeLogEnv + "=" + run.logPath, fakeOfferEnv + "=" + strings.Join(offers, ","),
	}}
	run.agent = run.newAgent(&provider.Provider{Name: "Fake agent", StandardName: provider.AgentProtocolID, BaseURL: "acp:command?" + values.Encode()})
	run.agent.FilteredTools = append(slices.Clone(tools.AgentTools), tools.CollaborationTools...)
	return run
}

func transcript(messages []provider.ChatMessage) string {
	var out []string
	for _, message := range messages {
		switch {
		case message.Role == "tool":
			out = append(out, "result: "+message.Content.String())
		case len(message.ToolCalls) > 0:
			if text := message.Content.String(); text != "" {
				out = append(out, "assistant: "+text)
			}
			for _, call := range message.ToolCalls {
				out = append(out, "call: "+call.Function.Name)
			}
		case message.Role != "system":
			out = append(out, message.Role+": "+message.Content.String())
		}
	}
	return strings.Join(out, "\n")
}

func logEntry(t *testing.T, run *fakeRun, method string) fakeLogEntry {
	t.Helper()
	for _, entry := range readFakeLog(t, run.logPath) {
		if entry.Method == method {
			return entry
		}
	}
	t.Fatalf("the agent logged no %s: %+v", method, readFakeLog(t, run.logPath))
	return fakeLogEntry{}
}

// An agent program gets Crude's own tools, over HTTP or stdio. Its call runs
// as a tool of Crude: with Crude's question, one transcript row and Crude's
// result, in each way that agents report the call.
func TestAgentUsesCrudesTools(t *testing.T) {
	for _, test := range []struct{ name, offers, prompt, transport string }{
		{"http with the call id", "http", "please use crude with-id", "http:crude"},
		{"http matched by name", "http", "please use crude", "http:crude"},
		{"http reported after the call", "http", "please use crude report-late", "http:crude"},
		{"http named only by the call id", "http", "please use crude id-names-tool", "http:crude"},
		{"stdio", "", "please use crude with-id", "stdio:crude"},
	} {
		t.Run(test.name, func(t *testing.T) {
			run := offering(t, test.offers)
			run.agent.ToolFn = func(_ context.Context, tool string, params map[string]any) (tools.ToolResult, error) {
				return tools.ToolResult{Content: "ran " + tool + " " + params["command"].(string)}, nil
			}
			asked := 0
			result := run.turnWith(turnContext(t), nil, test.prompt, func(data map[string]string) string {
				asked++
				return turnloop.PermissionAllow
			})
			if reason := result.doneReason(); reason != "completed" {
				t.Fatalf("done %q: %+v", reason, result.events)
			}
			if got := logEntry(t, run, "setup").Value; got != test.transport {
				t.Fatalf("tool server %q, want %q", got, test.transport)
			}
			listed := strings.Split(logEntry(t, run, "tools").Value, ",")
			for _, name := range []string{"execute_command", "agent_start", "remember", "question", "update_plan", "async_execute_command"} {
				if !slices.Contains(listed, name) {
					t.Errorf("the agent did not get %s: %v", name, listed)
				}
			}
			if got := logEntry(t, run, "tool-result"); !strings.Contains(got.Text, "ran execute_command echo hello") || got.Value != "false" {
				t.Fatalf("the agent got %+v", got)
			}
			text := transcript(result.messages)
			if strings.Count(text, "call: ") != 1 || !strings.Contains(text, "call: execute_command\nresult: ran execute_command echo hello") {
				t.Fatalf("transcript:\n%s", text)
			}
			if strings.Contains(text, "the agent's copy") {
				t.Fatalf("the agent's report replaced Crude's result:\n%s", text)
			}
			// Crude asks at most once, about its own tool, never about the
			// agent's request to call it.
			if asked > 1 {
				t.Fatalf("the person was asked %d times", asked)
			}
			if !strings.Contains(test.prompt, "report-late") {
				if got := logValues(t, run.logPath, "permission"); len(got) != 1 || got[0] != "allow" {
					t.Fatalf("the agent's own question got %v", got)
				}
			}
			// One row on screen: every event of the call has the same id.
			ids := map[string]bool{}
			for _, event := range append(result.ofType("tool_call"), result.ofType("tool_result")...) {
				ids[event.Data.(map[string]any)["internal_id"].(string)] = true
			}
			if len(ids) != 1 {
				t.Fatalf("%d rows for one call", len(ids))
			}
		})
	}
}

// An agent program's reply shows as text only. Its own report of the call named
// the tool in a row above the text.
func TestReplyOfAnAgentProgramShowsNoToolRow(t *testing.T) {
	for _, form := range []string{"with-id", "", "report-late"} {
		t.Run(form, func(t *testing.T) {
			run := offering(t, "http")
			run.agent.FilteredTools = append(run.agent.FilteredTools, tools.ReplyTool)
			result := run.turnWith(turnContext(t), nil, "please use crude to-answer "+form, func(map[string]string) string { return turnloop.PermissionAllow })
			calls := result.ofType("tool_call")
			if len(calls) == 0 || calls[len(calls)-1].Data.(map[string]any)["content"] != "Yes, both are." {
				t.Fatalf("shown calls = %+v", calls)
			}
			for _, event := range append(calls, result.ofType("tool_result")...) {
				data := event.Data.(map[string]any)
				if data["name"] != "reply" || data["internal_id"] != calls[0].Data.(map[string]any)["internal_id"] {
					t.Fatalf("a row for %v shows beside the text", data)
				}
			}
			if text := transcript(result.messages); strings.Count(text, "call: ") != 1 || !strings.Contains(text, "call: reply") {
				t.Fatalf("transcript:\n%s", text)
			}
		})
	}
}

// What a command prints in the agent's own shell is the result of its row, as
// for a command that Crude runs.
func TestOutputOfTheAgentsOwnShellShows(t *testing.T) {
	run := offering(t, "")
	result := run.turnWith(turnContext(t), nil, "please print", nil)
	text := transcript(result.messages)
	for _, want := range []string{"result: first line\nsecond line\n", "result: whole text\nExit code 3"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in\n%s", want, text)
		}
	}
	if strings.Contains(text, "draft") {
		t.Errorf("output that the agent replaced shows:\n%s", text)
	}
}

// sawClientLeave reports that the tool server saw a client stop waiting.
func sawClientLeave(h *Harness) bool {
	s := &h.Runner.tools
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, link := range s.links {
		link.mu.Lock()
		late := link.late
		link.mu.Unlock()
		if late > 0 {
			return true
		}
	}
	return false
}

// promptsOver reports that the agent's prompt ended on a tool connection.
func promptsOver(h *Harness) bool {
	s := &h.Runner.tools
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, link := range s.links {
		if link.promptOver() {
			return true
		}
	}
	return false
}

// The agent can end its prompt while Crude's tool still runs, before Crude
// sees any sign that it stopped waiting. The result is not lost: it starts
// the next prompt, as for a client that stopped waiting.
func TestToolResultAfterThePromptEndedReachesTheAgent(t *testing.T) {
	run := offering(t, "http")
	run.agent.ToolFn = func(ctx context.Context, _ string, _ map[string]any) (tools.ToolResult, error) {
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-tick.C:
				if promptsOver(run.harness) {
					return tools.ToolResult{Content: "done after the prompt"}, nil
				}
			case <-ctx.Done():
				return tools.ToolResult{Content: "Error: stopped"}, ctx.Err()
			}
		}
	}
	result := run.turn(turnContext(t), nil, "please use crude with-id abandons", turnloop.PermissionAllow)
	if reason := result.doneReason(); reason != "completed" {
		t.Fatalf("done %q", reason)
	}
	prompts := []string{}
	for _, entry := range readFakeLog(t, run.logPath) {
		if entry.Method == "prompt" {
			prompts = append(prompts, entry.Text)
		}
	}
	if len(prompts) != 2 || !strings.Contains(prompts[1], `<tool_result_late tool="execute_command" state="finished">`) || !strings.Contains(prompts[1], "done after the prompt") {
		t.Fatalf("prompts %q", prompts)
	}
}

// A tool that runs longer than the agent waits is not stopped, and the agent
// gets the result as its next input.
func TestLateToolResultReachesTheAgent(t *testing.T) {
	run := offering(t, "http")
	run.agent.ToolFn = func(ctx context.Context, _ string, _ map[string]any) (tools.ToolResult, error) {
		// The tool ends only after Crude saw that the agent stopped waiting,
		// however slow the machine is. The agent can see that before Crude.
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-tick.C:
				if sawClientLeave(run.harness) {
					return tools.ToolResult{Content: "slow but complete"}, nil
				}
			case <-ctx.Done():
				return tools.ToolResult{Content: "Error: stopped"}, ctx.Err()
			}
		}
	}
	result := run.turn(turnContext(t), nil, "please use crude with-id impatient", turnloop.PermissionAllow)
	if reason := result.doneReason(); reason != "completed" {
		t.Fatalf("done %q", reason)
	}
	prompts := []string{}
	for _, entry := range readFakeLog(t, run.logPath) {
		if entry.Method == "prompt" {
			prompts = append(prompts, entry.Text)
		}
	}
	if len(prompts) != 2 || !strings.Contains(prompts[1], `<tool_result_late tool="execute_command" state="finished">`) || !strings.Contains(prompts[1], "slow but complete") {
		t.Fatalf("prompts %q", prompts)
	}
	if text := transcript(result.messages); !strings.Contains(text, "result: slow but complete") {
		t.Fatalf("transcript:\n%s", text)
	}
}

// steerDuring runs a turn and sends one message after the agent's first tool
// call started.
func steerDuring(t *testing.T, run *fakeRun, input, message string) runResult {
	t.Helper()
	runtime := make(chan turnloop.RuntimeMessage, 1)
	var mu sync.Mutex
	var events []turnloop.AgentEvent
	var once sync.Once
	emit := func(event turnloop.AgentEvent) {
		mu.Lock()
		events = append(events, event)
		mu.Unlock()
		if event.Type == "tool_call" {
			once.Do(func() {
				steering := provider.NewTextMessage("user", message)
				steering.Origin, steering.InternalID = provider.OriginHumanSteering, "steer-1"
				runtime <- turnloop.RuntimeMessage{Message: steering}
			})
		}
	}
	messages := []provider.ChatMessage{{Role: "user", Content: provider.TextContent(input), InternalID: "user-1", Origin: "human"}}
	out := run.agent.Run(turnContext(t), messages, "You are Crude.", emit, make(chan conversation.BlockResponse), "session-1", runtime)
	mu.Lock()
	defer mu.Unlock()
	return runResult{messages: out, events: slices.Clone(events)}
}

// Input of the person reaches a working agent at once when the agent takes
// it, and at the end of its tool call when it does not. Both keep the work
// before it in the transcript.
func TestSteeringReachesAWorkingAgent(t *testing.T) {
	t.Run("the agent takes input", func(t *testing.T) {
		run := offering(t, "steer")
		result := steerDuring(t, run, "please work", "look here")
		if reason := result.doneReason(); reason != "completed" {
			t.Fatalf("done %q", reason)
		}
		if got := logEntry(t, run, "steer").Text; !strings.Contains(got, "look here") {
			t.Fatalf("steering %q", got)
		}
		if len(logValues(t, run.logPath, "prompt")) != 1 || len(logValues(t, run.logPath, "cancel")) != 0 {
			t.Fatalf("the turn was stopped: %+v", readFakeLog(t, run.logPath))
		}
		text := transcript(result.messages)
		at, answer := strings.Index(text, "user: look here"), strings.Index(text, "Heard look here.")
		if at < 0 || answer < at || strings.LastIndex(text[:at], "result: ") < 0 {
			t.Fatalf("transcript:\n%s", text)
		}
	})
	t.Run("the agent takes no input", func(t *testing.T) {
		run := offering(t)
		result := steerDuring(t, run, "please work", "look here")
		if reason := result.doneReason(); reason != "completed" {
			t.Fatalf("done %q", reason)
		}
		if len(logValues(t, run.logPath, "prompt")) != 2 || len(logValues(t, run.logPath, "cancel")) != 1 {
			t.Fatalf("log %+v", readFakeLog(t, run.logPath))
		}
		text := transcript(result.messages)
		at := strings.Index(text, "user: look here")
		if at < 0 || !strings.Contains(text[at:], "Reply to look here.") || strings.Contains(text, "The turn ended before this tool call finished.") {
			t.Fatalf("transcript:\n%s", text)
		}
	})
}

// Two approvals at once show one after the other, and each answer goes to
// its own question.
func TestTwoApprovalsAtOnceKeepTheirAnswers(t *testing.T) {
	run := offering(t)
	open := 0
	result := run.turnWith(turnContext(t), nil, "please ask twice", func(data map[string]string) string {
		open++
		if strings.Contains(data["target"], "one") {
			return turnloop.PermissionAllow
		}
		return turnloop.PermissionDeny
	})
	if reason := result.doneReason(); reason != "completed" {
		t.Fatalf("done %q", reason)
	}
	if one, two := logEntry(t, run, "answer-one").Value, logEntry(t, run, "answer-two").Value; one != "allow" || two != "reject" {
		t.Fatalf("answers %q and %q, asked %d times", one, two, open)
	}
	depth := 0
	for _, event := range result.events {
		switch event.Type {
		case "blocking":
			depth++
		case "blocking_complete":
			depth--
		}
		if depth > 1 {
			t.Fatal("two questions were open at once")
		}
	}
}

// Crude's instructions reach every agent: as a system prompt when the agent
// takes one, and otherwise once, in its first message.
func TestAgentGetsCrudesInstructions(t *testing.T) {
	t.Run("system prompt", func(t *testing.T) {
		run := offering(t, "system")
		run.turn(turnContext(t), nil, "hello", "")
		setup := logEntry(t, run, "setup").Text
		if !strings.HasPrefix(setup, "append\n") || !strings.Contains(setup, "You are Crude.") || !strings.Contains(setup, "<agent_program_contract>") {
			t.Fatalf("system prompt %q", setup)
		}
		if got := logEntry(t, run, "prompt").Text; strings.Contains(got, "agent_program_contract") {
			t.Fatalf("the prompt repeats the instructions: %q", got)
		}
	})
	t.Run("first message", func(t *testing.T) {
		run := offering(t)
		first := run.turn(turnContext(t), nil, "hello", "")
		run.turn(turnContext(t), first.messages, "again", "")
		var prompts []string
		for _, entry := range readFakeLog(t, run.logPath) {
			if entry.Method == "prompt" {
				prompts = append(prompts, entry.Text)
			}
		}
		if len(prompts) != 2 || !strings.Contains(prompts[0], "<agent_program_contract>") || strings.Contains(prompts[1], "<agent_program_contract>") {
			t.Fatalf("prompts %q", prompts)
		}
	})
}

// The work of a long turn is saved after each tool, not at its end.
func TestWorkIsSavedDuringATurn(t *testing.T) {
	run := offering(t, "steer")
	var mu sync.Mutex
	saved := []int{}
	run.agent.Checkpoint = func(archive, _ []provider.ChatMessage) error {
		mu.Lock()
		defer mu.Unlock()
		saved = append(saved, strings.Count(transcript(archive), "result: "))
		return nil
	}
	result := steerDuring(t, run, "please work", "enough")
	total := strings.Count(transcript(result.messages), "result: ")
	mu.Lock()
	defer mu.Unlock()
	if total == 0 || !slices.Contains(saved, 1) || slices.Max(saved) != total {
		t.Fatalf("saved %v of %d results", saved, total)
	}
}

func TestInstalledPackageSurvivesAStoppedInstall(t *testing.T) {
	dir := t.TempDir()
	installer := &Installer{Dir: dir}
	agent := Agent{ID: "fake", Name: "Fake", Version: "1.0.0"}
	launcher := Launcher{ID: "npx", Bin: "bin", BinWindows: "bin"}
	name := "agent"
	if PlatformKey()[:7] == "windows" {
		name = "agent.cmd"
	}
	// An install that stopped half way has no marker, so it is not used.
	broken := filepath.Join(dir, "fake", "1.0.0-dead", "bin")
	if err := os.MkdirAll(broken, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(broken, name), []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := installer.packages(agent, launcher); len(got) != 0 {
		t.Fatalf("an unfinished install is used: %+v", got)
	}
	program, err := launcher.program(filepath.Join(dir, "fake", "1.0.0-dead"), "fake", "@scope/agent@1.0.0")
	if err != nil || program != filepath.Join("bin", name) {
		t.Fatalf("program %q %v", program, err)
	}
	old := time.Now().Add(-2 * unfinishedInstall)
	if err := os.Chtimes(filepath.Join(dir, "fake", "1.0.0-dead"), old, old); err != nil {
		t.Fatal(err)
	}
	installer.removeOldPackages(agent, launcher)
	if _, err := os.Stat(broken); !os.IsNotExist(err) {
		t.Fatalf("the unfinished install stays: %v", err)
	}
}

func TestPackageProgramOnEachSystem(t *testing.T) {
	launcher := Launcher{Bin: "bin", BinWindows: "."}
	write := func(dir string, names ...string) {
		t.Helper()
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, name := range names {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(strings.TrimSuffix(name, "code.cmd")), 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	windows, linux, aliases := t.TempDir(), t.TempDir(), t.TempDir()
	write(windows, "gemini", "gemini.cmd", "gemini.ps1")
	write(filepath.Join(linux, "bin"), "codex-acp", "helper")
	if got, err := launcher.programFor("windows", windows, "gemini", "@google/gemini-cli@1.0.0"); err != nil || got != "gemini.cmd" {
		t.Fatalf("windows %q %v", got, err)
	}
	if got, err := launcher.programFor("linux", linux, "codex", "@zed/codex-acp@2.0.0"); err != nil || got != filepath.Join("bin", "codex-acp") {
		t.Fatalf("linux %q %v", got, err)
	}
	// One package gives its program the name of the agent and another one.
	write(aliases, "kilo.cmd", "kilocode.cmd", "unrelated.cmd")
	if got, err := launcher.programFor("windows", aliases, "kilo", "@kilocode/cli@7.8.32"); err != nil || got != "kilo.cmd" {
		t.Fatalf("agent name %q %v", got, err)
	}
	same := t.TempDir()
	write(same, "zed.cmd", "zedcode.cmd")
	if err := os.WriteFile(filepath.Join(same, "zedcode.cmd"), []byte("zed.cmd"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := launcher.programFor("windows", same, "none", "@x/cli@1"); err != nil || got != "zed.cmd" {
		t.Fatalf("two names of one program %q %v", got, err)
	}
	if _, err := launcher.programFor("linux", linux, "none", "other"); err == nil {
		t.Fatal("Crude chose one of two unknown programs")
	}
	for pkg, want := range map[string]string{"@a/b@1": "b", "agent==1.2": "agent", "plain": "plain", "x@1": "x"} {
		if got := packageName(pkg); got != want {
			t.Errorf("packageName(%q) = %q", pkg, got)
		}
	}
}

// A memory that Crude finds during a turn is a fact, not a message. An agent
// that writes its answer does not get it, because it would answer twice; it
// goes with the next prompt. An agent that works gets it after a tool.
func TestMemoryDuringATurnStartsNoSecondAnswer(t *testing.T) {
	const memory = "the project color is teal"
	recall := func(run *fakeRun) {
		started := false
		run.agent.RecallMemories = func(ctx context.Context, _ []provider.ChatMessage) *turnloop.MemoryRecall {
			if started {
				return nil
			}
			started = true
			return turnloop.StartMemoryRecall(ctx, func(context.Context) (func() (string, error), error) {
				time.Sleep(200 * time.Millisecond)
				return func() (string, error) { return memory, nil }, nil
			})
		}
	}
	history := []provider.ChatMessage{
		{Role: "user", Content: provider.TextContent("hi"), InternalID: "user-0", Origin: "human"},
		{Role: "assistant", Content: provider.TextContent("Hello."), InternalID: "assistant-0"},
	}
	t.Run("answer", func(t *testing.T) {
		run := offering(t, "steer")
		recall(run)
		first := run.turn(turnContext(t), history, "please think", "")
		prompts := promptsOf(t, run)
		if len(prompts) != 1 || len(logValues(t, run.logPath, "steer")) != 0 {
			t.Fatalf("%d prompts, %d notes for one message", len(prompts), len(logValues(t, run.logPath, "steer")))
		}
		run.turn(turnContext(t), first.messages, "hello", "")
		if prompts = promptsOf(t, run); len(prompts) != 2 || !strings.Contains(prompts[1], memory) {
			t.Fatalf("the memory is lost: %q", prompts[len(prompts)-1])
		}
	})
	t.Run("work", func(t *testing.T) {
		run := offering(t, "steer")
		recall(run)
		run.turn(turnContext(t), history, "please work for a second", "")
		if got := logEntry(t, run, "steer").Text; !strings.Contains(got, memory) || len(promptsOf(t, run)) != 1 {
			t.Fatalf("the agent got %q", got)
		}
	})
}

// Some agent programs keep one tool server for a folder, so the server of the
// newest session gets the calls of every session. Each call must still run in
// the turn that made it, also when both sessions work at the same time.
func TestSharedToolServerServesEachSession(t *testing.T) {
	folder := t.TempDir()
	for name, input := range map[string]func(run string) string{
		"named in the call":     func(string) string { return "please use crude with-session" },
		"announced in its turn": func(run string) string { return "please use crude " + filepath.Join(folder, run) },
	} {
		t.Run(name, func(t *testing.T) {
			first := offering(t, "http", "one-server")
			second := first.sibling("session-2")
			second.agent.FilteredTools = first.agent.FilteredTools
			runs := map[string]*fakeRun{"first": first, "second": second}
			both := make(chan struct{})
			var arrived atomic.Int32
			for name, run := range runs {
				run.agent.ToolFn = func(context.Context, string, map[string]any) (tools.ToolResult, error) {
					if arrived.Add(1) == 2 {
						close(both)
					}
					select {
					case <-both:
					case <-time.After(10 * time.Second):
					}
					return tools.ToolResult{Content: "ran for the " + name}, nil
				}
				if reason := run.turn(turnContext(t), nil, "hello", "").doneReason(); reason != "completed" {
					t.Fatalf("done %q", reason)
				}
			}
			results := map[string]runResult{}
			var mu sync.Mutex
			var group sync.WaitGroup
			for name, run := range runs {
				group.Go(func() {
					result := run.turn(turnContext(t), nil, input(name), turnloop.PermissionAllow)
					mu.Lock()
					results[name] = result
					mu.Unlock()
				})
			}
			group.Wait()
			for name := range runs {
				if text := transcript(results[name].messages); !strings.Contains(text, "result: ran for the "+name) {
					t.Errorf("the %s session:\n%s", name, text)
				}
			}
			// The other session is idle now.
			result := first.turn(turnContext(t), nil, "please use crude", turnloop.PermissionAllow)
			if text := transcript(result.messages); !strings.Contains(text, "result: ran for the first") {
				t.Fatalf("transcript:\n%s", text)
			}
		})
	}
}

// The address of a closed session answers until the last session of its folder
// closes, because an open session can depend on it.
func TestToolAddressLivesAsLongAsItsFolder(t *testing.T) {
	var server toolServer
	defer server.close()
	proc := &process{}
	open := func(place toolPlace) *toolLink {
		link, err := server.open(place, nil, false)
		if err != nil {
			t.Fatal(err)
		}
		return link
	}
	first, second := open(toolPlace{proc, "/a"}), open(toolPlace{proc, "/a"})
	other := open(toolPlace{&process{}, "/a"})
	answers := func(link *toolLink) bool {
		response, err := http.Get(link.address())
		if err != nil {
			t.Fatal(err)
		}
		_ = response.Body.Close()
		return response.StatusCode != http.StatusNotFound
	}
	second.close()
	if !answers(second) || !answers(first) {
		t.Fatal("the address of the folder does not answer while a session is open")
	}
	first.close()
	if answers(first) || answers(second) {
		t.Fatal("a closed folder still answers")
	}
	if !answers(other) {
		t.Fatal("the session of another program lost its tools")
	}
}

// An agent that opens its earlier session but refuses every prompt in it gets
// a new session with the conversation, so the person's message is answered.
func TestRefusedSessionStartsOver(t *testing.T) {
	run := offering(t, "lost-sessions")
	one := run.turn(turnContext(t), nil, "hello", "")
	if one.doneReason() != "completed" {
		t.Fatalf("first turn: %+v", one.events)
	}
	// The program ends and a new one resumes the session.
	run.harness.Pool.Close()
	run.harness.Pool = &Pool{Installer: run.harness.Installer, IdleTimeout: time.Minute}
	run.harness.Runner.Pool = run.harness.Pool
	for range maxSessionFailures {
		if got := run.turn(turnContext(t), one.messages, "again", ""); got.doneReason() == "completed" {
			t.Fatal("the lost session answered")
		}
	}
	last := run.turn(turnContext(t), one.messages, "again", "")
	if last.doneReason() != "completed" {
		t.Fatalf("the message had no answer: %+v", last.events)
	}
	entries := readFakeLog(t, run.logPath)
	if prompt := entries[len(entries)-1]; prompt.Method != "prompt" || !strings.Contains(prompt.Text, "hello") || !strings.Contains(prompt.Text, "again") {
		t.Fatalf("the new session did not get the conversation: %+v", prompt)
	}
}

func TestModelOfTheCrudeAccountIsChosen(t *testing.T) {
	choices := acp.SessionConfigSelectOptionsUngrouped{
		{Value: "opencode-go/haiku", Name: "OpenCode Go/Haiku"}, {Value: "crude/haiku", Name: "Proxy/haiku"}, {Value: "other/luna", Name: "Luna"},
	}
	option := &acp.SessionConfigOptionSelect{Options: acp.SessionConfigSelectOptions{Ungrouped: &choices}}
	for value, want := range map[string]string{"haiku": "crude/haiku", "luna": "other/luna", "crude/haiku": "crude/haiku", "aiku": ""} {
		if got, _ := matchOption(option, value); string(got) != want {
			t.Errorf("%s: %q, want %q", value, got, want)
		}
	}
}
