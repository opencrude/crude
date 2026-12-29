package sessiondb

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"crude/agent/provider"
	"crude/types/recovery"
)

// An agent reads its own exact earlier calls and results after a checkpoint
// replaced them in context: newest first, any case, around the match, in
// pages, and without reasoning or another agent's messages.
func TestTranscriptReadsExactEarlierWorkNewestFirst(t *testing.T) {
	db, err := OpenAndMigrate(filepath.Join(t.TempDir(), "session.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := CreateSessionRow(db, "session-1"); err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	add := func(agent string, m provider.ChatMessage) {
		t.Helper()
		if err := appendPersistedMessageTx(tx, "session-1", persistedMessage{Message: m, Turn: 1, CreatedAt: time.Now().UnixNano(), AgentID: agent}); err != nil {
			t.Fatal(err)
		}
	}
	call := provider.ChatMessage{Role: "assistant", Content: provider.TextContent("Running the hub tests."), ReasoningContent: "PRIVATE_REASONING",
		ToolCalls: []provider.ToolCall{{ID: "c1", Type: "function", Function: provider.FunctionCall{Name: "execute_command", Arguments: `{"command":"go test ./tui/... -run Hub"}`}}}}
	long := strings.Repeat("ok  \tcrude/tui/other\n", 400) + "--- FAIL: TestHubTabs (0.02s)\n    hub_test.go:41: tab order = [b a]\n" + strings.Repeat("ok  \tcrude/tui/more\n", 400)
	add("orch-1", provider.NewTextMessage("user", "Redesign the workspace hub."))
	add("orch-1", call)
	add("orch-1", provider.ChatMessage{Role: "tool", ToolCallID: "c1", Content: provider.TextContent(long)})
	add("other-agent", provider.ChatMessage{Role: "tool", ToolCallID: "x", Content: provider.TextContent("--- FAIL: TestHubTabs from another agent")})
	for i := range 10 {
		add("session-1", provider.NewTextMessage("assistant", "hubtabs note "+string(rune('a'+i))))
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	entries, next, err := InspectTranscript(t.Context(), db, "orch-1", "session-1", TranscriptQuery{Query: "testhubtabs", Limit: 4, MaxBytes: 256})
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || next != 0 || entries[0].Role != "tool" || entries[0].ToolCallID != "c1" {
		t.Fatalf("entries=%+v next=%d", entries, next)
	}
	found := entries[0]
	if !strings.Contains(found.Text, "--- FAIL: TestHubTabs") || !strings.Contains(found.Text, "tab order = [b a]") || found.TextOffset == 0 || found.NextTextOffset == nil {
		t.Fatalf("the match is not shown with its context: %+v", found)
	}
	exact, _, err := InspectTranscript(t.Context(), db, "orch-1", "session-1", TranscriptQuery{MessageID: found.ID, Offset: *found.NextTextOffset, Limit: 1, MaxBytes: 64})
	if err != nil || len(exact) != 1 || exact[0].TextOffset != *found.NextTextOffset || exact[0].Text != long[*found.NextTextOffset:*found.NextTextOffset+64] {
		t.Fatalf("exact continuation = %+v %v", exact, err)
	}

	calls, _, err := InspectTranscript(t.Context(), db, "orch-1", "session-1", TranscriptQuery{Query: "-run hub", Limit: 4, MaxBytes: 512})
	if err != nil || len(calls) != 1 || !strings.Contains(calls[0].Text, `tool_call name="execute_command"`) || strings.Contains(calls[0].Text, "PRIVATE_REASONING") {
		t.Fatalf("tool call entries = %+v %v", calls, err)
	}

	page, older, err := InspectTranscript(t.Context(), db, "orch-1", "session-1", TranscriptQuery{Query: "hubtabs note", Limit: 4, MaxBytes: 64})
	if err != nil || len(page) != 4 || older == 0 || page[0].Text != "hubtabs note j" {
		t.Fatalf("newest page = %+v older=%d %v", page, older, err)
	}
	rest, end, err := InspectTranscript(t.Context(), db, "orch-1", "session-1", TranscriptQuery{Query: "hubtabs note", Before: older, Limit: 8, MaxBytes: 64})
	if err != nil || len(rest) != 6 || end != 0 || rest[len(rest)-1].Text != "hubtabs note a" {
		t.Fatalf("older page = %+v end=%d %v", rest, end, err)
	}
	if _, _, err := InspectTranscript(t.Context(), db, "orch-1", "session-1", TranscriptQuery{MessageID: 9999, Limit: 1, MaxBytes: 64}); err == nil {
		t.Fatal("a message outside the transcript was read")
	}
}

// A run of many hours replaces its messages in context again and again, and the
// messages table gets them only at its end. The agent finds them before that.
func TestTranscriptHasTheRunThatHasNotEnded(t *testing.T) {
	db, err := OpenAndMigrate(filepath.Join(t.TempDir(), "session.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := CreateSessionRow(db, "session-1"); err != nil {
		t.Fatal(err)
	}
	message := func(id, role, text string, calls ...provider.ToolCall) provider.ChatMessage {
		m := provider.NewTextMessage(role, text)
		m.InternalID, m.ToolCalls = id, calls
		return m
	}
	ask := message("ask-1", "user", "Prepare the copy.")
	done := message("done-1", "assistant", "The copy is ready.")
	again := message("ask-2", "user", "Prepare the next copy.")
	call := message("call-2", "assistant", "", provider.ToolCall{ID: "c2", Type: "function", Function: provider.FunctionCall{Name: "async_execute_command", Arguments: `{"command":"cp -r a b","handle":"prep12"}`}})
	call.ReasoningContent = "PRIVATE_REASONING about prep12"
	archive := []provider.ChatMessage{ask, done, again, call}
	for i := range 5 {
		archive = append(archive, message("step-"+string(rune('a'+i)), "assistant", "copy step "+string(rune('a'+i))))
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for _, stored := range []persistedMessage{{Message: ask, Turn: 1}, {Message: done, Turn: 1}, {Message: again, Turn: 2}} {
		stored.CreatedAt, stored.AgentID = time.Now().UnixNano(), "orch-1"
		if err := appendPersistedMessageTx(tx, "session-1", stored); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	run := RecoveryCheckpoint{Status: recovery.Status{ID: "incident", AgentID: "orch-1", Generation: 2, State: recovery.Recovering}, PendingInput: provider.PlainInput("continue"), InputAdmitted: true, Archive: archive}
	if err := SaveRecoveryCheckpoint(db, "session-1", run); err != nil {
		t.Fatal(err)
	}
	read := func(q TranscriptQuery) ([]TranscriptEntry, int64) {
		t.Helper()
		q.MaxBytes = 256
		entries, next, err := InspectTranscript(t.Context(), db, "orch-1", "session-1", q)
		if err != nil {
			t.Fatal(err)
		}
		return entries, next
	}

	found, next := read(TranscriptQuery{Query: `"handle":"prep12"`, Limit: 4})
	if len(found) != 1 || next != 0 || found[0].Turn != 2 || !strings.Contains(found[0].Text, `"handle":"prep12"`) || strings.Contains(found[0].Text, "PRIVATE_REASONING") {
		t.Fatalf("the call of the open run = %+v next=%d", found, next)
	}
	if exact, _ := read(TranscriptQuery{MessageID: found[0].ID, Limit: 1}); len(exact) != 1 || !strings.HasPrefix(exact[0].Text, `tool_call name="async_execute_command"`) {
		t.Fatalf("the exact message = %+v", exact)
	}
	var texts []string
	for before := int64(0); ; {
		entries, older := read(TranscriptQuery{Query: "copy", Before: before, Limit: 2})
		for _, e := range entries {
			texts = append(texts, e.Text)
		}
		if older == 0 {
			break
		}
		before = older
	}
	if want := "copy step e|copy step d|copy step c|copy step b|copy step a|Prepare the next copy.|The copy is ready.|Prepare the copy."; strings.Join(texts, "|") != want {
		t.Errorf("all pages = %q, want %q", strings.Join(texts, "|"), want)
	}
	if other, _, err := InspectTranscript(t.Context(), db, "orch-2", "orch-2", TranscriptQuery{Query: "copy", Limit: 4, MaxBytes: 64}); err != nil || len(other) != 0 {
		t.Errorf("another agent reads %+v %v", other, err)
	}
}
