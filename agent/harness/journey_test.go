package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"crude/agent/provider"
	"crude/agent/turnloop"
)

// journeyEnv names a JSON list of real agent programs for
// TestRealAgentJourneys. Each entry is {"name", "path", "args", "env"}: the
// agent's own program in its ACP mode, and the environment that points it at
// a model, such as a local test model server. The test does not run without
// it, because it needs the agents installed.
const journeyEnv = "CRUDE_ACP_JOURNEY_AGENTS"

type journeyAgent struct {
	Name string   `json:"name"`
	Path string   `json:"path"`
	Args []string `json:"args"`
	Env  []string `json:"env"`
}

// TestRealAgentJourneys drives real agent programs through Crude's ACP
// client: a prompt whose answer streams, a tool call that the agent asks
// permission for and Crude allows, a cancel of a slow turn, and a resume of
// the same agent session by a new Crude process. The model server that the
// agents use answers the first prompt with a shell call that prints 65,530 x
// and THEEND, answers after a tool result with text, and holds a request
// with SLOWDOWN for a minute.
func TestRealAgentJourneys(t *testing.T) {
	spec := os.Getenv(journeyEnv)
	if spec == "" {
		t.Skip(journeyEnv + " names no agent programs")
	}
	var agents []journeyAgent
	if err := json.Unmarshal([]byte(spec), &agents); err != nil {
		t.Fatal(err)
	}
	for _, agent := range agents {
		t.Run(agent.Name, func(t *testing.T) { journey(t, agent) })
	}
}

func journey(t *testing.T, spec journeyAgent) {
	dir := t.TempDir()
	work := filepath.Join(dir, "project")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	big := strings.Repeat("x", 65530) + "THEEND"
	if err := os.WriteFile(filepath.Join(work, "big.txt"), []byte(big), 0o644); err != nil {
		t.Fatal(err)
	}
	values := url.Values{"path": {spec.Path}, "arg": spec.Args, "env": spec.Env}
	account := &provider.Provider{Name: spec.Name, StandardName: provider.AgentProtocolID, BaseURL: "acp:command?" + values.Encode()}
	address := mustAddress(t, account)
	newRun := func() *fakeRun {
		h := New(filepath.Join(dir, "agents"))
		t.Cleanup(h.Close)
		a := turnloop.NewAgent(account, DefaultModel, nil)
		a.External = h.Runner
		a.WorkDir = work
		a.AgentID = "root"
		return &fakeRun{t: t, harness: h, agent: a, workDir: work, writes: map[string]string{}}
	}
	allow := func(map[string]string) string { return turnloop.PermissionAllow }

	// 1. A prompt, streamed output, a tool call and a permission prompt.
	run := newRun()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	first := run.turnWith(ctx, nil, "Run the command.", allow)
	if reason := first.doneReason(); reason != "completed" {
		t.Fatalf("first turn: done reason %q, errors %s", reason, first.errorText())
	}
	if first.text() == "" {
		t.Error("no streamed text reached Crude")
	}
	if len(first.ofType("blocking")) == 0 {
		t.Error("the agent asked no permission for its shell command")
	}
	// Crude keeps all of the result that the agent reports; before the
	// review fix, Crude cut it at 32 KiB. An agent can report less than the
	// whole output itself: OpenCode shortens its tool output above about
	// 50 KB, with a path to its file of the whole output, and Gemini CLI at
	// times reports its terminal view before the end of the output (seen on
	// its own wire, so the agent and not Crude cut it).
	output, complete := 0, false
	for _, message := range first.messages {
		if message.Role != "tool" {
			continue
		}
		text := message.Content.String()
		output = max(output, len(text))
		// An agent's terminal can wrap long lines.
		flat := strings.NewReplacer("\n", "", "\r", "").Replace(text)
		complete = complete || strings.HasSuffix(strings.TrimSpace(flat), "THEEND")
	}
	if output <= 32<<10 {
		for _, message := range first.messages {
			text := message.Content.String()
			t.Logf("%s (%d bytes): %q … %q", message.Role, len(text), text[:min(len(text), 120)], text[max(0, len(text)-120):])
		}
		t.Errorf("the tool result in the transcript has %d bytes; the agent printed %d", output, len(big))
	}
	binding, ok := run.harness.Bindings.Get("session-1", "root", address)
	if !ok || binding.Session == "" {
		t.Fatal("the turn recorded no agent session")
	}
	t.Logf("first turn: %d bytes of text, %d permission prompts, tool result %d bytes (ends with THEEND: %v), agent session %s",
		len(first.text()), len(first.ofType("blocking")), output, complete, binding.Session)

	// 2. A cancel of a slow turn.
	history := first.messages
	slow, stop := context.WithCancel(ctx)
	timer := time.AfterFunc(5*time.Second, stop)
	started := time.Now()
	second := run.turnWith(slow, history, "SLOWDOWN Say something.", allow)
	timer.Stop()
	if reason := second.doneReason(); reason != "cancelled" && reason != "interrupted" {
		t.Fatalf("cancelled turn: done reason %q, errors %s", reason, second.errorText())
	}
	if took := time.Since(started); took > 45*time.Second {
		t.Errorf("the cancel took %s", took)
	}
	t.Logf("cancel: the turn ended as %q after %s", second.doneReason(), time.Since(started).Round(time.Millisecond))
	history = second.messages
	if after, ok := run.harness.Bindings.Get("session-1", "root", address); ok {
		found := false
		for _, message := range history {
			found = found || message.InternalID == after.Synced
		}
		t.Logf("after the cancel: agent session %s, synced message in the history: %v", after.Session, found)
	}

	// 3. A new Crude process resumes the same agent session. The first one
	// ends first, as when Crude restarts: some agents refuse a session that
	// another of their processes holds.
	run.harness.Close()
	again := newRun()
	third := again.turnWith(ctx, history, "AFTERCANCEL What did the command print at its end?", allow)
	if reason := third.doneReason(); reason != "completed" {
		t.Fatalf("resumed turn: done reason %q, errors %s", reason, third.errorText())
	}
	var notes strings.Builder
	for _, event := range third.ofType("thinking") {
		fmt.Fprint(&notes, event.Data)
	}
	if notes.Len() > 0 {
		t.Logf("resumed turn notes: %s", notes.String())
	}
	resumed, ok := again.harness.Bindings.Get("session-1", "root", address)
	if !ok || resumed.Session != binding.Session {
		t.Fatalf("the resumed turn used agent session %q, want %q", resumed.Session, binding.Session)
	}
	t.Logf("resume: a new process continued agent session %s and answered %q", resumed.Session, truncateForLog(third.text()))
}

func truncateForLog(text string) string {
	if len(text) > 80 {
		return text[:80] + "…"
	}
	return text
}
