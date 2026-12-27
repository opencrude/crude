package commandrun

import (
	"cmp"
	"context"
	"errors"
	"os/exec"
	"time"

	"crude/types/command"
)

// stopWait is how long a stop waits for the operating system to confirm the
// end of a process tree. A stop already ends the whole tree by force, so one
// that takes longer waits for a process the system cannot end now. The job
// then settles with an unknown outcome: it must not keep its row, its session
// or the core open. It is longer than the wait for an authorized helper.
const stopWait = 10 * time.Second

var errStopUnconfirmed = errors.New("The system did not confirm the stop. A process of this command can still run.") //nolint:staticcheck // a person reads it

// untrackedEnd is what a command that starts inside a blocking call also does
// at its end.
type untrackedEnd struct {
	output  <-chan struct{} // the last output of an interactive command
	settled func()
}

// supervise ends one launched command. It alone waits for the process tree,
// publishes the outcome and releases the command.
func (m *Manager) supervise(ctx context.Context, st *asyncCmdState, complete func(command.Result) error, end *untrackedEnd) {
	defer m.finishProcess(st)
	st.mu.Lock()
	tree, cleanup := st.tree, st.cleanup
	st.mu.Unlock()
	var treeErr error
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		treeErr = tree.wait()
		if end != nil && end.output != nil {
			// Closing a PTY after process exit is safe after its final output drains.
			select {
			case <-end.output:
			case <-time.After(commandPipeGrace):
				_ = st.input.Close()
				<-end.output
			}
		}
	}()
	var waitErr error
	select {
	case <-ended:
		waitErr = treeErr
		defer cleanup()
	case <-st.abandon:
		waitErr = &CommandTreeUnverifiedError{Err: errStopUnconfirmed}
		go func() { <-ended; cleanup() }() // its handles are still in use
	}
	st.logs.seal()
	st.publishOutcome(ctx.Err(), st.settle(waitErr), complete, errors.Is(waitErr, exec.ErrWaitDelay))
	m.logEnd(ctx, st)
	if end != nil {
		end.settled()
	}
}

func (m *Manager) logEnd(ctx context.Context, st *asyncCmdState) {
	st.mu.Lock()
	info := st.info
	st.mu.Unlock()
	if m.logger == nil || info.Handle == "" {
		return // a blocking call reports its own end
	}
	duration := info.EndedAt.Sub(info.StartedAt).Round(time.Second).String()
	switch {
	case info.Status == AsyncKilled && ctx.Err() != context.DeadlineExceeded:
		m.logger.Warn("ASYNC", "killed", "handle", info.Handle, "pid", info.PID, "duration", duration)
	case info.Status == AsyncKilled:
		m.logger.Warn("ASYNC", "timeout", "handle", info.Handle, "pid", info.PID, "duration", duration)
	case info.Status == AsyncFailed:
		m.logger.Warn("ASYNC", "failed", "handle", info.Handle, "pid", info.PID, "exit_code", info.ExitCode, "error", info.Error)
	case info.Status == AsyncCompleted:
		m.logger.Info("ASYNC", "completed", "handle", info.Handle, "pid", info.PID, "duration", duration)
	}
}

// stoppingLocked records an accepted stop and starts its deadline. The caller
// holds st.mu.
func (st *asyncCmdState) stoppingLocked() {
	if st.info.Stopping {
		return
	}
	st.info.Stopping = true
	if st.abandon != nil {
		st.overdue = time.AfterFunc(cmp.Or(st.stopWait, stopWait), func() { close(st.abandon) })
	}
}
