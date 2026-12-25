package session

import (
	"context"
	"fmt"
	"time"

	"crude/agent/tools"
	"crude/internal/logger"
	"crude/types/command"
	"crude/workspace/commandrun"
)

func commandResult(info commandrun.Info) command.Result {
	result := command.Result{TaskID: info.TaskID, ExecutionID: info.Ref().ExecutionID(), Command: info.Command, CWD: info.CWD, PID: info.PID, Error: info.Error, TimedOut: info.TimedOut, Uncertain: info.Uncertain,
		WallTimeSeconds:  info.Duration.Seconds(),
		OutputDescriptor: command.OutputDescriptor{Handle: info.Handle, Status: info.Status, TotalBytes: info.OutputBytes}}
	if info.TaskID != "" && info.Status == commandrun.AsyncRunning {
		result.Progress = &info.Progress
	}
	result.Cancelled = info.Status == commandrun.AsyncKilled && !info.TimedOut
	if info.HasExitCode() {
		code := info.ExitCode
		result.ExitCode = &code
	}
	return result
}

// FormatCommandStart formats the promoted handle and its output retrieval instructions.
func FormatCommandStart(info commandrun.Info) string {
	result := commandResult(info)
	result.Retrieval = fmt.Sprintf("Command promoted to async command [%s]. Read content with read_async_output(handle=%q, since_byte=0, max_bytes=%d); use check_async_command only for lifecycle status and kill_async_command(handle=%q) to stop this exact command. Its completion, failure or timeout is delivered automatically as a command_outcome event. Do not rerun the command or repeat status checks for content.", info.Handle, info.Handle, commandrun.DefaultOutputChunkBytes, info.Handle)
	for _, name := range info.LogFiles {
		result.Retrieval += fmt.Sprintf(" Follow %s with read_async_output(handle=%q, log_file=%q, tail=true).", name, info.Handle, name)
	}
	return tools.CommandResultContent(result)
}

// FormatCommandStatus formats detached command lifecycle evidence without reading output.
func FormatCommandStatus(info commandrun.Info) string {
	result := commandResult(info)
	if settled := info.SettledOutput; settled != nil && settled.OutputDescriptor.RetentionError != "" {
		result.OutputDescriptor.RetentionError = settled.OutputDescriptor.RetentionError
		result.Uncertain = info.Uncertain || settled.Uncertain
	}
	result.Retrieval = fmt.Sprintf("Read retained content with read_async_output(handle=%q, since_byte=0, max_bytes=%d); do not rerun the command for output.", info.Handle, commandrun.DefaultOutputChunkBytes)
	if info.TaskID == "" && info.Status == commandrun.AsyncRunning {
		result.Retrieval += " Exit unknown while running; do not repeat status checks for content."
	}
	return tools.CommandResultContent(result)
}

// FormatCommandPage formats the bounded byte page and the cursor for the next read.
func FormatCommandPage(page commandrun.OutputPage) string {
	result := command.Result{Command: page.Command, CWD: page.CWD, OutputDescriptor: page.Descriptor,
		Output: page.Output, OutputEncoding: page.OutputEncoding,
		Page: &command.Page{SinceByte: page.SinceByte, NextByte: page.NextByte, HasMore: page.HasMore}}
	if page.OutputEncoding == "base64" {
		result.Retrieval = "Decode this returned page to recover the exact raw bytes; continue from next byte rather than rereading this cursor. "
	}
	if page.Source != "" {
		result.Retrieval += fmt.Sprintf("Output source: %s. ", page.Source)
	}
	if page.HasMore {
		result.Retrieval += fmt.Sprintf("More output remains. Continue with since_byte=%d (max_bytes=%d)", page.NextByte, commandrun.DefaultOutputChunkBytes)
		if page.Source != "" {
			result.Retrieval += fmt.Sprintf(" and log_file=%q", page.Source)
		}
		result.Retrieval += "; do not rerun the command or status-check for content."
	}
	if page.Output == "" {
		if page.Descriptor.RetentionError != "" {
			result.Retrieval += "Output is incomplete. No retained bytes exist in this range."
		} else if page.Descriptor.Status == commandrun.AsyncRunning {
			result.Retrieval += "No new bytes yet; the command is still running. Its outcome arrives automatically. Do not poll."
		} else {
			result.Retrieval += "Output is complete; no bytes exist in this range."
		}
	}
	return tools.CommandResultContent(result)
}

func readAsyncCommandOutput(mgr *commandrun.Manager, params map[string]any) (tools.ToolResult, error) {
	handle := getStrParam(params, "handle")
	if handle == "" {
		return tools.ToolResult{}, fmt.Errorf("read_async_output: missing 'handle'")
	}
	tail, _ := params["tail"].(bool)
	maxBytes := tools.IntArgAny(params, "max_bytes", commandrun.DefaultOutputChunkBytes)
	var page commandrun.OutputPage
	var err error
	if _, hasCursor := params["since_byte"]; tail && hasCursor {
		return tools.ToolResult{}, fmt.Errorf("read_async_output: use either tail or since_byte, not both")
	}
	since := tools.IntArgAny(params, "since_byte", 0)
	if log := getStrParam(params, "log_file"); log != "" {
		info, ok := mgr.Check(handle)
		if !ok {
			return tools.ToolResult{}, fmt.Errorf("read_async_output: %w", commandrun.ErrAsyncCommandNotFound)
		}
		page, err = mgr.LogPage(info.Ref(), log, since, maxBytes, tail)
	} else if tail {
		page, err = mgr.ReadOutputTail(handle, maxBytes)
	} else {
		page, err = mgr.ReadOutputPage(handle, since, maxBytes)
	}
	if err != nil {
		return tools.ToolResult{}, fmt.Errorf("read_async_output: %w", err)
	}
	return tools.ToolResult{Content: FormatCommandPage(page)}, nil
}

// commandOutcome renders the terminal state of an untracked command as a tool
// result, preserving partial output on failure.
func commandOutcome(mgr *commandrun.Manager, uc *commandrun.Untracked) (tools.ToolResult, error) {
	info := uc.Info()
	result := uc.OutputResult()
	if result.OutputDescriptor.OmittedBytes > 0 {
		retainedHandle := mgr.NextAutoHandle()
		if _, err := mgr.RetainSettled(uc, retainedHandle); err != nil {
			result.OutputDescriptor.RetentionError = err.Error()
		} else {
			result.OutputDescriptor.Handle = retainedHandle
			result.Retrieval = fmt.Sprintf("First omitted cursor: read_async_output(handle=%q, since_byte=%d, max_bytes=%d). Do not rerun the command or status-check for content.", retainedHandle, result.OutputDescriptor.ShownRanges[0].EndByte, commandrun.DefaultOutputChunkBytes)
		}
	}
	if info.Status == commandrun.AsyncCompleted {
		return tools.ToolResult{Content: tools.CommandResultContent(result)}, nil
	}
	errMsg := info.Error
	if errMsg == "" {
		errMsg = fmt.Sprintf("exit code %d", info.ExitCode)
	}
	return tools.ToolResult{Content: tools.CommandResultContent(result)}, fmt.Errorf("command failed: %s", errMsg)
}

func cancelledCommandOutcome(mgr *commandrun.Manager, uc *commandrun.Untracked) tools.ToolResult {
	result, _ := commandOutcome(mgr, uc)
	if evidence, ok := tools.ParseCommandResult("execute_command", result.Content); ok {
		evidence.Cancelled = true
		evidence.Error = "Command cancelled. The owning turn stopped its exact command tree and preserved the captured evidence."
		result.Content = tools.CommandResultContent(evidence)
	}
	return result
}

// awaitCommandWithPromotion waits for a command started via StartUntracked.
// A command still running after asyncPromotionThreshold is registered with mgr
// under a fresh auto handle so the turn can continue instead of blocking; the
// result then tells the model how to check, read, or kill it. agentID is only
// used for log attribution and is empty for session-level commands.
func awaitCommandWithPromotion(
	ctx context.Context,
	mgr *commandrun.Manager,
	uc *commandrun.Untracked,
	lg *logger.Logger,
	agentID string,
	humanInput <-chan struct{},
) (tools.ToolResult, error) {
	reason := "threshold"
	select {
	case <-ctx.Done():
		uc.Kill()
		<-uc.Done()
		return cancelledCommandOutcome(mgr, uc), nil
	case <-uc.Done():
		return commandOutcome(mgr, uc)
	case <-time.After(asyncPromotionThreshold):
	case <-humanInput:
		// The user is waiting for the agent: hand back a background handle
		// now instead of holding their message until the threshold.
		reason = "human_input"
	}

	if uc.Status() == commandrun.AsyncRunning {
		handle := mgr.NextAutoHandle()
		if _, err := mgr.Promote(uc, handle); err == nil {
			if lg != nil {
				fields := []any{"handle", handle, "pid", uc.PID(), "threshold", asyncPromotionThreshold.String(), "reason", reason}
				if agentID != "" {
					fields = append(fields, "agent_id", agentID)
				}
				lg.Info("ASYNC", "auto_promote", fields...)
			}
			info := uc.Info()
			info.Handle = handle
			return tools.ToolResult{Content: FormatCommandStart(info)}, nil
		} else if lg != nil {
			lg.Error("ASYNC", "auto_promote_failed", "handle", handle, "error", err.Error())
		}
	}

	// The command finished inside the promotion window, or promotion failed:
	// fall back to the blocking path rather than losing the command.
	select {
	case <-ctx.Done():
		uc.Kill()
		<-uc.Done()
		return cancelledCommandOutcome(mgr, uc), nil
	case <-uc.Done():
		return commandOutcome(mgr, uc)
	}
}
