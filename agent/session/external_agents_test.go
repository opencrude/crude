package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"crude/agent/harness"
	"crude/agent/provider"
	"crude/agent/turnloop"
	"crude/internal/providersim"
)

// importedConversation is an agent session as a recording turn makes it.
func importedConversation(account *provider.Provider) []provider.ChatMessage {
	first := provider.NewTextMessage("user", "remember the word fern")
	first.Origin = provider.OriginHuman
	first.InternalID = "imported-user-1"
	turn := turnloop.NewRecordingTurn(&turnloop.Agent{Provider: account, Model: "agent-model"})
	turn.Thinking("Look first.")
	turn.Tool("read-1", turnloop.ExternalToolCall{Kind: "read", Title: "Read notes.txt", Paths: []string{"/notes.txt"}})
	turn.FinishTool("read-1", turnloop.ExternalToolResult{Content: "fern"})
	turn.Text("I will remember fern.")
	reply := turn.Close()
	second := provider.NewTextMessage("user", "thanks")
	second.Origin = provider.OriginHuman
	second.InternalID = "imported-user-2"
	end := turnloop.NewRecordingTurn(nil)
	end.Text("You are welcome.")
	messages := append([]provider.ChatMessage{first}, reply...)
	messages = append(messages, second)
	return append(messages, end.Close()...)
}

// An imported conversation is the saved transcript of a new session: it
// reopens with its rows and turns, and the next request carries it.
func TestImportedConversationIsTheSessionTranscript(t *testing.T) {
	requests := make(chan string, 4)
	server := providersim.New(t)
	server.Respond(func(req providersim.Request) providersim.Turn {
		requests <- string(req.Raw)
		return providersim.Text("fern it is")
	})
	home, dir := t.TempDir(), t.TempDir()
	cfg := mediaAttributionConfig(server.BaseURL(providersim.Chat), "import-model", "openai")
	created, err := NewWithSessionDir("", cfg, home, dir)
	if err != nil {
		t.Fatal(err)
	}
	account := &provider.Provider{ID: "agent", AccountID: "agent-account"}
	messages := importedConversation(account)
	if err := created.appendImported(messages, account, "agent-model"); err != nil {
		t.Fatal(err)
	}
	if err := created.appendImported(messages, account, "agent-model"); err == nil {
		t.Fatal("a session with messages took a second import")
	}
	id := created.SessionID()
	created.Close()
	if created.Pruned() {
		t.Fatal("the imported session was removed as empty")
	}

	resumed, err := ResumeSessionWithDir(filepath.Join(dir, id+".db"), cfg, home, dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(resumed.Close)
	rows := resumed.MessagesWithMeta()
	if len(rows) != len(messages) {
		t.Fatalf("reopened %d rows, want %d", len(rows), len(messages))
	}
	var roles []string
	for _, row := range rows {
		role := row.Meta.DisplayRole
		if len(row.Meta.Snapshots) > 0 {
			role = row.Meta.Snapshots[len(row.Meta.Snapshots)-1].Role
		}
		roles = append(roles, role)
	}
	if got := strings.Join(roles, ","); got != "user,thinking,tool,assistant,user,assistant" {
		t.Fatalf("reopened roles %s", got)
	}
	if rows[0].Turn != 1 || rows[3].Turn != 1 || rows[4].Turn != 2 || rows[5].Turn != 2 {
		t.Fatalf("turns %d %d %d %d", rows[0].Turn, rows[3].Turn, rows[4].Turn, rows[5].Turn)
	}
	tool := rows[2].Meta.Snapshots[0]
	if tool.ToolName != "acp_read" || tool.ToolStatus != "success" || tool.Content != "fern" {
		t.Fatalf("tool row %+v", tool)
	}
	if rows[1].Meta.AccountID != "agent-account" || rows[1].Meta.ModelID != "agent-model" {
		t.Fatalf("reply attribution %+v", rows[1].Meta)
	}

	resumed.SetWorkDir(t.TempDir())
	sender := newMockEventSender()
	o, err := resumed.NewOrchestrator(sender)
	if err != nil {
		t.Fatal(err)
	}
	if !o.SubmitInput(provider.PlainInput("which word?")) {
		t.Fatal("submit rejected")
	}
	body := <-requests
	waitTurnDone(t, sender, o.ID)
	for _, want := range []string{"remember the word fern", "I will remember fern.", "You are welcome.", "which word?"} {
		if !strings.Contains(body, want) {
			t.Fatalf("the request lost %q from the imported conversation: %s", want, body)
		}
	}
}

// Import needs an account of an agent program.
func TestImportAgentSessionNeedsAnAgentAccount(t *testing.T) {
	cfg := mediaAttributionConfig("http://127.0.0.1:1/v1", "import-model", "openai")
	if _, err := ImportAgentSession(t.Context(), cfg, t.TempDir(), t.TempDir(), t.TempDir(), "past-1"); err == nil {
		t.Fatal("a model account imported an agent session")
	}
}

// One agent session is imported one time. The link goes away with the Crude
// session that held it, so the agent session can be imported again.
func TestAgentSessionIsHeldByOneCrudeSession(t *testing.T) {
	agents := harness.New(t.TempDir())
	account := &provider.Provider{ID: "agent", StandardName: provider.AgentProtocolID, BaseURL: "acp:codex-acp"}
	dir := t.TempDir()
	if got := heldBy(agents, account, dir, "past-1"); got != "" {
		t.Fatalf("a new agent session is held by %q", got)
	}
	if err := agents.Adopt("crude-1", account, "past-1", t.TempDir(), "m1"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "crude-1.db"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := heldBy(agents, account, dir, "past-1"); got != "crude-1" {
		t.Fatalf("held by %q, want crude-1", got)
	}
	if got := heldBy(agents, account, dir, "past-2"); got != "" {
		t.Fatalf("another agent session is held by %q", got)
	}
	if err := os.Remove(filepath.Join(dir, "crude-1.db")); err != nil {
		t.Fatal(err)
	}
	if got := heldBy(agents, account, dir, "past-1"); got != "" {
		t.Fatalf("a removed Crude session still holds the agent session: %q", got)
	}
	if _, ok := agents.Bindings.FindSession("acp:codex-acp", "past-1"); ok {
		t.Fatal("the link to the removed Crude session was kept")
	}
}
