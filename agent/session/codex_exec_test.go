//go:build !windows

package session

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"crude/agent/collaboration"
	"crude/agent/provider"
	"crude/agent/safety"
	"crude/agent/tools"
	"crude/internal/providersim"
	"crude/types/command"
	"crude/workspace/commandrun"
)

// The command cannot finish until the agent has handled another step and
// returned to idle. No model request polls for the final output.
func TestNativeOutputReadYieldsAndCompletionWakesIdleAgent(t *testing.T) {
	server := providersim.New(t)
	server.Respond(func(r providersim.Request) providersim.Turn {
		switch r.Index {
		case 1:
			return simTool("launch", "exec_command", `{"cmd":"read value < release && printf 'exit:%s' \"$value\"","shell":"/bin/sh","login":false,"yield_time_ms":250}`)
		case 2:
			return simTool("snapshot", "write_stdin", `{"session_id":1,"chars":"","yield_time_ms":300000}`)
		case 3:
			return simTool("independent", "read_file", `{"path":"other.txt"}`)
		case 4:
			return providersim.Text("Independent work complete.")
		default:
			return providersim.Text("Received the command result.")
		}
	})
	home, project := t.TempDir(), t.TempDir()
	path := filepath.Join(project, "release")
	if err := unix.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	gate, err := os.OpenFile(path, os.O_RDWR|unix.O_NONBLOCK, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer gate.Close()
	if err := os.WriteFile(filepath.Join(project, "other.txt"), []byte("independent evidence"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := mediaAttributionConfig(server.BaseURL(providersim.Codex), "gpt-command-events", "codex")
	s, err := NewWithSessionDir("", cfg, home, home)
	if err != nil {
		t.Fatal(err)
	}
	store, err := collaboration.Attach(s.db, project, filepath.Join(home, "locks"))
	if err != nil {
		s.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close(); _ = store.Close() })
	s.SetWorkDir(project)
	s.SetYolo(true)
	s.SetCollaboration(store, "native-command-owner")
	sender := newMockEventSender()
	root, err := s.NewOrchestrator(sender)
	if err != nil {
		t.Fatal(err)
	}
	if !root.SubmitInput(provider.PlainInput("Start the check and read the other file.")) {
		t.Fatal("input rejected")
	}
	waitControlJourneyTurn(t, sender, root, "completed")
	requests := server.Requests()
	if len(requests) != 4 || !strings.Contains(string(requests[3].Raw), "independent evidence") {
		t.Fatalf("independent step did not run: %d requests", len(requests))
	}
	job, ok := s.asyncMgr.Check("auto-1")
	if !ok || job.Status != command.Running {
		t.Fatalf("missing running job: %+v", job)
	}
	var snapshot command.Result
	for _, message := range requests[2].Effective.Messages {
		for _, part := range message.Parts {
			if part.Kind == providersim.PartToolResult && part.CallID == "snapshot" {
				snapshot, _ = tools.ParseCommandResult("write_stdin", part.Text)
			}
		}
	}
	if snapshot.PID != job.PID || snapshot.SessionID != 1 || snapshot.ExitCode != nil || !strings.Contains(snapshot.Retrieval, "command_outcome") {
		t.Fatalf("snapshot did not identify the live job and automatic completion: %+v", snapshot)
	}
	if _, err := gate.WriteString("37\n"); err != nil {
		t.Fatal(err)
	}
	waitControlJourneyTurn(t, sender, root, "completed")
	requests = server.Requests()
	if len(requests) != 5 {
		t.Fatalf("expected one idle wake, got %d requests", len(requests))
	}
	page, err := store.Page(t.Context(), collaboration.PageQuery{RecipientID: root.ID, Kind: collaboration.EventCommandOutcome})
	if err != nil || len(page.Events) != 1 || page.Events[0].Command == nil || page.Events[0].Command.PID != job.PID || page.Events[0].RunID == "" {
		t.Fatalf("wrong completion evidence: %+v, %v", page, err)
	}
	// A status preview can also contain the last output line. Count only
	// the attributed delivery, not a match in a status or tool description.
	delivered := 0
	for _, message := range requests[4].Effective.Messages {
		text := simText(message.Parts)
		if strings.Contains(text, page.Events[0].ID) && strings.Contains(text, "exit:37") {
			delivered++
		}
	}
	if delivered != 1 {
		t.Fatalf("expected one attributed completion, got %d", delivered)
	}
}

func TestNativeLaunchYieldsToHumanSteering(t *testing.T) {
	s, store, owner, _ := collaborationContractFixture(t)
	s.asyncMgr = commandrun.New()
	defer s.asyncMgr.CloseAndWait()
	run, err := store.StartRun(t.Context(), collaboration.StartRunRequest{
		AgentID: owner.ID, RuntimeEpoch: owner.RuntimeEpoch, Origin: collaboration.OriginHuman,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Publish(t.Context(), collaboration.PublishRequest{
		SenderID: "human", Origin: collaboration.OriginHuman, Kind: collaboration.EventHumanSteering, RunID: run.ID,
		IdempotencyKey: "steer-native", RecipientIDs: []string{owner.ID}, Body: "Read this now.",
	}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*humanInputGrace+10*time.Second)
	defer cancel()
	ctx = context.WithValue(ctx, tools.ExecutionIdentityKey{}, tools.ExecutionIdentity{AgentID: owner.ID})
	call := s.buildToolFnAtRoot(nil, nil, t.TempDir())
	for _, step := range []struct {
		name string
		args map[string]any
	}{
		{"exec_command", map[string]any{"cmd": "read first; read second", "shell": "/bin/sh", "login": false, "yield_time_ms": 30000}},
		{"write_stdin", map[string]any{"session_id": 1, "chars": "first\n", "yield_time_ms": 30000}},
	} {
		out, err := call(ctx, step.name, step.args)
		result, ok := tools.ParseCommandResult(step.name, out.Content)
		if err != nil || !ok || result.SessionID != 1 || result.ExitCode != nil || result.Cancelled {
			t.Fatalf("%s held human input or killed the command: %s %v", step.name, out.Content, err)
		}
	}
	page, err := store.Page(ctx, collaboration.PageQuery{RecipientID: owner.ID, Unadmitted: true})
	if err != nil || len(page.Events) != 1 {
		t.Fatalf("returning the command consumed the message: %+v %v", page, err)
	}
}

func TestNativeCommandSessionContinuesOnSameManager(t *testing.T) {
	s := &Session{}
	mgr := commandrun.New()
	defer mgr.CloseAndWait()
	result, err := s.executeCodexCommand(t.Context(), mgr, t.TempDir(), "exec_command", map[string]any{"cmd": "read x; printf 'received:%s' \"$x\"", "shell": "/bin/sh", "login": false, "yield_time_ms": 250}, safety.DefaultCommandPolicy())
	if err != nil {
		t.Fatal(err)
	}
	var first command.Result
	if err := json.Unmarshal([]byte(result.Content), &first); err != nil {
		t.Fatal(err)
	}
	if first.SessionID == 0 {
		t.Fatalf("missing session %s", result.Content)
	}
	result, err = s.executeCodexCommand(t.Context(), mgr, "", "write_stdin", map[string]any{"session_id": first.SessionID, "chars": "hello\n", "yield_time_ms": 1000}, safety.DefaultCommandPolicy())
	if err != nil {
		t.Fatal(err)
	}
	var last command.Result
	if err := json.Unmarshal([]byte(result.Content), &last); err != nil {
		t.Fatal(err)
	}
	if last.ExitCode == nil || *last.ExitCode != 0 || !strings.Contains(last.Output, "received:hello") {
		t.Fatalf("%+v", last)
	}
}
