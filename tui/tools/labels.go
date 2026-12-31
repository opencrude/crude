package tools

import (
	"cmp"
	"strings"
	"time"

	ccrude "crude/agent/tools"
	"crude/tui/rendering"
	"crude/types/command"
	"crude/types/conversation"
	"crude/types/toolresult"
)

// ToolTitle keeps presentation roles separate from their text. Consumers must
// not search a formatted label to rediscover commands, paths, counts or times.
type ToolTitle struct {
	Action, Operand, Metadata string
	Failed                    bool
	Warning                   bool
}

func (t ToolTitle) Text() string {
	text := t.Action
	if t.Operand != "" {
		text = strings.TrimSpace(text + " " + t.Operand)
	}
	return facts(text, t.Metadata)
}

// facts joins what a row says about a call after its name: one separator for
// every tool.
func facts(parts ...string) string {
	said := make([]string, 0, len(parts))
	for _, part := range parts {
		if part = strings.TrimSpace(part); part != "" {
			said = append(said, part)
		}
	}
	return strings.Join(said, " · ")
}

// titleDuration is the time of a call. A fast call has nothing to say about it.
func titleDuration(d time.Duration) string {
	if d < 100*time.Millisecond {
		return ""
	}
	return rendering.FormatDuration(d)
}

// Verbs vary with lifecycle; the action, operand and metadata roles do not.
var toolVerbs = map[string][3]string{
	"read_file":               {"Preparing to read", "Reading", "Read"},
	"exec_command":            {"Preparing command", "Running", "Ran"},
	"execute_command":         {"Preparing command", "Running", "Ran"},
	"async_execute_command":   {"Preparing command", "Running", "Started"},
	"write_stdin":             {"Preparing command", "Using command session", "Used command session"},
	"write_file":              {"Preparing to write", "Writing", "Wrote"},
	"edit_file":               {"Preparing changes", "Editing", "Edited"},
	"apply_patch":             {"Preparing changes", "Editing", "Edited"},
	"delete_file":             {"Preparing to delete", "Deleting", "Deleted"},
	"move_file":               {"Preparing to move", "Moving", "Moved"},
	"copy_file":               {"Preparing to copy", "Copying", "Copied"},
	"generate_speech":         {"Preparing speech", "Speaking into", "Spoke into"},
	"transcribe_audio":        {"Preparing to listen", "Transcribing", "Transcribed"},
	"grep_files":              {"Preparing search", "Searching", "Searched"},
	"glob_files":              {"Preparing file listing", "Finding", "Found files matching"},
	"list_directory":          {"Preparing file listing", "Listing", "Listed"},
	"web_search":              {"Preparing search", "Searching", "Searched"},
	"web_fetch":               {"Preparing fetch", "Fetching", "Fetched"},
	"arxiv_search":            {"Preparing search", "Searching ArXiv", "ArXiv"},
	"wait":                    {"Preparing wait", "Waiting", "Waited"},
	"check_async_command":     {"Preparing status check", "Checking", "Checked"},
	"read_async_output":       {"Preparing output read", "Reading output", "Read output"},
	"kill_async_command":      {"Preparing to stop command", "Stopping command", "Stopped command"},
	"update_plan":             {"Preparing plan update", "Updating plan", "Updated plan"},
	"get_plan":                {"Preparing plan read", "Reading plan", "Read plan"},
	"reply":                   {"Preparing message", "Sending message", "Sent message"},
	"question":                {"Preparing question", "Waiting for your answer", "Asked"},
	"get_goal":                {"Preparing goal read", "Reading goal", "Read goal"},
	"create_goal":             {"Preparing goal", "Creating goal", "Created goal"},
	"update_goal":             {"Preparing goal update", "Updating goal", "Updated goal"},
	"multi_tool_use.parallel": {"Preparing", "Running", "Ran"},
	"auto_allowed":            {"Preparing approval", "Approving", "Auto-allowed"},
	"agent_list":              {"Preparing agent search", "Finding workspace agents", "Found workspace agents"},
	"agent_inspect":           {"Preparing agent inspection", "Inspecting agent", "Inspected agent"},
	"agent_start":             {"Preparing agent", "Starting agent", "Started agent"},
	"agent_send":              {"Preparing message", "Sending workspace message", "Sent workspace message"},
	"agent_respond":           {"Preparing response", "Responding to request", "Responded to request"},
	"agent_control":           {"Preparing control", "Requesting agent control", "Requested agent control"},
	"publish_report":          {"Preparing report", "Publishing report", "Published report"},
	"artifact_read":           {"Preparing evidence read", "Reading evidence", "Read evidence"},
	"agent_wait":              {"Preparing wait", "Waiting for agent event", "Observed agent event"},
	"board_read":              {"Preparing workspace history", "Reading workspace history", "Read workspace history"},
	"remember":                {"Preparing memory", "Saving memory", "Saved memory"},
	"recall_memory":           {"Preparing memory search", "Recalling memory", "Recalled memory"},
	"update_memory":           {"Preparing memory correction", "Correcting memory", "Corrected memory"},
	"forget_memory":           {"Preparing memory retirement", "Retiring memory", "Retired memory"},
	"memory_feedback":         {"Preparing memory feedback", "Recording memory feedback", "Recorded memory feedback"},
	"search_history":          {"Preparing history search", "Searching history", "Searched history"},
	"capability_search":       {"Preparing capability search", "Finding capabilities", "Found capabilities"},
	"capability_activate":     {"Preparing activation", "Activating capability", "Activated capability"},

	"mcp_read_resource":   {"Preparing resource read", "Reading MCP resource", "Read MCP resource"},
	"mcp_get_prompt":      {"Preparing prompt fetch", "Fetching MCP prompt", "Fetched MCP prompt"},
	"agent_update_claims": {"Preparing scope repair", "Repairing agent file scope", "Repaired agent file scope"},
	"agent_narrow_claims": {"Preparing scope change", "Narrowing file scope", "Narrowed file scope"},
	"agent_configure":     {"Preparing model change", "Changing agent model", "Changed agent model"},
	"crude_commands":      {"Preparing command discovery", "Finding Crude commands", "Found Crude commands"},
	"lsp":                 {"Preparing code query", "Asking language server", "Language server"},
	"crude_control":       {"Preparing Crude operation", "Running Crude operation", "Ran Crude operation"},

	// Tool calls of agents that Crude drives over the Agent Client Protocol,
	// by the agent's tool kind.
	"acp_read":        {"Preparing to read", "Reading", "Read"},
	"acp_edit":        {"Preparing changes", "Editing", "Edited"},
	"acp_delete":      {"Preparing to delete", "Deleting", "Deleted"},
	"acp_move":        {"Preparing to move", "Moving", "Moved"},
	"acp_search":      {"Preparing search", "Searching", "Searched"},
	"acp_execute":     {"Preparing command", "Running", "Ran"},
	"acp_think":       {"Thinking", "Thinking", "Thought"},
	"acp_fetch":       {"Preparing fetch", "Fetching", "Fetched"},
	"acp_switch_mode": {"Preparing mode change", "Changing mode", "Changed mode"},
	"acp_other":       {"Preparing tool", "Using tool", "Used tool"},
}

// CallLabel says in the words of a chat row what a recorded call did. method is
// the name of the tool and what it worked on.
func CallLabel(method string) string {
	name, operand, _ := strings.Cut(method, " ")
	if verbs, known := toolVerbs[ccrude.DisplayToolName(name)]; known {
		return ToolTitle{Action: verbs[2], Operand: operand}.Text()
	}
	return method
}

// BuildToolTitle returns the title, target and state of a tool row.
func BuildToolTitle(msg conversation.ChatMessage, phase string) ToolTitle {
	msg.ToolName = ccrude.DisplayToolName(msg.ToolName)
	target := msg.ToolProgressLabel
	if structuredToolLabel(target) {
		target = SummarizeToolArgs(msg.ToolName, target)
	}
	if target == "" {
		target = msg.ToolArgs
		if structuredToolLabel(target) {
			target = SummarizeToolArgs(msg.ToolName, target)
		}
	}
	if msg.ToolCommand != "" {
		target = msg.ToolCommand
		if structuredToolLabel(target) {
			target = SummarizeToolArgs(msg.ToolName, target)
		}
	}
	if msg.ToolName == "read_file" && msg.ToolStatus == conversation.ToolStatusSuccess && msg.ToolArgs != "" {
		target = msg.ToolArgs
		if structuredToolLabel(target) {
			target = SummarizeToolArgs(msg.ToolName, target)
		}
	}
	if msg.ToolName == "agent_start" && msg.ToolStatus == conversation.ToolStatusSuccess {
		if outcome, ok := subAgentOutcome(msg.Content); ok && outcome.status == "running" {
			if outcome.name != "" || outcome.id != "" {
				target = subAgentIdentityLabel(outcome.name, outcome.id, outcome.category)
			}
			return ToolTitle{Action: "Started agent", Operand: target, Metadata: titleDuration(msg.ToolDuration)}
		}
	}
	if msg.ToolInput != "" {
		if IsStructuredTool(msg.ToolName) {
			target = SummarizeToolArgs(msg.ToolName, msg.ToolInput)
		}
		switch msg.ToolName {
		case "grep_files":
			target = "\"" + msg.ToolInput + "\""
			if msg.ToolScope != "" {
				target += " in " + msg.ToolScope
			}
		case "web_search", "web_fetch", "arxiv_search":
			target = msg.ToolInput
		}
	}
	if isCollaborationOperation(msg.ToolName) && msg.ToolStatus == conversation.ToolStatusSuccess {
		if operand := CollaborationOperand(msg.ToolName, msg.Content, msg.ToolInput); operand != "" {
			target = operand
		}
	}
	target = strings.ReplaceAll(target, "\n", " ")
	verbs, known := toolVerbs[msg.ToolName]
	if msg.ToolName == "write_stdin" {
		// A partial preview is not an input request. Only the complete
		// invocation establishes direction, never a progress label or result.
		target = msg.ToolArgs
		if structuredToolLabel(target) {
			target, msg.ToolInput = ccrude.StdinOperands(target)
		}
		if msg.ToolStatus == conversation.ToolStatusStreaming {
			msg.ToolInput = ""
		}
		switch msg.ToolInput {
		case ccrude.StdinRead:
			verbs = [3]string{"Preparing to read output from", "Reading output from", "Read output from"}
		case ccrude.StdinWrite:
			verbs = [3]string{"Preparing to send input to", "Sending input to", "Sent input to"}
		default:
			target = ""
		}
		if msg.ToolOutcome.Code == "command_stop_requested" {
			return ToolTitle{Action: "Requested a stop for", Operand: target}
		}
	}
	duration := titleDuration(msg.ToolDuration)
	if msg.ToolStatus == conversation.ToolStatusCancelled {
		action := "Stopped " + strings.ToLower(rendering.PascalCaseTool(msg.ToolName))
		if ccrude.IsCommandTool(msg.ToolName) {
			action = "Command stopped"
		}
		if msg.ToolName == "write_stdin" && msg.ToolInput == ccrude.StdinRead {
			action = "Stopped reading output from"
		}
		return ToolTitle{Action: action, Operand: target, Metadata: resultMetadata(duration, msg.ToolOutcome.Summary)}
	}
	if msg.ToolStatus == "interrupted" {
		return ToolTitle{Action: "Not run · " + strings.ToLower(rendering.PascalCaseTool(msg.ToolName)), Operand: target, Metadata: msg.ToolOutcome.Summary}
	}
	if msg.ToolOutcome.State == toolresult.Denied || msg.ToolOutcome.State == toolresult.Uncertain {
		name := rendering.PascalCaseTool(msg.ToolName)
		if ccrude.IsCommandTool(msg.ToolName) {
			name = "Command"
		}
		action := name + " denied"
		if msg.ToolOutcome.State == toolresult.Uncertain {
			action = name + " outcome unknown"
		}
		return ToolTitle{Action: action, Operand: target, Metadata: resultMetadata(duration, msg.ToolOutcome.Summary), Warning: true}
	}
	if msg.ToolOutcome.Code == "observed_run_failed" {
		return ToolTitle{Action: "Agent run failed", Operand: target, Metadata: resultMetadata(duration, msg.ToolOutcome.Summary), Failed: true}
	}
	// A renderer's ambient phase is not evidence that this tool failed.
	failed := msg.ToolStatus == conversation.ToolStatusError || msg.ToolPreviewPhase == conversation.ToolPreviewError && msg.ToolStatus != conversation.ToolStatusSuccess
	if msg.ToolName == "agent_wait" && msg.ToolStatus == conversation.ToolStatusSuccess {
		outcome := parseCollaborationWaitOutcome(msg.Content)
		if outcome.known && outcome.failed {
			return ToolTitle{Action: "Agent run failed", Operand: target, Metadata: outcome.summary, Failed: true}
		}
	}
	if result, ok := ccrude.ParseCommandResult(msg.ToolName, msg.Content); ok && (msg.ToolStatus == conversation.ToolStatusSuccess || failed) {
		if full := cmp.Or(ccrude.ExtractArg(msg.ToolArgs, "command"), result.Command); full != "" && msg.ToolName != "write_stdin" {
			target = strings.ReplaceAll(full, "\n", " ")
		}
		title := ToolTitle{Action: "Ran", Operand: target, Metadata: commandFacts(result)}
		if result.Cancelled {
			title.Action = "Command stopped"
			title.Metadata = facts(title.Metadata, duration)
			return title
		}
		switch msg.ToolName {
		case "write_stdin":
			title.Action = verbs[2]
		case "read_async_output":
			title.Action = "Read output"
		case "check_async_command":
			title.Action = "Checked command"
		}
		if result.Failed() {
			title.Action = "Command failed"
			if result.TimedOut {
				title.Action = "Command timed out"
			}
			title.Failed = true
		} else if failed {
			return errorTitle(msg.ToolName, target, duration, resultReason(msg))
		} else if result.OutputDescriptor.Status == command.Running && (msg.ToolName == "exec_command" || msg.ToolName == "execute_command" || msg.ToolName == "async_execute_command" || msg.ToolName == "capability_activate") {
			title.Action = "Started"
		}
		if msg.ToolName == "capability_activate" && result.TaskID != "" && result.OutputDescriptor.Status == command.Running {
			title.Action = "Activating"
			title.Metadata = result.OutputDescriptor.Handle
		}
		title.Metadata = facts(title.Metadata, duration)
		return title
	}
	if failed {
		return errorTitle(msg.ToolName, target, duration, resultReason(msg))
	}
	stage := 1
	// Argument streaming and an outstanding approval both precede tool_call.
	// Receiving a complete command string is not evidence of dispatch.
	commandCall := msg.ToolName == "execute_command" || msg.ToolName == "async_execute_command" || msg.ToolName == "exec_command" || msg.ToolName == "write_stdin"
	if phase == conversation.ToolPreviewPreparing || commandCall && msg.ToolStatus == conversation.ToolStatusStreaming {
		stage = 0
	}
	if phase == conversation.ToolPreviewDone || msg.ToolStatus == conversation.ToolStatusSuccess {
		stage = 2
	}
	if !known {
		name := rendering.PascalCaseTool(msg.ToolName)
		if strings.HasPrefix(msg.ToolName, "mcp__") {
			name = CapabilityToolLabel(msg.ToolName)
		}
		verbs = [3]string{"Preparing " + strings.ToLower(name), "Running " + name, name}
	}
	if msg.ToolName == "agent_wait" && target == "" {
		verbs[1], verbs[2] = "Waiting for an update", "Wait finished"
	}
	title := ToolTitle{Action: verbs[stage], Operand: target}
	if stage == 2 {
		title.Metadata = duration
		if msg.ToolOutcome.Summary != "" {
			title.Metadata = resultMetadata(duration, msg.ToolOutcome.Summary)
		}
		if IsStructuredTool(msg.ToolName) {
			summary := BuildStructuredResult(msg.ToolName, msg.Content, msg.ToolInput).Summary
			if summary != "" {
				title.Metadata = facts(summary, duration)
			}
		}
		if msg.ToolOutcome.Summary != "" {
			title.Metadata = resultMetadata(duration, msg.ToolOutcome.Summary)
		}
	}
	if stage == 0 && target != "" {
		title.Action += " ·"
	}
	if (msg.ToolName == "web_search" || msg.ToolName == "arxiv_search") && target != "" && stage > 0 {
		title.Operand = "\"" + target + "\""
	}
	if msg.ToolName == "multi_tool_use.parallel" && target == "" {
		title.Operand = "tools"
	}
	if stage == 2 && msg.ToolName == "read_file" && msg.Content != "" {
		title.Metadata = facts(readResultMetadata(msg.Content), duration)
	}
	if stage > 0 {
		counts := ""
		switch msg.ToolName {
		case "edit_file", "apply_patch":
			counts = lineCounts(msg.ToolLivedAdded, msg.ToolLivedRemoved)
		case "write_file":
			counts = lineCounts(msg.ToolLivedAdded, 0)
		}
		if tokens := msg.ToolEstTokens; tokens > 0 && (msg.ToolName == "write_file" || msg.ToolName == "edit_file" || msg.ToolName == "apply_patch") {
			counts = facts(counts, rendering.FormatTokens(tokens)+" tokens")
		}
		if counts != "" {
			title.Metadata = facts(counts, title.Metadata)
		}
	}
	return title
}

// lineCounts names the lines that a change adds and removes, in the order of
// every other list of changes. It leaves out a part that is zero.
func lineCounts(added, removed int) string {
	var parts []string
	if added > 0 {
		parts = append(parts, "+"+rendering.FormatCount(added))
	}
	if removed > 0 {
		parts = append(parts, "-"+rendering.FormatCount(removed))
	}
	return strings.Join(parts, " ")
}

func resultMetadata(duration, reason string) string {
	return facts(CollapseLine(reason), duration)
}

func resultReason(message conversation.ChatMessage) string {
	if message.ToolOutcome.Summary != "" {
		return CollapseLine(message.ToolOutcome.Summary)
	}
	if reason := ToolErrorReason(message.ToolName, message.Content); reason != "" {
		return reason
	}
	return ccrude.ResultReason(message.Content)
}

func isCollaborationOperation(name string) bool {
	switch name {
	case "agent_list", "agent_inspect", "agent_start", "agent_send", "agent_respond",
		"agent_control", "publish_report", "artifact_read", "agent_wait", "board_read",
		"agent_update_claims", "agent_narrow_claims", "agent_configure":
		return true
	default:
		return false
	}
}

func structuredToolLabel(value string) bool {
	value = strings.TrimSpace(value)
	return strings.HasPrefix(value, "{") || strings.HasPrefix(value, "[")
}

func embeddedStructuredLabel(value string) bool {
	return strings.Contains(value, "{") && strings.Contains(value, `"`)
}

func errorTitle(tool, target, duration, reason string) ToolTitle {
	title := ToolTitle{Action: rendering.PascalCaseTool(tool) + " failed", Operand: target, Metadata: duration, Failed: true}
	if strings.HasPrefix(tool, "mcp__") {
		title.Action = CapabilityToolLabel(tool) + " failed"
	}
	switch tool {
	case "multi_tool_use.parallel":
		title.Action = "Tool batch failed"
	case "agent_start":
		title.Action = "Agent start failed"
	case "exec_command", "write_stdin", "execute_command", "async_execute_command":
		title.Action = "Command failed"
	case "question":
		title.Action = "Question failed"
	case "update_plan":
		title.Action = "Update plan failed"
	case "get_plan":
		title.Action = "Read plan failed"
	}
	if reason != "" && !structuredToolLabel(reason) && !embeddedStructuredLabel(reason) {
		title.Metadata = facts(reason, title.Metadata)
	}
	return title
}

func BuildErrorLabel(tool, target, duration string) string {
	return BuildErrorLabelWithReason(tool, target, duration, "")
}
func BuildErrorLabelWithReason(tool, target, duration, reason string) string {
	return errorTitle(tool, target, duration, reason).Text()
}

func IsPlanTool(name string) bool { return name == "update_plan" || name == "get_plan" }
