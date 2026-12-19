package harness

import (
	"context"
	"strings"
	"testing"
	"time"

	"crude/agent/provider"
)

// A session from the agent's own history becomes Crude transcript messages,
// and a Crude session that adopts it continues it in the agent with only the
// new message.
func TestImportedAgentSessionContinuesInTheAgent(t *testing.T) {
	run := newFakeRun(t, "")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	account := run.agent.Provider

	sessions, err := run.harness.Sessions(ctx, account, run.workDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 2 || sessions[0].ID != fakePastSession || sessions[0].Title != "Find the login bug" || sessions[1].ID != "past-0" {
		t.Fatalf("sessions %+v: want the folder's two sessions, newest first", sessions)
	}
	if _, err := run.harness.Sessions(ctx, account, "relative"); err == nil {
		t.Fatal("a relative folder was accepted")
	}

	messages, err := run.harness.History(ctx, account, "deep", fakePastSession, run.workDir)
	if err != nil {
		t.Fatal(err)
	}
	var shape []string
	for _, message := range messages {
		part := message.Role
		switch {
		case message.Role == "user":
			part += ":" + message.Content.String()
		case len(message.ToolCalls) > 0:
			part += ":" + message.ToolCalls[0].Function.Name
		case message.Role == "assistant":
			part += ":" + message.Content.String()
		case message.Role == "tool":
			part += ":" + message.Content.String()
		}
		shape = append(shape, part)
		if message.InternalID == "" {
			t.Fatalf("message without an identity: %+v", message)
		}
	}
	want := []string{
		"user:Find the login bug",
		"assistant:acp_read",
		"tool:func login() {}",
		"assistant:The bug is in login.go.",
		"user:Thanks",
		"assistant:You are welcome.",
	}
	if strings.Join(shape, "|") != strings.Join(want, "|") {
		t.Fatalf("imported transcript\n got %q\nwant %q", shape, want)
	}
	if messages[1].ReasoningContent != "Read the handler." {
		t.Fatalf("the agent's thought is missing: %+v", messages[1])
	}
	if messages[1].ReplayAccount != account.AccountID || messages[1].ReplaySourceModel != "deep" {
		t.Fatalf("imported reply names the wrong account or model: %+v", messages[1])
	}
	if outcome := messages[2].ToolOutcome; outcome == nil || outcome.State == "" || messages[2].ToolError {
		t.Fatalf("tool result outcome: %+v", messages[2])
	}

	// The Crude session adopts the agent session.
	last := messages[len(messages)-1].InternalID
	if err := run.harness.Adopt("session-1", account, fakePastSession, run.workDir, last); err != nil {
		t.Fatal(err)
	}
	next := run.turn(ctx, messages, "and now fix it", "")
	if reason := next.doneReason(); reason != "completed" {
		t.Fatalf("done reason %q, events %+v", reason, next.events)
	}
	if !strings.Contains(next.text(), "Reply to and now fix it.") {
		t.Fatalf("turn text %q", next.text())
	}
	var prompts []fakeLogEntry
	news := 0
	for _, entry := range readFakeLog(t, run.logPath) {
		switch entry.Method {
		case "prompt":
			prompts = append(prompts, entry)
		case "new":
			news++
		}
	}
	if news != 0 || len(prompts) != 1 || prompts[0].Session != fakePastSession {
		t.Fatalf("want one prompt in the adopted session and no new session, log %+v", readFakeLog(t, run.logPath))
	}
	if strings.Contains(prompts[0].Text, "login bug") {
		t.Fatalf("the prompt sent history that the agent already holds: %q", prompts[0].Text)
	}
	address := mustAddress(t, account)
	if _, ok := run.harness.Bindings.Get("session-1", "", address); ok {
		t.Fatal("the adopted binding outlived the first turn")
	}
	if binding, ok := run.harness.Bindings.Get("session-1", "root", address); !ok || binding.Session != fakePastSession {
		t.Fatalf("main agent binding %+v ok=%v", binding, ok)
	}
	// The list names the Crude session that holds the agent session.
	sessions, err = run.harness.Sessions(ctx, account, run.workDir)
	if err != nil {
		t.Fatal(err)
	}
	if sessions[0].CrudeSession != "session-1" || sessions[1].CrudeSession != "" {
		t.Fatalf("sessions %+v: want past session held by session-1", sessions)
	}
}

// An agent that cannot list or load sessions says so.
func TestImportNeedsAnAccountOfAnAgent(t *testing.T) {
	h := New(t.TempDir())
	t.Cleanup(h.Close)
	model := &provider.Provider{Name: "Model", StandardName: "openai", BaseURL: "https://example.invalid"}
	if _, err := h.Sessions(t.Context(), model, t.TempDir()); err == nil {
		t.Fatal("a model account listed agent sessions")
	}
	if _, err := h.History(t.Context(), model, "", "x", t.TempDir()); err == nil {
		t.Fatal("a model account loaded an agent session")
	}
}
