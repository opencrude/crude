package commandrun

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"
)

func uncertainTreeStop(err error) error {
	if err == nil || errors.Is(err, os.ErrProcessDone) {
		return nil
	}
	return &CommandTreeUnverifiedError{Err: err}
}

func joinTreeStop(waitErr, stopErr error) error {
	if stopErr == nil || errors.Is(stopErr, os.ErrProcessDone) {
		return waitErr
	}
	return errors.Join(waitErr, uncertainTreeStop(stopErr))
}

func (st *asyncCmdState) killGroup() {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.processSettled || st.info.Status != AsyncRunning {
		return
	}
	st.stoppingLocked()
	st.cancel()
	if st.tree != nil {
		_ = st.tree.kill()
	} else if st.cmd != nil && st.cmd.Process != nil {
		_ = cancelProcess(st.cmd)
	}
}

// Kill requests stop for the current handle identity, if it is still running.
func (m *Manager) Kill(handle string) error {
	info, ok := m.Check(handle)
	if !ok {
		return fmt.Errorf("%w: %q", ErrAsyncCommandNotFound, handle)
	}
	if info.Status != AsyncRunning {
		return nil
	}
	return m.KillRef(info.Ref())
}

// KillAndWait stops the current command under handle and returns how it ended.
// In-process work can still be stopping when it returns.
func (m *Manager) KillAndWait(ctx context.Context, handle string) (*Info, error) {
	if err := m.Kill(handle); err != nil && !errors.Is(err, ErrAsyncCommandNotRunning) {
		return nil, err
	}
	m.mu.Lock()
	state := m.commands[handle]
	m.mu.Unlock()
	if state != nil {
		timer := time.NewTimer(stopWait + time.Second)
		defer timer.Stop()
		select {
		case <-state.done:
		case <-timer.C:
		case <-ctx.Done():
		}
	}
	info, ok := m.Check(handle)
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrAsyncCommandNotFound, handle)
	}
	return info, nil
}

// KillRef requests stop only if ref still names the live owned process or task.
func (m *Manager) KillRef(ref Ref) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	state, ok := m.commands[ref.Handle]
	if !ok {
		return fmt.Errorf("%w: %q", ErrAsyncCommandNotFound, ref.Handle)
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if !ref.matches(state.info) {
		return fmt.Errorf("%w: %q", ErrAsyncCommandReplaced, ref.Handle)
	}
	if state.info.Status != AsyncRunning || state.processSettled || (state.info.TaskID == "" && state.tree == nil) {
		return fmt.Errorf("%w: %q", ErrAsyncCommandNotRunning, ref.Handle)
	}
	if state.info.Stopping {
		return nil // the first stop is still on its way
	}
	if m.logger != nil {
		m.logger.Info("ASYNC", "kill", "handle", ref.Handle, "pid", ref.PID)
	}
	state.stoppingLocked()
	state.cancel()
	if state.info.TaskID != "" {
		return nil
	}
	if err := state.tree.kill(); err != nil {
		if errors.Is(err, os.ErrProcessDone) {
			return fmt.Errorf("%w: %q", ErrAsyncCommandNotRunning, ref.Handle)
		}
		return err
	}
	return nil
}
