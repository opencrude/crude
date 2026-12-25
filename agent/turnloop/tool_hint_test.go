package turnloop

import (
	"strings"
	"testing"

	"crude/agent/tools"
)

// Models garble the namespace of a tool ("jewel_grep_files", "bulk_execute_command")
// or leave out an argument that can mean one thing. Crude does what they mean.
func TestCertainToolCallsRunInsteadOfFailing(t *testing.T) {
	defs := []tools.ToolDef{
		{Function: tools.ToolFuncDef{Name: "grep_files"}},
		{Function: tools.ToolFuncDef{Name: "execute_command"}},
		{Function: tools.ToolFuncDef{Name: "async_execute_command"}},
	}
	for sent, want := range map[string]string{"jewel_grep_files": "grep_files", "egg_async_execute_command": "async_execute_command",
		"grep_files": "", "mcp__files__grep_files": "", "bash_placeholder": ""} {
		if got := intendedTool(sent, defs); got != want {
			t.Fatalf("intendedTool(%q) = %q, want %q", sent, got, want)
		}
	}
	params := map[string]any{"cmd": "ls"}
	required := []tools.ToolDef{{Function: tools.ToolFuncDef{Name: "execute_command", Parameters: []byte(`{"required":["command"]}`)}},
		{Function: tools.ToolFuncDef{Name: "agent_send", Parameters: []byte(`{"required":["kind","body"]}`)}}}
	if text := validateRequiredParams("execute_command", params, required); text != "" || params["command"] != "ls" {
		t.Fatalf("cmd was not taken as the command: %q %v", text, params)
	}
	note := map[string]any{"body": "done"}
	if text := validateRequiredParams("agent_send", note, required); text != "" || note["kind"] != "note" {
		t.Fatalf("a message without a kind: %q %v", text, note)
	}
	if text := validateRequiredParams("agent_send", map[string]any{}, required); !strings.Contains(text, "body") {
		t.Fatalf("a message without text was accepted: %q", text)
	}
	// The names of the other tool family, from before a change of model.
	defs = append(defs, tools.ToolDef{Function: tools.ToolFuncDef{Name: "edit_file"}})
	if hint := closestToolHint("exec_command", defs); !strings.Contains(hint, `"execute_command"`) {
		t.Fatalf("hint = %q", hint)
	}
	if hint := closestToolHint("apply_patch", defs); !strings.Contains(hint, `"edit_file"`) {
		t.Fatalf("hint = %q", hint)
	}
	if hint := closestToolHint("bash_placeholder", defs); hint != "" {
		t.Fatalf("an invented tool got a hint: %q", hint)
	}
}
