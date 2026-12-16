package tools

import (
	"strings"

	"crude/tui/ui"
	"crude/types/conversation"
)

// ToolOperand applies path formatting only where the tool schema identifies a
// path. Commands, queries, result bodies and other arbitrary text are literal.
func ToolOperand(labels ui.FileLabels, msg *conversation.ChatMessage, operand string) string {
	if msg == nil || operand == "" {
		return operand
	}
	switch msg.ToolName {
	case "read_file":
		// The streaming target can carry a line range after the file name.
		// Keep the range visible but out of the extension lookup.
		if labels.Tokens.NerdFont() {
			if i := strings.LastIndex(operand, " line "); i > 0 && strings.Trim(operand[i+6:], "0123456789-+") == "" {
				return labels.File(operand[:i]) + operand[i:]
			}
			if i := strings.LastIndex(operand, " (first "); i > 0 && strings.HasSuffix(operand, " lines)") {
				return labels.File(operand[:i]) + operand[i:]
			}
		}
		return labels.File(operand)
	case "write_file", "edit_file", "delete_file":
		return labels.File(operand)
	case "list_directory":
		return labels.Paths.Relative(operand)
	case "grep_files":
		if msg.ToolInput != "" && msg.ToolScope != "" && operand == `"`+msg.ToolInput+`" in `+msg.ToolScope {
			return `"` + msg.ToolInput + `" in ` + labels.Paths.Relative(msg.ToolScope)
		}
		if msg.ToolScope != "" && operand == msg.ToolScope {
			return labels.Paths.Relative(msg.ToolScope)
		}
	case "move_file", "copy_file":
		source, dest, found := strings.Cut(operand, " → ")
		if !found {
			return labels.File(operand)
		}
		if !strings.Contains(dest, " → ") {
			return labels.File(source) + " → " + labels.File(dest)
		}
	case "apply_patch":
		if !strings.Contains(operand, ", ") {
			return labels.File(operand)
		}
		paths := strings.Split(operand, ", ")
		for i := range paths {
			paths[i] = labels.File(paths[i])
		}
		return strings.Join(paths, ", ")
	case "lsp":
		// The semantic operand is operation [· symbol] · path.
		if index := strings.LastIndex(operand, " · "); index >= 0 {
			return operand[:index+len(" · ")] + labels.File(operand[index+len(" · "):])
		}
		// An LSP streaming preview publishes its path separately from the
		// eventual operation/symbol summary. A bare summary might instead be
		// a symbol, so do not reinterpret it as a path.
		if operand == msg.ToolProgressLabel && operand != msg.ToolArgs {
			return labels.File(operand)
		}
	}
	return operand
}
