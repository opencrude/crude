package turnloop

import (
	"strings"
	"testing"

	"crude/agent/tools"
)

// An Opus run called "jewel_grep_files" when its tool list offered the
// namespaced grep tool, and got only "not available". The error must name
// the tool it meant so the next call succeeds.
func TestUnavailableToolNamesTheClosestTool(t *testing.T) {
	defs := []tools.ToolDef{
		{Function: tools.ToolFuncDef{Name: "grep_files"}},
		{Function: tools.ToolFuncDef{Name: "execute_command"}},
		{Function: tools.ToolFuncDef{Name: "async_execute_command"}},
	}
	if hint := closestToolHint("jewel_grep_files", defs); !strings.Contains(hint, `"grep_files"`) {
		t.Fatalf("hint = %q", hint)
	}
	if hint := closestToolHint("egg_async_execute_command", defs); !strings.Contains(hint, `"async_execute_command"`) {
		t.Fatalf("longest match not chosen: %q", hint)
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
