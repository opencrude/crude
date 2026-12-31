package chatprojection

import (
	"fmt"

	toolargs "crude/agent/tools"
	"crude/tui/rendering"
	"crude/tui/tools"
	"crude/tui/ui"
	"crude/types/command"
	"crude/types/conversation"
)

func isCommandOutcome(msg *conversation.ChatMessage) bool {
	return msg != nil && msg.Collaboration != nil && msg.Collaboration.Kind == "command_outcome"
}

// commandOutcomeTitle names how a background command ended, and its status.
func commandOutcomeTitle(msg conversation.ChatMessage) (tools.ToolTitle, string) {
	title := tools.ToolTitle{Action: "Background command update"}
	status := conversation.ToolStatusSuccess
	info := msg.Collaboration.Command
	if info != nil {
		title.Action, title.Operand = "Completed command", info.Handle
		if info.Uncertain {
			title.Action, title.Warning, status = "Command outcome unknown", true, conversation.ToolStatusError
		} else if info.TimedOut {
			title.Action, title.Failed, status = "Command timed out", true, conversation.ToolStatusError
		} else if info.Status == "failed" || info.ExitKnown && info.ExitCode != 0 {
			title.Action, title.Failed, status = "Command failed", true, conversation.ToolStatusError
		} else if info.Status == "killed" {
			title.Action, status = "Command stopped", conversation.ToolStatusCancelled
		}
		if info.TaskID != "" {
			title.Operand = info.Command
			switch {
			case info.Uncertain:
				title.Action = "Outcome unknown"
			case info.TimedOut:
				title.Action = "Timed out"
			case info.Status == "failed":
				title.Action = "Failed"
			case info.Status == "killed":
				title.Action = "Stopped"
			default:
				title.Action = "Completed"
			}
		}
		if info.ExitKnown && info.ExitCode != 0 {
			title.Metadata = fmt.Sprintf("exit %d", info.ExitCode)
		}
		if info.Duration > 0 {
			title.Metadata = joinFacts(title.Metadata, rendering.FormatDuration(info.Duration))
		}
	}
	return title, status
}

func joinFacts(first, second string) string {
	if first == "" {
		return second
	}
	return first + " · " + second
}

func renderCommandOutcome(msg conversation.ChatMessage, ctx renderContext) messageLines {
	title, status := commandOutcomeTitle(msg)
	info := msg.Collaboration.Command
	header := paintToolTitle(title, status, false, true, ctx.spinFrame, "")
	suffix := []RowSpan{{Text: disclosureSuffix(ctx.tokens, ctx.disclosure == DisclosureExpanded), Role: ui.ColorMuted}}
	var out messageLines
	lines := wrapCompactToolTitle(header, ctx.innerW, suffix)
	if ctx.disclosure == DisclosureExpanded {
		header.Spans = append(header.Spans, suffix...)
		lines = wrapToolTitle(header, ctx.innerW)
	}
	for _, line := range lines {
		out.lines = append(out.lines, line.PlainText())
		out.native = append(out.native, line)
	}
	out.titleRows = len(out.native)
	if ctx.disclosure != DisclosureExpanded {
		return out
	}
	if info == nil {
		// Evidence without a typed outcome remains readable, never parsed
		// into guessed status/command facts or painted as an oversized peer card.
		out.appendPlainToolBody("execute_command", msg.Content, ctx.innerW, ctx.height, false, true)
		return out
	}
	if msg.ToolName != "" {
		if initial, ok := toolargs.ParseCommandResult(msg.ToolName, msg.Content); ok {
			out.appendPlainToolBody("execute_command", "Initial result:\n"+tools.CommandMetadata(initial), ctx.innerW, ctx.height, false, true)
			if output := tools.CommandOutput(initial); output != "" {
				out.appendPlainToolBody("execute_command", output, ctx.innerW, ctx.height, false, true)
			}
		}
	}
	text := fmt.Sprintf("Command: %s\nHandle: %s\nStatus: %s\nCaptured output: %s",
		info.Command, info.Handle, info.Status, rendering.FormatBytes(int64(info.OutputBytes)))
	if info.PID > 0 {
		text += fmt.Sprintf("\nPID: %d", info.PID)
	}
	if info.ExitKnown {
		text += fmt.Sprintf("\nExit code: %d", info.ExitCode)
	} else if info.TaskID == "" {
		text += "\nExit code: unavailable"
	}
	if !info.StartedAt.IsZero() {
		text += "\nStarted: " + info.StartedAt.Local().Format("2006-01-02 15:04:05 MST")
	}
	if !info.EndedAt.IsZero() {
		text += "\nEnded: " + info.EndedAt.Local().Format("2006-01-02 15:04:05 MST")
	}
	if info.Error != "" {
		text += "\nReason: " + info.Error
	}
	out.appendPlainToolBody("execute_command", text, ctx.innerW, ctx.height, false, true)
	if info.Output != nil {
		shown := *info.Output
		shown.Command, shown.PID = "", 0 // said above
		out.appendPlainToolBody("execute_command", tools.CommandDetails(shown, ctx.projectPaths), ctx.innerW, ctx.height, false, true)
		out.appendPlainToolBody("execute_command", commandOutputText("read_async_output", *info.Output), ctx.innerW, ctx.height, false, true)
	}
	return out
}

// commandOutputText distinguishes no captured text from output that exists
// but was not included. Live calls and later command updates use the same copy.
func commandOutputText(toolName string, result command.Result) string {
	if output := rendering.CommandOutputText(tools.CommandOutput(result)); output != "" {
		return output
	}
	switch {
	case toolName == "check_async_command":
		return "This check shows the command status, not its output."
	case result.Page != nil:
		return "No output in this part of the log."
	case result.Output != "":
		return "The command sent terminal controls but no text."
	case result.OutputDescriptor.TotalBytes > 0:
		return "Output was captured but is not shown here."
	case result.OutputDescriptor.Status == "running":
		return "No output yet. The command is running."
	default:
		return "No output was captured."
	}
}
