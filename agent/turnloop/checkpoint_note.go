package turnloop

import (
	"encoding/json"
	"slices"
	"strings"

	"crude/agent/provider"
	"crude/agent/tools"
)

// Keep the receipt and command in the extraction, not the private note.
// This also applies to failed, superseded or cancelled tool calls. The
// archive and the serving model's original tool round remain immutable.
func withoutCheckpointNotes(messages []provider.ChatMessage) []provider.ChatMessage {
	var out []provider.ChatMessage
	for i := range messages {
		m := &messages[i]
		if m.Origin == provider.OriginCheckpointNote {
			if out == nil {
				out = append(make([]provider.ChatMessage, 0, len(messages)), messages[:i]...)
			}
			continue
		}
		var calls []provider.ToolCall
		for j, call := range m.ToolCalls {
			switch call.Function.Name {
			case "crude_control", "multi_tool_use.parallel":
			default:
				continue
			}
			redacted := withoutNoteArgument(call.Function.Name, call.Function.Arguments)
			if redacted == call.Function.Arguments {
				continue
			}
			if calls == nil {
				calls = slices.Clone(m.ToolCalls)
			}
			calls[j].Function.Arguments = redacted
		}
		if calls != nil && out == nil {
			out = append(make([]provider.ChatMessage, 0, len(messages)), messages[:i]...)
		}
		if out != nil {
			out = append(out, *m)
			if calls != nil {
				// Opaque items contain the original arguments. Do not replay them
				// against a different canonical call.
				edited := &out[len(out)-1]
				edited.ToolCalls, edited.ProviderItems, edited.ResponseReference = calls, nil, nil
			}
		}
	}
	if out == nil {
		return messages
	}
	return out
}

func withoutNoteArgument(name, args string) string {
	if !strings.Contains(args, "note") && !strings.Contains(args, `\u`) {
		return args
	}
	switch name {
	case "crude_control":
		var call map[string]json.RawMessage
		var command string
		var input map[string]json.RawMessage
		if json.Unmarshal([]byte(args), &call) == nil && json.Unmarshal(call["command"], &command) == nil && command == "agent.compact" && json.Unmarshal(call["arguments"], &input) == nil && input["note"] != nil {
			delete(input, "note")
			call["arguments"], _ = json.Marshal(input)
			data, _ := json.Marshal(call)
			return string(data)
		}
	case "multi_tool_use.parallel":
		var batch tools.ParallelInput
		if json.Unmarshal([]byte(args), &batch) != nil {
			return args
		}
		changed := false
		for i, u := range batch.Uses {
			if strings.TrimPrefix(u.Name, "functions.") != "crude_control" {
				continue
			}
			if filtered := withoutNoteArgument("crude_control", string(u.Parameters)); filtered != string(u.Parameters) {
				batch.Uses[i].Parameters = json.RawMessage(filtered)
				changed = true
			}
		}
		if changed {
			data, _ := json.Marshal(batch)
			return string(data)
		}
	}
	return args
}
