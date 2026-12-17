package harness

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"crude/agent/provider"
)

// secretRun is a fake agent account whose launch settings hold a credential.
func secretRun(t *testing.T, dir string) *fakeRun {
	t.Helper()
	run := newFakeRun(t, dir)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	values := url.Values{
		"path": {self},
		"arg":  {"--token=arg-secret-1234"},
		"env":  {fakeAgentEnv + "=1", fakeLogEnv + "=" + run.logPath, "AGENT_API_KEY=env-secret-5678"},
	}
	run.agent = run.newAgent(&provider.Provider{Name: "Fake agent", StandardName: provider.AgentProtocolID, BaseURL: "acp:command?" + values.Encode()})
	return run
}

func TestSavedAgentLinkHoldsNoCredential(t *testing.T) {
	dir := t.TempDir()
	ctx := turnContext(t)
	first := secretRun(t, dir)
	one := first.turn(ctx, nil, "hello", "")
	if one.doneReason() != "completed" {
		t.Fatalf("first turn: %+v", one.events)
	}
	first.harness.Close()
	saved, err := os.ReadFile(filepath.Join(dir, "agents", "sessions.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"arg-secret-1234", "env-secret-5678", fakeLogEnv} {
		if strings.Contains(string(saved), secret) {
			t.Fatalf("the saved link holds %q:\n%s", secret, saved)
		}
	}

	// After a restart the link still resumes the agent session, and the
	// accepted turn is not sent again.
	second := secretRun(t, dir)
	two := second.turn(ctx, one.messages, "again", "")
	if !strings.Contains(two.text(), "Reply to again.") {
		t.Fatalf("second turn text %q", two.text())
	}
	// Both processes write one log: look at what came after the resume.
	resumed, prompts := false, 0
	for _, entry := range readFakeLog(t, second.logPath) {
		switch {
		case entry.Method == "resume":
			resumed = true
		case entry.Method == "prompt" && resumed:
			prompts++
			if strings.Contains(entry.Text, "hello") {
				t.Fatalf("the resumed session got the accepted turn again: %q", entry.Text)
			}
		}
	}
	if !resumed || prompts != 1 {
		t.Fatalf("resumed=%v prompts after the resume=%d", resumed, prompts)
	}
}

func TestUnsavedAgentLinkIsShown(t *testing.T) {
	dir := t.TempDir()
	run := newFakeRun(t, dir)
	// A folder in place of the links file makes each save fail.
	if err := os.MkdirAll(filepath.Join(dir, "agents", "sessions.json", "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	result := run.turn(turnContext(t), nil, "hello", "")
	if result.doneReason() != "completed" {
		t.Fatalf("done reason %q", result.doneReason())
	}
	if len(result.ofType("agent_session_link_unsaved")) != 1 {
		t.Fatalf("the failed save was not shown: %+v", result.events)
	}
}
