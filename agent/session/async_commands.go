package session

import (
	"context"
	"fmt"

	"crude/agent/tools"
	"crude/workspace/commandrun"
)

func startAsyncCommand(mgr *commandrun.Manager, root, command string, params map[string]any) (tools.ToolResult, error) {
	handle := getStrParam(params, "handle")
	if command == "" || handle == "" {
		return tools.ToolResult{}, fmt.Errorf("async_execute_command: give a command and a handle")
	}
	cwd := getStrParam(params, "cwd")
	if cwd == "" {
		cwd = root
	}
	var logs []string
	switch raw := params["log_files"].(type) {
	case nil:
	case []string:
		logs = raw
	case []any:
		for _, item := range raw {
			name, ok := item.(string)
			if !ok {
				return tools.ToolResult{}, fmt.Errorf("async_execute_command: log_files must contain file names")
			}
			logs = append(logs, name)
		}
	default:
		return tools.ToolResult{}, fmt.Errorf("async_execute_command: log_files must be a list of file names")
	}
	info, err := mgr.Start(handle, command, cwd, tools.IntArgAny(params, "timeout_seconds", 0), &commandrun.Options{LogFiles: logs})
	if err != nil {
		return tools.ToolResult{}, fmt.Errorf("async_execute_command: %w", err)
	}
	return tools.ToolResult{Content: FormatCommandStart(*info)}, nil
}

// killAsyncCommand reports how the command ended, not that a stop was sent: an
// agent that is told "killed" goes on as if nothing runs.
func killAsyncCommand(ctx context.Context, mgr *commandrun.Manager, handle string) (tools.ToolResult, error) {
	info, err := mgr.KillAndWait(ctx, handle)
	if err != nil {
		return tools.ToolResult{}, fmt.Errorf("kill_async_command: %w", err)
	}
	switch {
	case info.Status == commandrun.AsyncRunning:
		return tools.ToolResult{Content: fmt.Sprintf("Async command [%s] has the stop request but still runs. check_async_command shows when it ends.", handle)}, nil
	case info.Uncertain:
		return tools.ToolResult{Content: fmt.Sprintf("Async command [%s] (PID %d): %s Check that process before you rely on the stop.", handle, info.PID, info.Error)}, nil
	case info.Status != commandrun.AsyncKilled:
		return tools.ToolResult{Content: fmt.Sprintf("Async command [%s] had already ended: %s.", handle, info.Status)}, nil
	}
	return tools.ToolResult{Content: fmt.Sprintf("Async command [%s] stopped.", handle)}, nil
}

// ReadAsyncLog reads an exact job's registered output file without changing the
// console cursor. The job manager owns its file descriptor and lifetime.
func (s *Session) ReadAsyncLog(ref commandrun.Ref, name string, sinceByte, maxBytes int, tail bool) (commandrun.OutputPage, error) {
	if s == nil || s.asyncMgr == nil {
		return commandrun.OutputPage{}, commandrun.ErrAsyncCommandNotFound
	}
	return s.asyncMgr.LogPage(ref, name, sinceByte, maxBytes, tail)
}

// KillAsyncCommand requests termination of the exact retained command.
func (s *Session) KillAsyncCommand(ref commandrun.Ref) error {
	if s == nil || s.asyncMgr == nil {
		return commandrun.ErrAsyncCommandNotFound
	}
	return s.asyncMgr.KillRef(ref)
}

// ObserveAsyncOutput observes a command without advancing the model's cursor.
func (s *Session) ObserveAsyncOutput(ref commandrun.Ref, sinceByte, maxBytes int) ([]byte, int, commandrun.Info, <-chan struct{}, error) {
	if s == nil || s.asyncMgr == nil {
		return nil, 0, commandrun.Info{}, nil, commandrun.ErrAsyncCommandNotFound
	}
	return s.asyncMgr.ObserveOutput(ref, sinceByte, maxBytes)
}
