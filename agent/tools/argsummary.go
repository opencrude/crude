package tools

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"crude/agent/codexio"
)

// This file is the single authority for turning a tool call's arguments into the
// compact label every projection shows. Both producers of a transcript row call
// it: the live path (agent events → agentstate.State → the conversation) and
// the resumed path (the persisted tool snapshot → workspace.ConvertMessagesForDisplay).
// Keeping one implementation is the point: a second copy drifted before, and
// duplicated label logic is how live and hydrated rows start disagreeing.

// ExtractArg reads one argument out of a tool-call payload. Two encodings reach
// the UI: the JSON object the provider sent, and the presentation-neutral
// "key: value" summary AgentFormatToolArgs produces for events and snapshots.
// Values in the summary form are quoted when they contain spaces, so a pattern
// like `func main` survives instead of collapsing to its first token.
//
// The JSON branch delegates to encoding/json, which is the only correct decoder
// for the payload's escape table. A local scanner that handled \" \n \t but not
// \uXXXX turned a shell "&&" into "u0026u0026" in live command titles, because
// Go's json.Marshal writes HTML-escaping (\u0026 for &, \u003e for >) into every
// tool-call payload.
func ExtractArg(str, key string) string {
	var object map[string]any
	if json.Unmarshal([]byte(str), &object) == nil {
		if value, ok := object[key]; ok {
			switch typed := value.(type) {
			case string:
				return typed
			case float64, bool:
				return fmt.Sprint(typed)
			}
		}
		return "" // never search another field's JSON string for this key
	}
	if structuredArguments(str) {
		return "" // an unfinished envelope is not a key/value summary
	}
	for _, prefix := range []string{key + ": ", key + ":"} {
		_, after, ok := strings.Cut(str, prefix)
		if !ok {
			continue
		}
		rest := strings.TrimLeft(after, " \t")
		if rest == "" {
			continue
		}
		if rest[0] == '"' {
			if end := strings.IndexByte(rest[1:], '"'); end >= 0 {
				return rest[1 : 1+end]
			}
			return rest[1:]
		}
		if end := strings.IndexAny(rest, " ,}]"); end >= 0 {
			if end == 0 {
				continue
			}
			token := strings.TrimSpace(rest[:end])
			// "pattern: path: x": the value is another key, so this key has no
			// value in the summary form.
			if strings.HasSuffix(token, ":") {
				continue
			}
			return token
		}
		return strings.TrimSpace(rest)
	}
	return ""
}

// ExternalToolPrefix starts the transcript name of a tool call that an
// external agent made over the Agent Client Protocol. The rest of the name is
// the agent's tool kind, such as "read" or "execute".
const ExternalToolPrefix = "acp_"

// ExternalToolKind names the kind of another agent's tool by its name, so
// that Crude labels it like the tools of an ACP agent.
func ExternalToolKind(name string) string {
	n := strings.ToLower(name)
	switch n {
	case "read", "edit", "delete", "move", "search", "execute", "think", "fetch", "switch_mode", "other":
		// An ACP tool kind, as an agent program names it.
		return n
	}
	switch {
	case n == "plan" || strings.Contains(n, "todo") || strings.Contains(n, "plan"):
		return "think"
	case strings.Contains(n, "bash"), strings.Contains(n, "shell"), strings.Contains(n, "exec"), strings.Contains(n, "command"), strings.Contains(n, "terminal"), strings.Contains(n, "run"):
		return "execute"
	case strings.Contains(n, "edit"), strings.Contains(n, "write"), strings.Contains(n, "patch"), strings.Contains(n, "replace"), strings.Contains(n, "create"):
		return "edit"
	case strings.Contains(n, "read"), strings.Contains(n, "view"), strings.Contains(n, "cat"):
		return "read"
	case strings.Contains(n, "grep"), strings.Contains(n, "glob"), strings.Contains(n, "search"), strings.Contains(n, "find"), strings.Contains(n, "list"), n == "ls":
		return "search"
	case strings.Contains(n, "fetch"), strings.Contains(n, "web"), strings.Contains(n, "url"):
		return "fetch"
	case strings.Contains(n, "delete"), strings.Contains(n, "remove"):
		return "delete"
	case strings.Contains(n, "move"), strings.Contains(n, "rename"):
		return "move"
	}
	return "other"
}

// ExternalToolLabel is the status label of a tool call that an external
// agent made: a verb for the agent's tool kind and the operand. ok is false
// for a tool that is not an external agent's.
func ExternalToolLabel(tool, argsSummary string) (label string, ok bool) {
	kind, external := strings.CutPrefix(tool, ExternalToolPrefix)
	if !external {
		return "", false
	}
	verb := "Using a tool"
	switch kind {
	case "read":
		verb = "Reading"
	case "edit":
		verb = "Editing"
	case "delete":
		verb = "Deleting"
	case "move":
		verb = "Moving"
	case "search":
		verb = "Searching"
	case "execute":
		verb = "Running"
	case "think":
		verb = "Thinking"
	case "fetch":
		verb = "Fetching"
	case "switch_mode":
		verb = "Changing mode"
	}
	if argsSummary == "" {
		return verb, true
	}
	first, _, _ := strings.Cut(argsSummary, " ")
	if strings.EqualFold(first, verb) || kind != "execute" && len(first) > 4 && strings.HasSuffix(first, "ing") && first[0] >= 'A' && first[0] <= 'Z' {
		// Some agents write a title for people, which starts with a verb, such
		// as "Preparing file…".
		return argsSummary, true
	}
	return verb + " " + argsSummary, true
}

// StdinRead and StdinWrite keep only the direction in the display's ToolInput.
const (
	StdinRead  = "output"
	StdinWrite = "input"
)

// StdinOperands returns the command identity and the operation, if known.
// Only complete arguments can establish that chars was empty or omitted.
func StdinOperands(raw string) (target, operation string) {
	var args map[string]any
	if json.Unmarshal([]byte(raw), &args) != nil {
		return "", ""
	}
	id, chars, err := StdinParams(args)
	if err != nil {
		return "", ""
	}
	target = "command " + strconv.Itoa(id)
	if chars != "" {
		return target, StdinWrite
	}
	return target, StdinRead
}

// SummarizeArgs produces the compact label a tool row shows for its operands:
// the file, command, pattern, query, or handle the call acted on, never the raw
// argument payload when a known operand exists.
func SummarizeArgs(tool, argsStr string) string {
	if strings.HasPrefix(tool, ExternalToolPrefix) {
		// The file is the operand of a file tool and the command line that of
		// a command; other tools have only the agent's title.
		for _, operand := range []string{"path", "command"} {
			if value := ExtractArg(argsStr, operand); value != "" {
				return value
			}
		}
		return truncateLabel(ExtractArg(argsStr, "title"), 80)
	}
	if tool == "multi_tool_use.parallel" {
		var batch struct {
			Uses []json.RawMessage `json:"tool_uses"`
		}
		if json.Unmarshal([]byte(argsStr), &batch) == nil && len(batch.Uses) > 0 {
			if len(batch.Uses) == 1 {
				return "1 tool"
			}
			return fmt.Sprintf("%d tools", len(batch.Uses))
		}
		return ""
	}
	if tool == "exec_command" {
		return ExtractArg(argsStr, "cmd")
	}
	if tool == "write_stdin" {
		target, _ := StdinOperands(argsStr)
		return target
	}
	if tool == "apply_patch" {
		input := argsStr
		if structuredArguments(argsStr) {
			input = ExtractArg(argsStr, "input")
		}
		if patch, err := codexio.Parse(input); err == nil {
			return strings.Join(patchOperandPaths(patch), ", ")
		}
		if strings.Contains(input, "*** Begin Patch") {
			paths, _, _ := codexio.Preview(input)
			return strings.Join(paths, ", ")
		}
		if structuredArguments(argsStr) {
			return ""
		}
		return argsStr
	}
	if tool == "lsp" {
		operation, target := ExtractArg(argsStr, "operation"), ExtractArg(argsStr, "path")
		if target == "" {
			var batch struct {
				Paths []string `json:"paths"`
			}
			if json.Unmarshal([]byte(argsStr), &batch) == nil && len(batch.Paths) > 0 {
				target = batch.Paths[0]
				if len(batch.Paths) > 1 {
					target = fmt.Sprintf("%d files", len(batch.Paths))
				}
			}
		}
		if symbol := ExtractArg(argsStr, "symbol"); symbol != "" && operation != "diagnostics" && operation != "symbols" {
			target = joinOperands(symbol, target)
		}
		return joinOperands(operation, target)
	}
	if tool == "update_plan" || tool == "get_plan" {
		return ExtractArg(argsStr, "plan_id")
	}
	switch tool {
	case "update_goal":
		return ExtractArg(argsStr, "status")
	case "create_goal":
		return truncateLabel(ExtractArg(argsStr, "objective"), 80)
	case "get_goal":
		return ""
	}
	if tool == "agent_start" {
		// The assignment is the useful operand. Raw launch arguments can include
		// lengthy instructions and policy fields; neither belongs in a chat title.
		if description := ExtractArg(argsStr, "description"); description != "" {
			if category := subAgentCategoryLabel(ExtractArg(argsStr, "category")); category != "" {
				return truncateLabel(category+" · "+description, 80)
			}
			return truncateLabel(description, 80)
		}
		if name := ExtractArg(argsStr, "name"); name != "" {
			return name
		}
		if !structuredArguments(argsStr) && !strings.Contains(argsStr, ":") {
			return argsStr // an already summarized assignment in a canonical snapshot
		}
		return ""
	}
	switch tool {
	case "question", "reply":
		return "" // these calls have no useful operand in their argument envelope
	case "remember":
		return ExtractArg(argsStr, "title")
	case "update_memory", "forget_memory":
		return ExtractArg(argsStr, "id")
	case "capability_activate":
		return ExtractArg(argsStr, "id")
	case "agent_list":
		return firstOperand(ExtractArg(argsStr, "query"), ExtractArg(argsStr, "session_id"))
	case "agent_inspect":
		return ExtractArg(argsStr, "agent_id")
	case "agent_send":
		kind := ExtractArg(argsStr, "kind")
		return firstOperand(kind, ExtractArg(argsStr, "request_id"))
	case "agent_respond":
		return joinOperands(ExtractArg(argsStr, "disposition"), ExtractArg(argsStr, "request_id"))
	case "agent_control":
		return joinOperands(ExtractArg(argsStr, "operation"), ExtractArg(argsStr, "agent_id"))
	case "publish_report":
		return firstOperand(ExtractArg(argsStr, "summary"), ExtractArg(argsStr, "artifact_id"))
	case "artifact_read":
		return ExtractArg(argsStr, "artifact_id")
	case "agent_wait":
		for _, key := range []string{"run_id", "agent_id", "artifact_id"} {
			value := ExtractArg(argsStr, key)
			if value != "" && !structuredArguments(value) && !strings.Contains(value, `{"`) {
				return value
			}
		}
		return ""
	case "board_read":
		if thread := ExtractArg(argsStr, "thread_id"); thread != "" {
			return "thread " + thread
		}
		if query := ExtractArg(argsStr, "search"); query != "" {
			return query
		}
		if since := ExtractArg(argsStr, "since"); since != "" {
			return "after #" + since
		}
		return ""
	case "mcp_read_resource":
		return joinOperands(ExtractArg(argsStr, "connection_id"), ExtractArg(argsStr, "uri"))
	case "mcp_get_prompt":
		return joinOperands(ExtractArg(argsStr, "connection_id"), ExtractArg(argsStr, "name"))
	case "memory_feedback":
		return ""
	case "crude_commands":
		return ExtractArg(argsStr, "query")
	case "crude_control":
		return controlOperand(argsStr)
	case "agent_update_claims", "agent_configure":
		return ExtractArg(argsStr, "agent_id")
	case "agent_narrow_claims":
		return ""
	}
	if tool == "grep_files" {
		pattern := ExtractArg(argsStr, "pattern")
		path := ExtractArg(argsStr, "path")
		label := ""
		if pattern != "" {
			label = "\"" + pattern + "\""
		}
		if path != "" && path != "." {
			if label != "" {
				label += " in " + path
			} else {
				label = path
			}
		}
		if label != "" {
			return label
		}
	}
	if path := ExtractArg(argsStr, "path"); path != "" {
		return path
	}
	if pattern := ExtractArg(argsStr, "pattern"); pattern != "" {
		return pattern
	}
	if command := ExtractArg(argsStr, "command"); command != "" {
		return command
	}
	if query := ExtractArg(argsStr, "query"); query != "" {
		return query
	}
	if url := ExtractArg(argsStr, "url"); url != "" {
		return url
	}
	if source := ExtractArg(argsStr, "source"); source != "" {
		if dest := ExtractArg(argsStr, "destination"); dest != "" {
			return source + " → " + dest
		}
		return source
	}
	if code := ExtractArg(argsStr, "code"); code != "" {
		return truncateLabel(code, 50)
	}
	if tool == "async_execute_command" {
		handle := ExtractArg(argsStr, "handle")
		if command := ExtractArg(argsStr, "command"); command != "" {
			if handle != "" {
				return truncateLabel(command, 40) + " [" + handle + "]"
			}
			return truncateLabel(command, 50)
		}
		if handle != "" {
			return handle
		}
	}
	if tool == "check_async_command" || tool == "kill_async_command" || tool == "read_async_output" {
		if handle := ExtractArg(argsStr, "handle"); handle != "" {
			return handle
		}
	}
	if tool == "wait" {
		if seconds := ExtractArg(argsStr, "seconds"); seconds != "" {
			return seconds + "s"
		}
	}
	if structuredArguments(argsStr) || strings.Contains(argsStr, "map[") {
		return "" // no structured payload is a safe fallback title
	}
	return truncateLabel(argsStr, 60)
}

// FileOperands returns the paths a file tool call changes or reads, as its
// exact arguments name them. Shell commands and every other tool return none:
// their file effects are opaque. A failed call changed nothing; callers check
// the result before they rely on the paths.
func FileOperands(tool, argsStr string) (changed, read []string) {
	switch tool {
	case "read_file":
		if path := ExtractArg(argsStr, "path"); path != "" {
			read = []string{path}
		}
	case "write_file", "edit_file", "delete_file", "generate_speech":
		if path := ExtractArg(argsStr, "path"); path != "" {
			changed = []string{path}
		}
	case "transcribe_audio":
		if path := ExtractArg(argsStr, "path"); path != "" {
			read = []string{path}
		}
	case "move_file":
		for _, key := range []string{"source", "destination"} {
			if path := ExtractArg(argsStr, key); path != "" {
				changed = append(changed, path)
			}
		}
	case "copy_file":
		if path := ExtractArg(argsStr, "destination"); path != "" {
			changed = []string{path}
		}
	case "apply_patch":
		input := argsStr
		if structuredArguments(argsStr) {
			input = ExtractArg(argsStr, "input")
		}
		if patch, err := codexio.Parse(input); err == nil {
			changed = patchOperandPaths(patch)
		}
	}
	return changed, read
}

// Patch titles describe the submitted operands, not filesystem-normalized
// paths. The summarizer can run on a shell with a different OS from the core.
func patchOperandPaths(patch *codexio.Patch) []string {
	seen := make(map[string]struct{})
	var paths []string
	for _, operation := range patch.Operations {
		for _, path := range []string{operation.Path, operation.MoveTo} {
			if path == "" {
				continue
			}
			if _, ok := seen[path]; ok {
				continue
			}
			seen[path] = struct{}{}
			paths = append(paths, path)
		}
	}
	return paths
}

func subAgentCategoryLabel(category string) string {
	category = strings.TrimSpace(category)
	if category == "" {
		return ""
	}
	words := strings.Fields(strings.NewReplacer("-", " ", "_", " ").Replace(category))
	for i, word := range words {
		if word != "" {
			words[i] = strings.ToUpper(word[:1]) + word[1:]
		}
	}
	return strings.Join(words, " ")
}

// RetainsStructuredToolInput identifies tools whose result alone omits useful
// authored content or attribution. Live events, canonical snapshots and batch
// leaves retain their exact input before deriving a title; rendering never owns
// or rewrites that audit evidence.
func RetainsStructuredToolInput(name string) bool {
	switch name {
	case "agent_list", "agent_inspect", "agent_start", "agent_send", "agent_respond", "agent_control",
		"publish_report", "artifact_read", "agent_wait", "board_read",
		"remember", "recall_memory", "update_memory",
		"forget_memory", "memory_feedback", "search_history", "capability_search",
		"capability_activate", "mcp_read_resource", "mcp_get_prompt",
		"agent_update_claims", "agent_narrow_claims", "agent_configure", "crude_commands", "crude_control",
		"get_goal", "create_goal", "update_goal":
		return true
	}
	return strings.HasPrefix(name, "mcp__")
}

func firstOperand(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func joinOperands(first, second string) string {
	if first != "" && second != "" {
		return first + " · " + second
	}
	return firstOperand(first, second)
}

func structuredArguments(value string) bool {
	value = strings.TrimSpace(value)
	return strings.HasPrefix(value, "{") || strings.HasPrefix(value, "[")
}

// DisplayToolName accepts a tool identifier, never an argument envelope or
// an unbounded provider-provided string.
func DisplayToolName(name string) string {
	if name == "" || len(name) > 128 {
		return "tool"
	}
	for i := 0; i < len(name); i++ {
		ch := name[i]
		if ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || ch == '_' || ch == '.' || ch == '-' {
			continue
		}
		return "tool"
	}
	return name
}

// truncateLabel shortens a label on a rune boundary, counting the ellipsis in
// the budget, so the painted row never exceeds the width the caller reserved and
// a wide glyph is never cut in half.
func truncateLabel(value string, limit int) string {
	runes := []rune(value)
	if len(runes) <= limit || limit <= 0 {
		return value
	}
	return string(runes[:limit-1]) + "…"
}

// controlOperand names a Crude operation. An agent that works in the user's
// document says what it does there and where.
func controlOperand(args string) string {
	command := ExtractArg(args, "command")
	action, reader := strings.CutPrefix(command, "reader.")
	if !reader {
		return command
	}
	var in struct {
		Arguments struct {
			Page  int    `json:"page"`
			Line  int    `json:"line"`
			Last  int    `json:"end_line"`
			Find  string `json:"find"`
			Edits []struct {
				Page int `json:"page"`
			} `json:"edits"`
		} `json:"arguments"`
	}
	_ = json.Unmarshal([]byte(args), &in)
	at := "the open document"
	if in.Arguments.Page > 0 {
		at = fmt.Sprintf("page %d", in.Arguments.Page)
	} else if in.Arguments.Last > in.Arguments.Line {
		at = fmt.Sprintf("lines %d–%d", max(1, in.Arguments.Line), in.Arguments.Last)
	} else if in.Arguments.Line > 0 {
		at = fmt.Sprintf("line %d", in.Arguments.Line)
	}
	switch action {
	case "inspect", "picture":
		return "look at " + at
	case "text":
		if in.Arguments.Find != "" {
			return "find \"" + in.Arguments.Find + "\""
		}
		return "read " + at
	case "annotations":
		return "list annotations"
	case "go":
		return "show " + at
	case "annotate":
		edits := in.Arguments.Edits
		if len(edits) > 0 && edits[0].Page > 0 {
			at = fmt.Sprintf("page %d", edits[0].Page)
		}
		if len(edits) > 1 {
			at += fmt.Sprintf(" · %d changes", len(edits))
		}
		return "write on " + at
	}
	return command
}
