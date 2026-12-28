package harness

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"crude/agent/safety"
	"crude/agent/turnloop"
	"crude/internal/network"
)

// logValues returns the values that the fake agent logged for method.
func logValues(t *testing.T, path, method string) []string {
	t.Helper()
	var out []string
	for _, entry := range readFakeLog(t, path) {
		if entry.Method == method {
			out = append(out, entry.Value)
		}
	}
	return out
}

func editTarget(t *testing.T, run *fakeRun) string {
	t.Helper()
	target := filepath.Join(run.workDir, "notes.txt")
	if err := os.WriteFile(target, []byte("old text\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return target
}

func fileText(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func turnContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func TestPermissionOffersOnlyTheAgentsAnswers(t *testing.T) {
	run := newFakeRun(t, "")
	target := editTarget(t, run)
	var choices []string
	result := run.turnWith(turnContext(t), nil, "please edit always-only "+target, func(data map[string]string) string {
		choices = append(choices, data["choices"])
		// "allow once" is not on offer. Crude must not widen it to "always".
		return turnloop.PermissionAllow
	})
	if len(choices) != 1 || choices[0] != "always,deny" {
		t.Fatalf("offered choices %q", choices)
	}
	if got := logValues(t, run.logPath, "permission"); len(got) != 1 || got[0] != "reject" {
		t.Fatalf("the agent got %q, want its reject answer", got)
	}
	if text := fileText(t, target); text != "old text\n" {
		t.Fatalf("an answer the agent did not offer changed the file: %q (%s)", text, result.text())
	}
}

func TestPermissionAlwaysSelectsOnlyTheAlwaysOption(t *testing.T) {
	run := newFakeRun(t, "")
	target := editTarget(t, run)
	run.turn(turnContext(t), nil, "please edit always-only "+target, turnloop.PermissionAlways)
	if got := logValues(t, run.logPath, "permission"); len(got) != 1 || got[0] != "always" {
		t.Fatalf("the agent got %q, want always", got)
	}
	if text := fileText(t, target); text != "new text\n" {
		t.Fatalf("file %q", text)
	}
}

// "Always" is Crude's own promise for this session and this file, as for
// Crude's own tools. The agent gets "allow once" each time, so its own rules do
// not change.
func TestPermissionAlwaysStaysInCrude(t *testing.T) {
	run := newFakeRun(t, "")
	target := editTarget(t, run)
	var choices []string
	result := run.turnWith(turnContext(t), nil, "please edit "+target, func(data map[string]string) string {
		choices = append(choices, data["choices"])
		return turnloop.PermissionAlways
	})
	if len(choices) == 0 || choices[0] != "allow,always,deny" {
		t.Fatalf("offered choices %q", choices)
	}
	if got := logValues(t, run.logPath, "permission"); len(got) != 1 || got[0] != "allow" {
		t.Fatalf("the agent got %q, want allow once", got)
	}
	if text := fileText(t, target); text != "new text\n" {
		t.Fatalf("file %q", text)
	}
	kept := result.ofType("confirmation_always")
	if len(kept) != 1 {
		t.Fatalf("Crude kept %d answers", len(kept))
	}
	if data, _ := kept[0].Data.(map[string]string); data["target"] != target || data["tool"] != "edit_file" {
		t.Fatalf("Crude kept %+v", kept[0].Data)
	}
}

func TestPermissionDenySendsTheRejectOption(t *testing.T) {
	run := newFakeRun(t, "")
	target := editTarget(t, run)
	run.turn(turnContext(t), nil, "please edit "+target, turnloop.PermissionDeny)
	if got := logValues(t, run.logPath, "permission"); len(got) != 1 || got[0] != "reject" {
		t.Fatalf("the agent got %q", got)
	}
}

func TestPermissionCancelledWhileTheQuestionIsOpen(t *testing.T) {
	run := newFakeRun(t, "")
	ctx, cancel := context.WithCancel(turnContext(t))
	defer cancel()
	result := run.turnWith(ctx, nil, "please ask", func(map[string]string) string {
		cancel()
		return ""
	})
	if result.doneReason() != "cancelled" {
		t.Fatalf("done reason %q", result.doneReason())
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		got := logValues(t, run.logPath, "permission")
		if len(got) == 1 {
			if got[0] != "cancelled" {
				t.Fatalf("the agent got %q, want cancelled", got)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the agent's question never ended")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestYoloNeverAnswersAlwaysForThePerson(t *testing.T) {
	run := newFakeRun(t, "")
	run.agent.YoloMode = func() bool { return true }
	target := editTarget(t, run)
	asked := 0
	run.turnWith(turnContext(t), nil, "please edit always-only "+target, func(map[string]string) string {
		asked++
		return turnloop.PermissionDeny
	})
	if asked != 1 {
		t.Fatalf("YOLO answered an always-only question for the person: asked %d times", asked)
	}
	if text := fileText(t, target); text != "old text\n" {
		t.Fatalf("file %q", text)
	}
}

func TestLateRequestsChangeNothing(t *testing.T) {
	run := newFakeRun(t, "")
	target := editTarget(t, run)
	result := run.turn(turnContext(t), nil, "please linger "+target, "")
	if result.doneReason() != "completed" {
		t.Fatalf("done reason %q", result.doneReason())
	}
	deadline := time.Now().Add(10 * time.Second)
	for len(logValues(t, run.logPath, "linger-done")) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the late requests did not end")
		}
		time.Sleep(20 * time.Millisecond)
	}
	for _, method := range []string{"late-read", "late-write", "late-terminal", "unknown-read"} {
		got := logValues(t, run.logPath, method)
		if len(got) != 1 || !strings.HasPrefix(got[0], "refused") {
			t.Fatalf("%s: %q, want refused", method, got)
		}
	}
	if text := fileText(t, target); text != "old text\n" {
		t.Fatalf("a late write changed the file: %q", text)
	}
	if _, err := os.Stat(target + ".ran"); !os.IsNotExist(err) {
		t.Fatalf("a late command ran: %v", err)
	}
}

func TestAgentReadsTheEditorsUnsavedText(t *testing.T) {
	run := newFakeRun(t, "")
	target := editTarget(t, run)
	run.agent.OpenDocument = func(path string) (string, bool) {
		if path == target {
			return "unsaved text\n", true
		}
		return "", false
	}
	run.turn(turnContext(t), nil, "please edit "+target, turnloop.PermissionAllow)
	var read string
	for _, entry := range readFakeLog(t, run.logPath) {
		if entry.Method == "read" {
			read = entry.Text
		}
	}
	if read != "unsaved text\n" {
		t.Fatalf("the agent read %q, want the editor's text", read)
	}
}

// A read-only turn refuses a change without a question, and the agent learns
// why.
func TestReadOnlyTurnRefusesWritesAndCommands(t *testing.T) {
	run := newFakeRun(t, "")
	run.agent.Policy = safety.ReadOnlyPolicy()
	target := editTarget(t, run)
	result := run.turn(turnContext(t), nil, "please edit "+target, turnloop.PermissionAllow)
	if asked := result.ofType("blocking"); len(asked) != 0 {
		t.Fatalf("a read-only turn asked the person: %+v", asked)
	}
	if !strings.Contains(result.text(), "The edit was rejected.") {
		t.Fatalf("text %q", result.text())
	}
	told := false
	for _, entry := range readFakeLog(t, run.logPath) {
		told = told || entry.Method == "prompt" && strings.Contains(entry.Text, "This agent can only read.")
	}
	if !told {
		t.Fatal("the agent does not know why Crude refused")
	}
	if text := fileText(t, target); text != "old text\n" {
		t.Fatalf("a read-only turn changed the file: %q", text)
	}
	run.mu.Lock()
	defer run.mu.Unlock()
	if _, ok := run.writes[target]; ok {
		t.Fatal("a read-only turn ran the file tool")
	}
}

func TestCommandTheAgentDidNotAskAboutNeedsThePerson(t *testing.T) {
	run := newFakeRun(t, "")
	target := editTarget(t, run)
	var questions []string
	result := run.turnWith(turnContext(t), nil, "please edit unasked "+target, func(data map[string]string) string {
		questions = append(questions, data["operation"])
		if data["operation"] == "Run command" {
			return turnloop.PermissionDeny
		}
		return turnloop.PermissionAllow
	})
	if len(questions) != 2 || questions[1] != "Run command" {
		t.Fatalf("questions %q", questions)
	}
	if got := logValues(t, run.logPath, "terminal"); len(got) != 1 || !strings.HasPrefix(got[0], "refused") {
		t.Fatalf("terminal %q, want refused (%s)", got, result.text())
	}
}

func TestTerminalStartRacingSessionReleaseIsStopped(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(t.TempDir(), "ran")
	terms := newTerminals(network.Proxy{})
	request := acp.CreateTerminalRequest{SessionId: "s1", Command: self, Env: []acp.EnvVariable{{Name: fakeEchoEnv, Value: "x"}}}
	if _, err := terms.create(request, t.TempDir(), func() bool { return false }); err == nil {
		t.Fatal("a terminal of a released session was kept")
	}
	terms.mu.Lock()
	open := len(terms.all)
	terms.mu.Unlock()
	if open != 0 {
		t.Fatalf("%d terminals kept", open)
	}
	terms.closeAll()
	request.Env = []acp.EnvVariable{{Name: fakeTouchEnv, Value: marker}}
	if _, err := terms.create(request, t.TempDir(), nil); err == nil {
		t.Fatal("a terminal started after close")
	}
	time.Sleep(200 * time.Millisecond)
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("a command ran after close: %v", err)
	}
}

// A terminal keeps all of a command's output when the agent gives no limit,
// and returns the newest bytes within the limit that the agent gives.
func TestTerminalKeepsAllOutputWithoutALimit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	terms := newTerminals(network.Proxy{})
	t.Cleanup(terms.closeAll)
	script := `head -c 3145728 /dev/zero | tr '\0' x; printf END`
	run := func(limit *uint64) (string, bool) {
		id, err := terms.create(acp.CreateTerminalRequest{SessionId: "s1", Command: "sh", Args: []string{"-c", script}, OutputByteLimit: limit}, t.TempDir(), nil)
		if err != nil {
			t.Fatal(err)
		}
		term, err := terms.get("s1", id)
		if err != nil {
			t.Fatal(err)
		}
		select {
		case <-term.exited:
		case <-time.After(30 * time.Second):
			t.Fatal("the command did not end")
		}
		output, truncated, _ := term.snapshot()
		return output, truncated
	}
	output, truncated := run(nil)
	if len(output) != 3<<20+3 || truncated || !strings.HasSuffix(output, "END") {
		t.Fatalf("no limit: %d bytes, truncated %v", len(output), truncated)
	}
	limit := uint64(1000)
	output, truncated = run(&limit)
	if len(output) != 1000 || !truncated || !strings.HasSuffix(output, "END") {
		t.Fatalf("limit 1000: %d bytes, truncated %v", len(output), truncated)
	}
}
