package harness

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"crude/agent/provider"
	"crude/agent/turnloop"
	"crude/types/conversation"
)

func promptsOf(t *testing.T, run *fakeRun) []string {
	t.Helper()
	var prompts []string
	for _, entry := range readFakeLog(t, run.logPath) {
		if entry.Method == "prompt" {
			prompts = append(prompts, strings.TrimSpace(entry.Text))
		}
	}
	return prompts
}

// The person's command goes to the agent alone, because agents read a command
// only at the start of a prompt. What Crude had to say goes with the next
// message.
func TestAgentCommandGoesAlone(t *testing.T) {
	run := offering(t, "commands")
	run.harness.Runner.Commands = &CommandLists{Path: filepath.Join(t.TempDir(), "commands.json")}
	first := run.turn(turnContext(t), nil, "/review the parser", "")
	run.turn(turnContext(t), first.messages, "thank you", "")
	prompts := promptsOf(t, run)
	if len(prompts) != 2 || prompts[0] != "/review the parser" {
		t.Fatalf("prompts %q", prompts)
	}
	if !strings.Contains(prompts[1], "<agent_program_contract>") || !strings.Contains(prompts[1], "\nthank you\n") {
		t.Fatalf("the instructions are lost: %q", prompts[1])
	}

	// The picker knows the commands before the next session starts, also in
	// another folder and in a new Crude.
	lists := &CommandLists{Path: run.harness.Runner.Commands.Path}
	want := []conversation.AgentCommand{{Name: "review", Description: "Review the changes", Hint: "what to review"}, {Name: "status", Description: "Show the state"}}
	address, err := run.agent.Provider.AgentAddress()
	if err != nil {
		t.Fatal(err)
	}
	for _, folder := range []string{run.workDir, t.TempDir()} {
		if got := lists.Get(address.ID(), folder); !slices.Equal(got, want) {
			t.Fatalf("commands %+v", got)
		}
	}
	if got := lists.Get("another-agent", run.workDir); len(got) != 0 {
		t.Fatalf("commands of another agent %+v", got)
	}
}

// Text that only looks like a command is a normal message.
func TestOnlyKnownCommandsGoAlone(t *testing.T) {
	commands := []conversation.AgentCommand{{Name: "review"}}
	human := func(text string) provider.ChatMessage {
		return provider.ChatMessage{Role: "user", Content: provider.TextContent(text), Origin: provider.OriginHuman}
	}
	fact := provider.ChatMessage{Role: "user", Content: provider.TextContent("a fact"), Origin: provider.OriginRuntimeContext}
	answer := provider.ChatMessage{Role: "assistant", Content: provider.TextContent("yes")}
	for name, test := range map[string]struct {
		messages []provider.ChatMessage
		want     bool
	}{
		"command":            {[]provider.ChatMessage{fact, human("/review now"), fact}, true},
		"other case":         {[]provider.ChatMessage{human("/Review")}, true},
		"unknown":            {[]provider.ChatMessage{human("/tmp is full")}, false},
		"path":               {[]provider.ChatMessage{human("/review/notes.txt is empty")}, false},
		"text before":        {[]provider.ChatMessage{human("please /review")}, false},
		"two messages":       {[]provider.ChatMessage{human("/review"), human("quickly")}, false},
		"after an answer":    {[]provider.ChatMessage{human("hello"), answer, human("/review")}, false},
		"nothing but a fact": {[]provider.ChatMessage{fact}, false},
	} {
		if _, got := commandInput(test.messages, 0, commands); got != test.want {
			t.Errorf("%s: command %v, want %v", name, got, test.want)
		}
	}
}

// A command that the person sends while the agent works waits for the end of
// the turn: in the middle of a turn, an agent reads it as text.
func TestAgentCommandWaitsForTheTurn(t *testing.T) {
	for name, offers := range map[string][]string{"takes input": {"commands", "steer"}, "takes no input": {"commands"}} {
		t.Run(name, func(t *testing.T) {
			run := offering(t, offers...)
			address, err := run.agent.Provider.AgentAddress()
			if err != nil {
				t.Fatal(err)
			}
			run.harness.Runner.Commands = &CommandLists{}
			run.harness.Runner.Commands.Put(address.ID(), t.TempDir(), []conversation.AgentCommand{{Name: "status"}})
			result := steerDuring(t, run, "please work for a second", "/status")
			if reason := result.doneReason(); reason != "completed" {
				t.Fatalf("done %q", reason)
			}
			prompts := promptsOf(t, run)
			if len(prompts) != 2 || prompts[1] != "/status" || len(logValues(t, run.logPath, "cancel")) != 0 || len(logValues(t, run.logPath, "steer")) != 0 {
				t.Fatalf("%d prompts, the last is %q", len(prompts), prompts[len(prompts)-1])
			}
		})
	}
}

func TestAdvertisedCompactIsAnIsolatedCommand(t *testing.T) {
	run := offering(t, "compact")
	var command turnloop.ProgramCompactor
	run.agent.BindProgramCompactor = func(c turnloop.ProgramCompactor) { command = c }
	pending := "req-1"
	run.agent.CompactionRequest = func() string { return pending }
	run.agent.FinishCompactionRequest = func(id string) {
		if id != "req-1" {
			t.Fatal(id)
		}
		pending = ""
	}
	first := run.turn(turnContext(t), nil, "please think", "")
	if len(first.ofType("context_compacted")) != 1 || pending != "" || first.doneReason() != "completed" || !command.Available() {
		t.Fatal("no command at prompt boundary")
	}
	if got := promptsOf(t, run); len(got) != 2 || got[1] != "/compact" {
		t.Fatalf("unexpected prompts %q", got)
	}
	if err := command.Run(turnContext(t)); err != nil {
		t.Fatal(err)
	}
	if got := promptsOf(t, run); len(got) != 3 || got[2] != "/compact" {
		t.Fatalf("idle command: %q", got)
	}
	other := offering(t, "commands")
	other.agent.BindProgramCompactor = func(c turnloop.ProgramCompactor) { command = c }
	other.turn(turnContext(t), nil, "/status", "")
	if command.Available() || command.Run(turnContext(t)) == nil || len(promptsOf(t, other)) != 1 {
		t.Fatal("an unadvertised command became a prompt")
	}
}

func TestAdvertisedCompactNeedsConfirmation(t *testing.T) {
	run := offering(t, "compact", "no-confirmation")
	var command turnloop.ProgramCompactor
	run.agent.BindProgramCompactor = func(c turnloop.ProgramCompactor) { command = c }
	run.turn(turnContext(t), nil, "please think", "")
	if !command.Available() {
		t.Fatal("the session did not advertise /compact")
	}
	if err := command.Run(turnContext(t)); err == nil || !strings.Contains(err.Error(), "did not confirm") {
		t.Fatalf("a prompt reply alone is not proof of compaction: %v", err)
	}
}
