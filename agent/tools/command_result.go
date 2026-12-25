package tools

import (
	"encoding/json"
	"errors"
	"fmt"
	"unicode/utf8"

	"crude/types/command"
)

// StdinParams decodes the same target and input for command dispatch and
// display. Never round a fractional ID to a different process or turn a
// non-string value (notably null) into text sent to its stdin.
func StdinParams(params map[string]any) (int, string, error) {
	id := IntArgAny(params, "session_id", 0)
	if n, numeric := params["session_id"].(float64); id <= 0 || numeric && n != float64(id) {
		return 0, "", errors.New("write_stdin requires a positive integer session_id")
	}
	chars, text := params["chars"].(string)
	if _, present := params["chars"]; present && !text {
		return 0, "", errors.New("write_stdin requires text for chars")
	}
	return id, chars, nil
}

func IsCommandTool(name string) bool {
	switch name {
	case "execute_command", "async_execute_command", "check_async_command", "read_async_output", "exec_command", "write_stdin":
		return true
	}
	return false
}

// commandEchoBytes bounds the command that a result repeats. The model wrote it
// in the call, and pays for the copy again with each later request: the copies
// were 14 percent of all tool output in one long session.
const commandEchoBytes = 400

// CommandEcho is how a result names its command. A long one is cut; the call
// keeps all of it.
func CommandEcho(text string) string {
	if len(text) <= commandEchoBytes {
		return text
	}
	cut := commandEchoBytes * 3 / 4
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return fmt.Sprintf("%s … [%d more bytes, see the call]", text[:cut], len(text)-cut)
}

// CommandResultContent encodes a result for the model.
func CommandResultContent(result command.Result) string {
	result.Command = CommandEcho(result.Command)
	body, err := json.Marshal(result)
	if err != nil {
		return "Error: encode command result: " + err.Error()
	}
	return string(body)
}

// ParseCommandResult decodes only command tool envelopes, never arbitrary JSON
// printed by a command. Native exec's documented output/exit/session fields may
// stand alone; the other tools require the explicit process descriptor.
func ParseCommandResult(name, content string) (command.Result, bool) {
	if !IsCommandTool(name) && name != "capability_activate" {
		return command.Result{}, false
	}
	var envelope struct {
		command.Result
		Output *string `json:"output"`
	}
	if json.Unmarshal([]byte(content), &envelope) != nil || envelope.Output == nil {
		return command.Result{}, false
	}
	result := envelope.Result
	result.Output = *envelope.Output
	if result.OutputDescriptor.Status == "" {
		if name != "exec_command" && name != "write_stdin" {
			return command.Result{}, false
		}
		if result.ExitCode != nil {
			result.OutputDescriptor.Status = command.Completed
			if *result.ExitCode != 0 {
				result.OutputDescriptor.Status = command.Failed
			}
		} else if result.SessionID > 0 {
			result.OutputDescriptor.Status = command.Running
		}
	}
	return result, true
}
