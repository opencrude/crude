package tools

import (
	"strings"
	"testing"
	"unicode/utf8"

	"crude/types/command"
)

func TestCommandResultDecodesOnlyToolEnvelope(t *testing.T) {
	for _, name := range []string{"execute_command", "async_execute_command", "check_async_command", "read_async_output", "exec_command", "write_stdin"} {
		result, ok := ParseCommandResult(name, `{"output":"literal {\"output\":\"not an envelope\"}","exit_code":7,"output_descriptor":{"handle":"job","status":"failed","total_bytes":42}}`)
		if !ok || !result.Failed() || result.Output != `literal {"output":"not an envelope"}` || result.ExitCode == nil || *result.ExitCode != 7 || result.OutputDescriptor.Handle != "job" {
			t.Fatalf("%s failed to decode typed result: %+v", name, result)
		}
	}
	for _, tc := range []struct{ name, content string }{
		{"read_file", `{"output":"source"}`},
		{"execute_command", `{"output":"command wrote JSON"}`},
		{"execute_command", `{"output_descriptor":{"status":"completed"}}`},
		{"exec_command", `{"output":42}`},
		{"exec_command", `{"output":"unterminated`},
	} {
		if _, ok := ParseCommandResult(tc.name, tc.content); ok {
			t.Fatalf("interpreted ordinary/malformed result: %s", tc.content)
		}
	}
}

// Each result repeated the whole command that the model had just written, and
// each later request paid for the copy: 14 percent of the tool output of one
// long session.
func TestCommandResultDoesNotRepeatALongCommand(t *testing.T) {
	long := "python3 - <<'E'\n" + strings.Repeat("é = 'line of a long script'\n", 400) + "E"
	content := CommandResultContent(command.Result{Command: long, Output: "done", OutputDescriptor: command.OutputDescriptor{Status: command.Completed}})
	if len(content) > 700 {
		t.Errorf("the result of a %d byte command has %d bytes", len(long), len(content))
	}
	result, ok := ParseCommandResult("execute_command", content)
	if !ok || !utf8.ValidString(result.Command) || !strings.HasPrefix(result.Command, "python3 - <<'E'") || result.Command != CommandEcho(long) || result.Output != "done" {
		t.Errorf("the result does not name its command: %.120q", result.Command)
	}
	if short := "go test ./..."; CommandEcho(short) != short {
		t.Error("a short command was changed")
	}
}
