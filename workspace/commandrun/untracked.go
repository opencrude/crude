package commandrun

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"time"

	"crude/types/command"
)

// RetainSettled keeps a finished command's complete output addressable under
// handle. The blocking call already returned its outcome, so the settle
// observer does not report it again.
func (m *Manager) RetainSettled(uc *Untracked, handle string) (*Info, error) {
	return m.promote(uc, handle, true)
}

// Untracked owns a started command before it receives a retained handle.
type Untracked struct {
	state  *asyncCmdState
	inline *command.Result // immutable after done, independent of the manager's scratch file
}

// StartUntracked runs an agent command line in the manager's agent shell.
func (m *Manager) StartUntracked(command, cwd string, timeoutSeconds int, options ...*Options) (*Untracked, error) {
	return m.startUntracked(nil, command, cwd, timeoutSeconds, nil, firstCommandOptions(options))
}

// StartUntrackedIn runs a command line that its caller quoted for shell, such
// as SystemShell, independently of the agent command shell.
func (m *Manager) StartUntrackedIn(shell command.Shell, line, cwd string, timeoutSeconds int) (*Untracked, error) {
	return m.startUntracked(&shell, line, cwd, timeoutSeconds, nil, nil)
}

func (m *Manager) startUntracked(shell *command.Shell, command, cwd string, timeoutSeconds int, interactive *InteractiveOptions, opts *Options) (_ *Untracked, resultErr error) {
	m.mu.Lock()
	if m.closing {
		m.mu.Unlock()
		return nil, errors.New("async command manager is closing")
	}
	m.startWg.Add(1)
	tempDir, resolve, observe := m.tempDir, m.shell, m.settleObserver
	m.mu.Unlock()
	defer m.startWg.Done()
	if interactive != nil && interactive.Shell.Path != "" {
		shell = &interactive.Shell
	} else if shell == nil {
		resolved := resolveShell(resolve)
		shell = &resolved
	}
	ctx, cancel := context.WithCancel(context.Background())
	if timeoutSeconds > 0 {
		ctx, cancel = context.WithTimeout(ctx, time.Duration(timeoutSeconds)*time.Second)
	}

	login := interactive != nil && interactive.Login
	c, cleanup, err := prepareShellCommand(ctx, *shell, command, cwd, tempDir, login, opts)
	if err != nil {
		cancel()
		return nil, err
	}
	complete, err := opts.prepare(c, *shell)
	if err != nil {
		cancel()
		cleanup()
		return nil, err
	}
	defer func() {
		if resultErr != nil {
			finishStartFailure(complete, command, c.Dir, &resultErr)
		}
	}()

	state := &asyncCmdState{
		store: &m.captures, tempDir: tempDir,
		settleObserver: observe,
		cmd:            c,
		cancel:         cancel,
		done:           make(chan struct{}),
		cleanup:        cleanup,
		info: Info{
			Command:   command,
			CWD:       c.Dir,
			Status:    AsyncRunning,
			StartedAt: time.Now(),
		},
	}
	c.Stdout = state
	c.Stderr = state
	c.Cancel = func() error { state.killGroup(); return nil }

	var outputDone <-chan struct{}
	start := c.Start
	if interactive != nil {
		state.interactionLease = make(chan struct{}, 1)
		start = func() error {
			var startErr error
			state.input, outputDone, startErr = startInteractiveProcess(c, interactive.TTY, state)
			return startErr
		}
	}
	if err := opts.checkStart(); err != nil {
		cancel()
		cleanup()
		return nil, err
	}
	if err := start(); err != nil {
		cancel()
		cleanup()
		return nil, fmt.Errorf("failed to start command: %w", err)
	}
	state.info.PID = c.Process.Pid
	tree, err := ownProcessTree(c)
	if err != nil {
		state.killGroup()
		_ = c.Wait()
		if state.input != nil {
			_ = state.input.Close()
		}
		if outputDone != nil {
			<-outputDone
		}
		cleanup()
		return nil, err
	}
	state.mu.Lock()
	state.tree = tree
	state.mu.Unlock()
	state.cleanup = func() {
		if state.input != nil {
			_ = state.input.Close()
		}
		tree.close()
		cleanup()
	}
	if err := resumeOwnedProcess(c); err != nil {
		state.killGroup()
		_ = c.Wait()
		state.cleanup()
		if outputDone != nil {
			<-outputDone
		}
		return nil, err
	}

	uc := &Untracked{state: state}
	m.mu.Lock()
	m.ownProcessLocked(state)
	m.mu.Unlock()
	go func() {
		defer m.finishProcess(state)
		defer state.cleanup()
		waitErr := tree.wait()
		err := state.settle(waitErr)
		if outputDone != nil {
			// Closing a PTY after process exit is safe after its final output drains.
			select {
			case <-outputDone:
			case <-time.After(time.Second):
				_ = state.input.Close()
				<-outputDone
			}
		}
		state.publishOutcome(ctx.Err(), err, complete, errors.Is(waitErr, exec.ErrWaitDelay))
		// The blocking caller may still need its result after shutdown
		// closes retained output and refuses late promotion. Only that
		// caller, not the manager's job table, needs this bounded copy.
		if info := uc.Info(); info.Handle == "" && info.OutputBytes > DefaultOutputChunkBytes {
			result := state.outputExcerpt(info)
			uc.inline = &result
		}
	}()

	return uc, nil
}

// PID returns the child process ID.
func (uc *Untracked) PID() int {
	uc.state.mu.Lock()
	defer uc.state.mu.Unlock()
	return uc.state.info.PID
}

// Status returns the current state of the background command.
func (uc *Untracked) Status() command.Status {
	uc.state.mu.Lock()
	defer uc.state.mu.Unlock()
	return uc.state.info.Status
}

// Kill requests stop of this command only.
func (uc *Untracked) Kill() {
	uc.state.killGroup()
}

// Done closes after process settlement and final output capture.
func (uc *Untracked) Done() <-chan struct{} { return uc.state.done }

// OutputResult returns bounded immutable evidence without advancing a cursor.
func (uc *Untracked) OutputResult() command.Result {
	select {
	case <-uc.Done():
		if uc.inline != nil {
			result := *uc.inline
			result.OutputDescriptor.Handle = uc.Info().Handle
			result.OutputDescriptor.ShownRanges = slices.Clone(result.OutputDescriptor.ShownRanges)
			if result.ExitCode != nil {
				code := *result.ExitCode
				result.ExitCode = &code
			}
			return result
		}
	default:
	}
	return uc.state.outputExcerpt(uc.Info())
}

// Info returns detached status and output size.
func (uc *Untracked) Info() Info {
	uc.state.mu.Lock()
	info := uc.state.info
	uc.state.mu.Unlock()
	uc.state.outputMu.Lock()
	info.OutputBytes = uc.state.captureLocked().size
	uc.state.outputMu.Unlock()
	info.computeDuration()
	return info
}

// Promote registers a started command under a new retained handle.
func (m *Manager) Promote(uc *Untracked, handle string) (*Info, error) {
	return m.promote(uc, handle, false)
}

func (m *Manager) promote(uc *Untracked, handle string, reported bool) (*Info, error) {
	m.mu.Lock()
	if m.closing {
		m.mu.Unlock()
		uc.Kill()
		<-uc.Done()
		return nil, errors.New("async command manager is closing")
	}
	if _, ok := m.commands[handle]; ok || m.reserved[handle] {
		m.mu.Unlock()
		return nil, fmt.Errorf("async command handle %q already in use; kill it first or use a different handle", handle)
	}
	uc.state.mu.Lock()
	uc.state.info.Handle = handle
	uc.state.settleClaimed = uc.state.settleClaimed || reported
	pid := uc.state.info.PID
	uc.state.mu.Unlock()
	m.commands[handle] = uc.state
	m.mu.Unlock()

	if m.logger != nil {
		m.logger.Info("ASYNC", "promote", "handle", handle, "pid", pid)
	}

	// A command can settle between the caller's running check and registration;
	// its settle goroutine then saw it untracked. Report it now instead.
	m.notifySettled(uc.state)

	uc.state.mu.Lock()
	info := uc.state.info
	uc.state.mu.Unlock()
	uc.state.outputMu.Lock()
	info.OutputBytes = uc.state.captureLocked().size
	uc.state.outputMu.Unlock()
	info.computeDuration()
	return &info, nil
}
