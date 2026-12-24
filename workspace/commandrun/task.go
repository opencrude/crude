package commandrun

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"time"

	"crude/internal/logger"
	"crude/types/command"
)

// TaskOutput is a running operation's output stream and latest measured progress.
type TaskOutput struct{ state *asyncCmdState }

func (o TaskOutput) Write(p []byte) (int, error) { return o.state.Write(p) }

// Report keeps only the latest counters. Only phase transitions enter the log.
func (o TaskOutput) Report(p command.Progress) {
	st := o.state
	st.mu.Lock()
	if st.info.Status != AsyncRunning || st.info.Progress == p {
		st.mu.Unlock()
		return
	}
	changed := st.info.Progress.Phase != p.Phase
	st.info.Progress = p
	st.mu.Unlock()
	if changed {
		_, _ = io.WriteString(st, p.Phase+"\n")
	}
}

// StartTask admits exact, already authorized in-process work as a tracked
// background job from its first instant, like async_execute_command: the
// caller gets its handle at once, the settle observer delivers its outcome,
// and kill_async_command or Stop cancels it with command.ErrStopped. Key
// excludes concurrent work on the same resource, not retries. CloseAndWait
// cancels and joins it.
func (m *Manager) StartTask(parent context.Context, key, label, cwd string, run func(context.Context, TaskOutput) error) (Info, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closing {
		return Info{}, errors.New("background job manager is closing")
	}
	if err := parent.Err(); err != nil {
		return Info{}, err
	}
	if other := m.tasks[key]; other != nil {
		other.mu.Lock()
		handle := other.info.Handle
		other.mu.Unlock()
		return Info{}, fmt.Errorf("%s is already running as background job %s; wait for its outcome instead of starting it again", label, handle)
	}
	ctx, stop := context.WithCancelCause(context.WithoutCancel(parent))
	cancel := func() { stop(command.ErrStopped) }
	st := &asyncCmdState{store: &m.captures, tempDir: m.tempDir, settleObserver: m.settleObserver, cancel: cancel, done: make(chan struct{}), info: Info{
		TaskID: rand.Text(), Handle: m.nextAutoHandleLocked(), Command: label, CWD: cwd, StartedAt: time.Now(), Status: AsyncRunning,
	}}
	if m.tasks == nil {
		m.tasks = make(map[string]*asyncCmdState)
	}
	m.tasks[key] = st
	m.commands[st.info.Handle] = st
	info := st.info
	go func() {
		var err error
		defer func() {
			if recovered := recover(); recovered != nil {
				logger.RecoveredPanic("background file operation", recovered)
				err = errors.New("background operation stopped unexpectedly; inspect its state before retrying")
			}
			cause := ctx.Err()
			if errors.Is(err, context.DeadlineExceeded) {
				cause = context.DeadlineExceeded
			}
			st.publishOutcome(cause, err, nil, false)
			cancel()
			// WithoutCancel preserves the launch context's values. Once this
			// task is terminal, do not pin the originating turn via stop.
			st.mu.Lock()
			st.cancel = nil
			st.mu.Unlock()
			m.mu.Lock()
			delete(m.tasks, key)
			close(st.done)
			m.mu.Unlock()
			m.notifySettled(st)
		}()
		err = run(ctx, TaskOutput{state: st})
	}()
	if m.logger != nil {
		m.logger.Info("ASYNC", "task_start", "handle", info.Handle, "task_id", info.TaskID)
	}
	return info, nil
}
