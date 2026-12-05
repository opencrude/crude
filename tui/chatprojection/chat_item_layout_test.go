package chatprojection

import (
	"slices"
	"strings"
	"testing"
	"time"

	"crude/tui/cell"
	"crude/tui/theme"
	"crude/types/conversation"
)

// leadingBlanks counts blank rows at the top of a message's lines.
func leadingBlanks(lines []string) int {
	c := 0
	for _, l := range lines {
		if strings.TrimSpace(l) == "" {
			c++
		} else {
			break
		}
	}
	return c
}

// trailingBlanks counts blank rows at the end of a message's lines.
func trailingBlanks(lines []string) int {
	c := 0
	for _, line := range slices.Backward(lines) {
		if strings.TrimSpace(line) == "" {
			c++
		} else {
			break
		}
	}
	return c
}

// itemGap measures the blank rows separating rows[a] and rows[b] (a before b,
// adjacent). It sums the trailing blanks of the first item and the leading
// blanks of the second.
func itemGap(rows []MessageRow, a, b int) int {
	return trailingBlanks(rows[a].Lines) + leadingBlanks(rows[b].Lines)
}

func exportForLayout(t *testing.T, msgs []conversation.ChatMessage) []MessageRow {
	t.Helper()
	r := NewRenderer(theme.DefaultDark())
	r.SetSize(120, 40)
	r.SetChatAreaBounds(0, 30)
	r.SetChatAreaBounds(0, 30)
	r.SetUsername("u")
	for _, m := range msgs {
		r.AppendMessage(m)
	}
	rows, _, _ := r.ExportMessageRows(120)
	return rows
}

// TestChatItemSpacingUniform asserts exactly one blank row separates adjacent
// chat items regardless of role/header-suppression, matching the IDE contract
// the user described: one and only one space between elements.
func TestChatItemSpacingUniform(t *testing.T) {
	msgs := []conversation.ChatMessage{
		{InternalID: "a1", Role: conversation.RoleAssistant, Content: "first reply"},
		{InternalID: "t1", Role: conversation.RoleTool, ToolName: "remember", ToolStatus: "success", ToolArgs: "title= X", Content: `{"title":"X"}`},
		{InternalID: "a2", Role: conversation.RoleAssistant, Content: "second reply"},
		{InternalID: "t2", Role: conversation.RoleTool, ToolName: "read_file", ToolStatus: "success", ToolArgs: "main.go", Content: "L1\nL2\nL3"},
		{InternalID: "th1", Role: conversation.RoleThinking, Content: "thinking text here"},
		{InternalID: "a3", Role: conversation.RoleAssistant, Content: "third reply"},
		{InternalID: "u1", Role: conversation.RoleUser, Content: "next question"},
	}
	rows := exportForLayout(t, msgs)
	for i := 0; i+1 < len(rows); i++ {
		if gap := itemGap(rows, i, i+1); gap != 1 {
			t.Fatalf("gap between item %d (%s) and %d (%s) = %d, want exactly 1",
				i, rows[i].ID, i+1, rows[i+1].ID, gap)
		}
	}
}

func TestExpandedThoughtToUserKeepsExactlyOneSpacer(t *testing.T) {
	r := NewRenderer(theme.DefaultDark())
	r.SetSize(100, 30)
	r.SetChatAreaBounds(0, 20)
	r.AppendMessage(conversation.ChatMessage{
		InternalID: "thought", Role: conversation.RoleThinking, Content: "first\nsecond",
		ThinkingDuration: 2 * time.Second,
	})
	r.AppendMessage(conversation.ChatMessage{InternalID: "user", Role: conversation.RoleUser, Content: "next", Time: time.Now()})
	r.ToggleDisclosure("thought")
	rows, _, _ := r.ExportMessageRows(100)
	if len(rows) != 2 {
		t.Fatalf("rows = %+v", rows)
	}
	if got := itemGap(rows, 0, 1); got != 1 {
		t.Fatalf("expanded thought -> user gap = %d, rows=%#v / %#v", got, rows[0].Lines, rows[1].Lines)
	}
}

// hasStrike reports whether any span carries the strikethrough attribute.
func hasStrike(pl PaintLine) bool {
	for _, sp := range pl.Spans {
		if sp.Attr&cell.AttrStrikethrough != 0 {
			return true
		}
	}
	return false
}

func TestCancelledAssistantRemainsReadable(t *testing.T) {
	rows := exportForLayout(t, []conversation.ChatMessage{
		{InternalID: "a1", Role: conversation.RoleAssistant, Content: "I will now edit the file",
			Incomplete: true, IncompleteReason: "operation cancelled by user"},
	})
	bodyFound := false
	for _, line := range rows[0].Native {
		if strings.Contains(line.PlainText(), "edit the file") {
			if hasStrike(line) {
				t.Fatalf("cancelled assistant body crossed out: %q", line.PlainText())
			}
			bodyFound = true
		}
	}
	if !bodyFound {
		t.Fatalf("assistant body line not rendered: %#v", rows[0].Lines)
	}
	// The "(operation cancelled by user)" inline suffix must be gone.
	for _, l := range rows[0].Lines {
		if strings.Contains(l, "operation cancelled") {
			t.Fatalf("inline reason should be removed, got %q", l)
		}
	}
}

func TestInterruptedThinkingOffersDisclosureWithoutInlineBody(t *testing.T) {
	rows := exportForLayout(t, []conversation.ChatMessage{
		{InternalID: "th1", Role: conversation.RoleThinking, Content: "I should edit the file now", ThinkingInterrupted: true},
	})
	text := strings.Join(rows[0].Lines, "\n")
	if len(rows) != 1 || !strings.Contains(text, "Thought interrupted") || strings.Contains(text, "edit the file now") {
		t.Fatalf("interrupted thinking did not collapse to a disclosure: %q", text)
	}
}

func TestCancelledToolCallHasStoppedLabelWithoutStrike(t *testing.T) {
	r := NewRenderer(theme.DefaultDark())
	r.SetSize(120, 40)
	r.SetChatAreaBounds(0, 30)
	r.UpdateToolStreaming("tid-1", "", "write_file", map[string]any{"target": "main.go"})
	r.UpdateToolCall("tid-1", "", "write_file", "main.go")
	r.MarkStreamingToolsCancelled()
	rows, _, _ := r.ExportMessageRows(120)
	if len(rows) == 0 {
		t.Fatal("no rows")
	}
	for _, line := range rows[0].Native {
		if strings.Contains(line.PlainText(), "Stopped write file") {
			if hasStrike(line) {
				t.Fatalf("cancelled tool title crossed out: %q", line.PlainText())
			}
			return
		}
	}
	t.Fatalf("tool title not found: %#v", rows[0].Lines)
}

// TestSearchHistoryRealBackendShape covers the memory history projection with
// the real backend JSON shape (tools/files/key_files are space-joined strings,
// not JSON arrays). A strict []string field unmarshal used to fail on this and
// fall back to dumping the raw JSON blob into chat.
func TestSearchHistoryRealBackendShape(t *testing.T) {
	content := `{"turns":[{"session_id":"s1","turn":3,"when":"3m","user":"fix the stale deny","assistant":"drained the channel","tools":"edit_file execute_command","files":"agent/tool_exec.go"}],"sessions":[{"key_files":"a.go b.go","outcome":"completed","session_id":"s2","summary":"did stuff","title":"Work done","when":"1m ago"}]}`
	r := newActivityRenderer()
	r.AppendMessage(conversation.ChatMessage{InternalID: "t1", Role: conversation.RoleTool, ToolName: "search_history", ToolStatus: "success", Content: content})
	r.ToggleDisclosure("t1")
	rows, _, _ := r.ExportMessageRows(120)
	joined := strings.Join(rows[0].Lines, "\n")
	if strings.Contains(joined, `"turns"`) || strings.Contains(joined, `{"`) {
		t.Fatalf("search_history fell back to raw JSON:\n%s", joined)
	}
	if !strings.Contains(joined, "Work done") {
		t.Fatalf("missing session title in projection:\n%s", joined)
	}
	if !strings.Contains(joined, "fix the stale deny") {
		t.Fatalf("missing turn user text:\n%s", joined)
	}
}

// Command output is literal audit evidence, not a second search-result parser.
func TestCommandResultKeepsExactPathPrefixes(t *testing.T) {
	var sb strings.Builder
	for i := range 5 {
		sb.WriteString("/home/u/projects/crude/tui/ui/panel_")
		sb.WriteString(string(rune('0' + i)))
		sb.WriteString(".go:28")
		sb.WriteString(string(rune('0' + i)))
		sb.WriteString(":applyRuleBleed(args)\n")
	}
	r := NewRenderer(theme.DefaultDark())
	r.SetSize(120, 40)
	r.SetChatAreaBounds(0, 30)
	r.AppendMessage(conversation.ChatMessage{InternalID: "t1", Role: conversation.RoleTool, ToolName: "execute_command", ToolStatus: "success", ToolArgs: "grep applyRuleBleed", Content: sb.String()})
	r.ToggleDisclosure("t1")
	rows, _, _ := r.ExportMessageRows(120)
	if !strings.Contains(strings.Join(rows[0].Lines, "\n"), "/home/u/projects/crude/tui/ui/panel_0.go") {
		t.Fatal("command disclosure lost its exact path")
	}
}

// TestCommandResultPathPrefixOnlyWhenShared ensures scattered output is never
// mangled by the prefix stripper.
func TestCommandResultPathPrefixOnlyWhenShared(t *testing.T) {
	content := "/home/a/file.go:1:x\n/usr/local/other.go:2:y\nplain text"
	r := NewRenderer(theme.DefaultDark())
	r.SetSize(120, 40)
	r.SetChatAreaBounds(0, 30)
	r.AppendMessage(conversation.ChatMessage{InternalID: "t1", Role: conversation.RoleTool, ToolName: "execute_command", ToolStatus: "success", Content: content})
	_, _, _ = r.ExportMessageRows(120)
	r.ToggleDisclosure("t1")
	rows, _, _ := r.ExportMessageRows(120)
	joined := strings.Join(rows[0].Lines, "\n")
	if !strings.Contains(joined, "/home/a/file.go:1:x") {
		t.Fatalf("scattered prefixes were stripped:\n%s", joined)
	}
}

// TestErrorProjectionAligned asserts error message continuations hang under the
// message body (not flushed to the margin) and stay within the render width.
func TestErrorProjectionAligned(t *testing.T) {
	r := newActivityRenderer()
	r.AppendMessage(conversation.ChatMessage{InternalID: "e1", Role: conversation.RoleError, Content: "Error: patch failed: op[0]: search text not found (tried exact match, whitespace-normalised match, and substring match) at tui/screens/question/question_test.go\nRetained error evidence from the operation."})
	r.ToggleDisclosure("e1")
	rows, _, _ := r.ExportMessageRows(120)
	lines := rows[0].Lines
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "Retained error evidence") {
		t.Fatalf("error continuation missing:\n%s", joined)
	}
	// The diagnostic hangs under the error edge, inside the transcript gutter.
	foundCont := false
	for _, l := range lines[1:] {
		if strings.HasPrefix(l, "│ ▎ ") {
			foundCont = true
		}
	}
	if !foundCont {
		t.Fatalf("continuation lines should hang under the error edge:\n%s", joined)
	}
}
