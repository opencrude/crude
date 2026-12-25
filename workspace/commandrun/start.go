package commandrun

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"crude/types/command"
)

type ownedCommandTree struct {
	wait  func() error
	kill  func() error
	close func()
}

// Options binds an owner's receipt to a process start and settlement.
// DirectArgv is only for owner-constructed, already validated inspections.
// It skips shell evaluation and profiles.
type Options struct {
	DirectArgv  []string
	Environment []string
	Prepare     func(cwd string, argv []string, shell command.Shell) (func(command.Result) error, error)
	// StartContext prevents a queued call from starting after its owner
	// cancels. The process keeps its normal manager ownership after launch.
	StartContext context.Context
	// LogFiles names files to create for this job. The child can write to them
	// in CRUDE_JOB_LOG_DIR. No other paths are read by command monitoring.
	LogFiles []string
}

func (opts *Options) checkStart() error {
	if opts != nil && opts.StartContext != nil {
		return opts.StartContext.Err()
	}
	return nil
}

func (opts *Options) prepare(cmd *exec.Cmd, shell command.Shell) (func(command.Result) error, error) {
	if opts == nil || opts.Prepare == nil {
		return nil, nil
	}
	return opts.Prepare(cmd.Dir, slices.Clone(cmd.Args), shell)
}

// commandPipeGrace bounds Wait after the owned tree has ended: a process that
// left the command's session can hold an inherited output pipe indefinitely.
const commandPipeGrace = time.Second

func setProcessGroupCmd(ctx context.Context, name string, arg ...string) *exec.Cmd {
	c := exec.CommandContext(ctx, name, arg...)
	c.WaitDelay = commandPipeGrace
	setCmdSysProcAttr(c)
	c.Cancel = func() error {
		return cancelProcess(c)
	}
	return c
}

func commandEnvironmentWithTemp(existing []string, tempDir string) []string {
	if strings.TrimSpace(tempDir) == "" {
		return existing
	}
	environment := existing
	if environment == nil {
		environment = os.Environ()
	} else {
		environment = append([]string(nil), environment...)
	}
	const key = "CRUDE_TEMP_DIR"
	replacement := key + "=" + tempDir
	for index, entry := range environment {
		name, _, _ := strings.Cut(entry, "=")
		if strings.EqualFold(name, key) {
			environment[index] = replacement
			return environment
		}
	}
	return append(environment, replacement)
}

// Start reserves the handle, launches the process and records it for observation.
func (m *Manager) Start(handle, command, cwd string, timeoutSeconds int, options ...*Options) (_ *Info, resultErr error) {
	m.mu.Lock()
	if m.closing {
		m.mu.Unlock()
		return nil, errors.New("async command manager is closing")
	}
	if _, ok := m.commands[handle]; ok || m.reserved[handle] {
		m.mu.Unlock()
		return nil, fmt.Errorf("async command handle %q already in use; kill it first or use a different handle", handle)
	}
	m.reserved[handle] = true
	m.startWg.Add(1)
	tempDir, resolve, observe := m.tempDir, m.shell, m.settleObserver
	m.mu.Unlock()
	defer m.startWg.Done()
	shell := resolveShell(resolve)
	releaseReservation := func() {
		m.mu.Lock()
		delete(m.reserved, handle)
		m.mu.Unlock()
	}

	ctx, cancel := context.WithCancel(context.Background())
	if timeoutSeconds > 0 {
		ctx, cancel = context.WithTimeout(ctx, time.Duration(timeoutSeconds)*time.Second)
	}

	opts := firstCommandOptions(options)
	c, cleanup, err := prepareShellCommand(ctx, shell, command, cwd, tempDir, false, opts)
	if err != nil {
		cancel()
		releaseReservation()
		return nil, err
	}
	complete, err := opts.prepare(c, shell)
	if err != nil {
		cancel()
		cleanup()
		releaseReservation()
		return nil, err
	}
	defer func() {
		if resultErr != nil {
			finishStartFailure(complete, command, c.Dir, &resultErr)
		}
	}()

	var logs *jobLogs
	started := false
	if opts != nil && len(opts.LogFiles) > 0 {
		logs, err = prepareJobLogs(tempDir, opts.LogFiles)
		if err != nil {
			cancel()
			cleanup()
			releaseReservation()
			return nil, err
		}
		defer func() {
			if resultErr != nil {
				if started {
					logs.close()
				} else {
					logs.discardUnstarted()
				}
			}
		}()
		c.Env = append(c.Environ(), "CRUDE_JOB_LOG_DIR="+logs.dir)
	}
	state := &asyncCmdState{
		store: &m.captures, tempDir: tempDir,
		settleObserver: observe,
		cmd:            c,
		logs:           logs,
		cancel:         cancel,
		done:           make(chan struct{}),
		cleanup:        cleanup,
		info: Info{
			Handle:    handle,
			Command:   command,
			CWD:       c.Dir,
			Status:    AsyncRunning,
			StartedAt: time.Now(),
		},
	}
	// os/exec gives equal writers one shared pipe. Capture the order bytes
	// reach that pipe, rather than racing separate stdout and stderr readers.
	c.Stdout, c.Stderr = state, state
	c.Cancel = func() error { state.killGroup(); return nil }

	if err := opts.checkStart(); err != nil {
		cancel()
		cleanup()
		releaseReservation()
		return nil, err
	}
	if err := c.Start(); err != nil {
		cancel()
		cleanup()
		releaseReservation()
		if m.logger != nil {
			m.logger.Error("ASYNC", "start_failed", "handle", handle, "error", err.Error())
		}
		return nil, fmt.Errorf("failed to start async command %q: %w", handle, err)
	}
	started = true
	state.info.PID = c.Process.Pid
	tree, err := ownProcessTree(c)
	if err != nil {
		state.killGroup()
		_ = c.Wait()
		cleanup()
		releaseReservation()
		return nil, err
	}
	state.mu.Lock()
	state.tree = tree
	state.mu.Unlock()
	state.cleanup = func() { tree.close(); cleanup() }
	if err := resumeOwnedProcess(c); err != nil {
		state.killGroup()
		_ = c.Wait()
		state.cleanup()
		releaseReservation()
		return nil, err
	}

	m.mu.Lock()
	m.commands[handle] = state
	m.ownProcessLocked(state)
	delete(m.reserved, handle)
	m.mu.Unlock()

	if m.logger != nil {
		m.logger.Info("ASYNC", "start", "handle", handle, "pid", c.Process.Pid, "timeout", timeoutSeconds)
	}

	go func() {
		defer m.finishProcess(state)
		defer state.cleanup()
		waitErr := tree.wait()
		state.logs.seal()
		err := state.settle(waitErr)
		state.publishOutcome(ctx.Err(), err, complete, errors.Is(waitErr, exec.ErrWaitDelay))
		if m.logger != nil {
			state.mu.Lock()
			defer state.mu.Unlock()
			switch state.info.Status {
			case AsyncKilled:
				if ctx.Err() == context.Canceled {
					m.logger.Warn("ASYNC", "killed", "handle", handle, "pid", state.info.PID, "duration", time.Since(state.info.StartedAt).Round(time.Second).String())
				} else {
					m.logger.Warn("ASYNC", "timeout", "handle", handle, "pid", state.info.PID, "timeout_seconds", timeoutSeconds)
				}
			case AsyncFailed:
				m.logger.Warn("ASYNC", "failed", "handle", handle, "pid", state.info.PID, "exit_code", state.info.ExitCode, "error", state.info.Error)
			case AsyncCompleted:
				m.logger.Info("ASYNC", "completed", "handle", handle, "pid", state.info.PID, "duration", time.Since(state.info.StartedAt).Round(time.Second).String())
			}
		}
	}()

	state.mu.Lock()
	info := state.snapshotInfo()
	state.mu.Unlock()
	return &info, nil
}

func firstCommandOptions(options []*Options) *Options {
	if len(options) != 0 {
		return options[0]
	}
	return nil
}
