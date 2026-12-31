package harness

import (
	"bytes"
	"context"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"crude/agent/provider"
	"crude/agent/sessionimport"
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

	record, err := run.harness.History(ctx, account, fakePastSession, run.workDir)
	if err != nil {
		t.Fatal(err)
	}
	if record.Title != "Find the login bug" {
		t.Fatalf("lost session/list title: %q", record.Title)
	}
	var shape []string
	for _, message := range record.Messages {
		part := string(message.Role)
		for _, p := range message.Parts {
			part += ":" + string(p.Kind)
			switch p.Kind {
			case sessionimport.PartToolCall, sessionimport.PartToolResult:
				part += "=" + p.ToolName + "/" + p.Text
			case sessionimport.PartPlan:
				part += "=" + p.Plan[0].Step
			default:
				part += "=" + p.Text
			}
		}
		shape = append(shape, part)
	}
	want := []string{
		"user:text=Find the login bug",
		"assistant:thinking=Read the handler.:tool_call=read/",
		"tool:tool_result=read/func login() {}",
		"assistant:text=The bug is in login.go.:plan=Fix it",
		"user:text=Thanks",
		"assistant:text=You are welcome.",
	}
	if strings.Join(shape, "|") != strings.Join(want, "|") {
		t.Fatalf("imported transcript\n got %q\nwant %q", shape, want)
	}
	if record.Source != mustAddress(t, account) || record.SourceName != "Fake agent" || record.ID != fakePastSession || record.Workspace != run.workDir {
		t.Fatalf("record source %q %q %q %q", record.Source, record.SourceName, record.ID, record.Workspace)
	}
	for _, message := range record.Messages {
		if !message.Time.IsZero() || message.Model != "" || message.Usage != nil {
			t.Fatalf("ACP gives no time, model or usage; the record invented one: %+v", message)
		}
	}
	messages := []provider.ChatMessage{
		{Role: "user", Content: provider.TextContent("Find the login bug"), InternalID: "imported-1", Origin: "human"},
		{Role: "assistant", Content: provider.TextContent("You are welcome."), InternalID: "imported-last"},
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
	if _, err := h.History(t.Context(), model, "x", t.TempDir()); err == nil {
		t.Fatal("a model account loaded an agent session")
	}
}

// The replay keeps what an earlier import lost: the boundary and id of each
// message, an image with its bytes, a tool result of 65,536 bytes whole, the
// raw output beside the text that the agent shows, and the plan.
func TestAReplayedSessionKeepsEverythingTheAgentSent(t *testing.T) {
	run := newFakeRun(t, "")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	record, err := run.harness.History(ctx, run.agent.Provider, fakeReviewSession, run.workDir)
	if err != nil {
		t.Fatal(err)
	}
	m := record.Messages
	if len(m) != 5 {
		t.Fatalf("got %d messages, want 2 user, assistant, tool, assistant: %+v", len(m), m)
	}
	if m[0].Role != "user" || m[0].ID != "u1" || m[0].Text() != "First." || len(m[0].Parts) != 1 {
		t.Fatalf("first user message %+v", m[0])
	}
	if m[1].Role != "user" || m[1].ID != "u2" || m[1].Text() != "Second." || len(m[1].Parts) != 2 {
		t.Fatalf("second user message %+v", m[1])
	}
	image := m[1].Parts[1]
	png, _ := base64.StdEncoding.DecodeString(fakePNG)
	if image.Kind != sessionimport.PartImage || image.MimeType != "image/png" || !bytes.Equal(image.Data, png) {
		t.Fatalf("image %+v", image)
	}
	if m[2].Role != "assistant" || m[2].ID != "a1" || m[2].Text() != "Reading it." || m[2].Parts[1].Kind != sessionimport.PartToolCall || string(m[2].Parts[1].Input) != `{"command":"cat big.txt"}` {
		t.Fatalf("assistant message %+v", m[2])
	}
	result := m[3].Parts[0]
	if m[3].Role != "tool" || result.ToolID != "big-1" || result.Text != fakeBigOutput || result.Shown != "Printed big.txt" {
		t.Fatalf("tool result: %d bytes, ends %q, shown %q", len(result.Text), result.Text[max(0, len(result.Text)-10):], result.Shown)
	}
	evidence := string(bytes.Join(func() [][]byte {
		var out [][]byte
		for _, r := range m[3].Raw {
			out = append(out, r)
		}
		return out
	}(), nil))
	if !strings.Contains(evidence, `"metadata":{"exit":0,"truncated":false}`) || !strings.Contains(evidence, "THEEND") {
		t.Fatalf("raw output metadata is missing from the evidence")
	}
	if m[4].ID != "a2" || m[4].Text() != "Done." || m[4].Parts[1].Kind != sessionimport.PartPlan || m[4].Parts[1].Plan[0].Status != "completed" {
		t.Fatalf("last assistant message %+v", m[4])
	}
}

// An agent that asks for a sign-in that it does itself is signed in once,
// and the turn goes on. An agent that only offers a sign-in in a terminal
// gets the person the command to run.
func TestAnAgentThatAsksForASignIn(t *testing.T) {
	for _, mode := range []string{"agent", "terminal"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv(fakeAuthEnv, mode)
			run := newFakeRun(t, "")
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			result := run.turn(ctx, nil, "hello", "")
			var methods []string
			for _, entry := range readFakeLog(t, run.logPath) {
				methods = append(methods, entry.Method)
			}
			switch mode {
			case "agent":
				if reason := result.doneReason(); reason != "completed" {
					t.Fatalf("done reason %q, events %+v", reason, result.events)
				}
				if got := strings.Join(methods, ","); got != "initialize,new-refused,authenticate,new,setup,config,prompt" {
					t.Fatalf("agent log %s", got)
				}
			case "terminal":
				if result.doneReason() == "completed" {
					t.Fatal("a turn ran without a sign-in")
				}
				if !strings.Contains(result.errorText(), "login") || !strings.Contains(result.errorText(), "sign in") {
					t.Fatalf("the error does not give the sign-in command: %q", result.errorText())
				}
			}
		})
	}
}
