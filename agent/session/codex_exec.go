package session

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"crude/agent/hostshell"
	"crude/agent/safety"
	"crude/agent/tools"
	"crude/types/command"
	"crude/workspace/commandrun"
)

func (s *Session) executeCodexCommand(ctx context.Context, mgr *commandrun.Manager, root, tool string, params map[string]any, policy safety.CommandPolicy, commandOptions ...*commandrun.Options) (tools.ToolResult, error) {
	if mgr == nil {
		return tools.ToolResult{}, fmt.Errorf("command manager unavailable")
	}
	maxTokens := tools.IntArgAny(params, "max_output_tokens", 10000)
	if maxTokens < 1 {
		maxTokens = 10000
	}
	maxTokens = min(maxTokens, 1000000)
	var result command.Result
	var err error
	var id int
	var chars string
	if tool == "write_stdin" {
		id, chars, err = tools.StdinParams(params)
		if err != nil {
			return tools.ToolResult{}, err
		}
	}
	// Only a launch or actual input can wait. Observe steering exactly as
	// execute_command does; never cancel the process to return early.
	var wake <-chan struct{}
	if tool == "exec_command" || chars != "" {
		identity, _ := ctx.Value(tools.ExecutionIdentityKey{}).(tools.ExecutionIdentity)
		observe, stop := context.WithCancel(ctx)
		defer stop()
		wake = s.humanInputWake(observe, identity.AgentID)
	}
	if tool == "write_stdin" {
		wait := max(1, min(tools.IntArgAny(params, "yield_time_ms", 250), 30000))
		result, err = mgr.WriteInteractive(ctx, id, chars, time.Duration(wait)*time.Millisecond, maxTokens, wake)
	} else {
		command := getStrParam(params, "cmd")
		if command == "" {
			return tools.ToolResult{}, fmt.Errorf("exec_command requires cmd")
		}
		if sr := safety.CheckCommandSafetyWithPolicy(command, nil, policy); sr.Risk.IsAlwaysBlocked() {
			return tools.ToolResult{}, fmt.Errorf("[SAFETY BLOCK] %s", sr.Reason)
		}
		cwd := getStrParam(params, "workdir")
		if cwd == "" {
			cwd = root
		} else if !filepath.IsAbs(cwd) {
			cwd = filepath.Join(root, cwd)
		}
		options := commandrun.InteractiveOptions{Command: command, CWD: cwd, Login: tools.BoolArgAny(params, "login", true), TTY: tools.BoolArgAny(params, "tty", false), YieldOn: wake}
		if name := getStrParam(params, "shell"); name != "" {
			if options.Shell, err = hostshell.Requested(name); err != nil {
				return tools.ToolResult{Content: "Error: " + err.Error()}, err
			}
		}
		wait := max(250, min(tools.IntArgAny(params, "yield_time_ms", 10000), 30000))
		result, err = mgr.StartInteractive(ctx, options, time.Duration(wait)*time.Millisecond, maxTokens, commandOptions...)
	}
	if err != nil && result.OutputDescriptor.Status == "" {
		return tools.ToolResult{Content: "Error: " + err.Error()}, err
	}
	result.Cancelled = result.Cancelled || errors.Is(err, context.Canceled)
	if err == nil && result.Failed() && result.ExitCode != nil && *result.ExitCode != 0 {
		err = fmt.Errorf("command exited with code %d", *result.ExitCode)
	} else if err == nil && result.Failed() {
		err = fmt.Errorf("command failed: %s", result.Error)
	}
	return tools.ToolResult{Content: tools.CommandResultContent(result)}, err
}
