package chatprojection

import (
	"fmt"
	"strings"
	"testing"

	"crude/types/conversation"
	"crude/types/toolresult"
)

func failureTestCall(id, tool string, state toolresult.State) conversation.ChatMessage {
	msg := conversation.ChatMessage{InternalID: id, Role: conversation.RoleTool, ToolName: tool, ToolArgs: id + ".go", ToolCommand: "check " + id,
		Content: "output of " + id, ToolRoundID: id, ToolOutcome: toolresult.Outcome{State: state}}
	msg.ToolStatus = msg.ToolOutcome.Status(false)
	if state == toolresult.Failed {
		msg.Content = "Error: " + id + " did not work"
	}
	return msg
}

func paintedActivity(t *testing.T, r *Renderer) []string {
	t.Helper()
	rows, _, _ := r.ExportMessageRows(120)
	text := make([]string, len(rows))
	for i, row := range rows {
		text[i] = strings.Join(row.Lines, "\n")
	}
	return text
}

// An agent that tries, fails and corrects itself is ordinary work. Its failure
// is visible while it is the latest thing. When the work goes on, it joins the
// group in quiet text, live and after reopening, and it is still there on
// expansion.
func TestFailuresJoinTheWorkWhenTheAgentGoesOn(t *testing.T) {
	for _, tool := range []string{"execute_command", "read_file", "edit_file", "apply_patch", "mcp__desktop__Click"} {
		t.Run(tool, func(t *testing.T) {
			messages := []conversation.ChatMessage{failureTestCall("before", "execute_command", toolresult.Succeeded), failureTestCall("wrong", tool, toolresult.Failed)}
			live := newActivityRenderer()
			live.SyncMessages(messages, 1, 0)
			if text := paintedActivity(t, live); len(text) != 1 || !strings.Contains(text[0], "×") || !strings.Contains(text[0], "1 failed") {
				t.Fatalf("the latest failure does not show:\n%s", strings.Join(text, "\n"))
			}
			for i := range 8 {
				messages = append(messages, failureTestCall(fmt.Sprintf("after%d", i), "execute_command", toolresult.Succeeded))
				live.SyncMessages(messages, uint64(i+2), 0)
			}
			cold := newActivityRenderer()
			cold.SyncMessages(messages, 1, 0)
			for name, r := range map[string]*Renderer{"live": live, "reopened": cold} {
				text := paintedActivity(t, r)
				if len(text) != 1 || strings.Contains(text[0], "×") || !strings.Contains(text[0], "1 failed") {
					t.Fatalf("%s: the old failure still stands out:\n%s", name, strings.Join(text, "\n"))
				}
				r.ToggleDisclosure("activity:before")
				if text := paintedActivity(t, r); !strings.Contains(text[0], "×") {
					t.Fatalf("%s: the group lost its failure:\n%s", name, text[0])
				}
			}
		})
	}
}

// A failure between two texts of the agent has no group to join. It folds too.
func TestASingleFailureFoldsAfterItWasCorrected(t *testing.T) {
	r := newActivityRenderer()
	messages := []conversation.ChatMessage{
		{InternalID: "t1", Role: conversation.RoleAssistant, Content: "I check it."},
		failureTestCall("wrong", "execute_command", toolresult.Failed),
		{InternalID: "t2", Role: conversation.RoleAssistant, Content: "I use another way."},
	}
	r.SyncMessages(messages, 1, 0)
	if text := paintedActivity(t, r); len(text) != 3 || !strings.Contains(text[1], "×") {
		t.Fatalf("the latest failure does not show: %q", text)
	}
	for i := range 6 {
		messages = append(messages, failureTestCall(fmt.Sprintf("after%d", i), "execute_command", toolresult.Succeeded))
	}
	r.SyncMessages(messages, 2, 0)
	text := paintedActivity(t, r)
	if len(text) != 4 || strings.Contains(text[1], "×") || !strings.Contains(text[1], "Ran 1 command · failed") || strings.Contains(text[1], "hidden") {
		t.Fatalf("the old failure still stands out: %q", text)
	}
	r.ToggleDisclosure("activity:wrong")
	if text := paintedActivity(t, r); !strings.Contains(text[1], "×") {
		t.Fatalf("the failure cannot be opened: %q", text[1])
	}
}

// What a person must decide or check never folds.
func TestDecisionsAndUnknownEffectsNeverFold(t *testing.T) {
	denied := failureTestCall("stays", "execute_command", toolresult.Denied)
	unknown := failureTestCall("stays", "execute_command", toolresult.Uncertain)
	asked := failureTestCall("stays", "execute_command", toolresult.Failed)
	asked.PermTag = "allowed"
	unfinished := failureTestCall("stays", "execute_command", toolresult.Failed)
	unfinished.Incomplete = true
	partial := failureTestCall("stays", "apply_patch", toolresult.Failed)
	partial.Content = "Error: no match\nEarlier operations committed:\nM a.go\n\n```diff\n-a\n+b\n```\n"
	other := failureTestCall("stays", "delete_file", toolresult.Failed)
	for i, msg := range []conversation.ChatMessage{denied, unknown, asked, unfinished, partial, other} {
		messages := []conversation.ChatMessage{failureTestCall("before", "read_file", toolresult.Succeeded), msg}
		for i := range 8 {
			messages = append(messages, failureTestCall(fmt.Sprintf("after%d", i), "read_file", toolresult.Succeeded))
		}
		r := newActivityRenderer()
		r.SyncMessages(messages, 1, 0)
		if rows, _, _ := r.ExportMessageRows(120); len(rows) != 3 || rows[1].ID != "stays" {
			t.Fatalf("case %d folded away: %d rows", i, len(rows))
		}
	}
}

func TestPersonDeniedToolIsOneLineWithoutDisclosure(t *testing.T) {
	msg := failureTestCall("notes", "delete_file", toolresult.Denied)
	msg.ToolCommand = ""
	msg.PermTag = "denied"
	msg.Content = "The person refused this action.\nDo not repeat it."
	r := newActivityRenderer()
	r.SyncMessages([]conversation.ChatMessage{msg}, 1, 0)
	for range 2 {
		rows, _, _ := r.ExportMessageRows(120)
		// The first row is the spacer shared by all transcript items.
		if len(rows) != 1 || len(rows[0].Lines) != 2 || rows[0].Lines[0] != "" || rows[0].Toggle {
			t.Fatalf("denial should occupy one line without a toggle: %q", paintedActivity(t, r))
		}
		line := rows[0].Lines[1]
		if !strings.Contains(line, "notes.go") || strings.Count(strings.ToLower(line), "denied") != 1 || strings.Contains(line, "refused") {
			t.Fatalf("denial should say what did not run once: %q", line)
		}
		r.ToggleDisclosure(msg.InternalID)
	}
}
