package commandrun

import (
	"context"
	"errors"
	"os/exec"
	"time"

	"crude/internal/elevation"
	"crude/types/command"
)

func (st *asyncCmdState) publishOutcome(ctxErr, waitErr error, complete func(command.Result) error, detached bool) {
	st.mu.Lock()
	st.processSettled = true
	st.outputMu.Lock()
	captureErr, quiet := st.captureErr, st.captureLocked().size == 0
	st.outputMu.Unlock()
	if complete == nil {
		st.finishOutcome(ctxErr, waitErr, quiet)
		st.info.noteCaptureError(captureErr)
		st.mu.Unlock()
		return
	}
	info := st.info
	st.mu.Unlock()
	info.ExitCode = -1
	info.finishOutcome(ctxErr, waitErr, quiet)
	info.noteCaptureError(captureErr)
	info.computeDuration()
	result := st.outputExcerpt(info)
	result.Uncertain = result.Uncertain || detached
	if result.ExitCode != nil && (info.ExitCode < 0 || info.Uncertain) {
		result.ExitCode = nil
		result.Uncertain = true
	}
	if err := complete(result); err != nil {
		if info.Status == AsyncCompleted {
			info.Status = AsyncFailed
		}
		info.Error = errors.Join(errors.New("could not confirm investigation evidence"), err).Error()
		info.Uncertain = true
	}
	st.mu.Lock()
	// A synchronous command may have been promoted while the receipt settled.
	info.Handle = st.info.Handle
	st.info = info
	st.signalOutput()
	st.mu.Unlock()
}

func (info *Info) noteCaptureError(err error) {
	if err == nil {
		return
	}
	if info.Status == AsyncCompleted {
		info.Status = AsyncFailed
	}
	info.Uncertain = true
	if info.Error != "" {
		info.Error += "; "
	}
	info.Error += err.Error()
}

func finishStartFailure(complete func(command.Result) error, line, cwd string, resultErr *error) {
	if complete != nil {
		result := command.Result{
			Command: line, CWD: cwd, Error: (*resultErr).Error(), Uncertain: true,
			OutputDescriptor: command.OutputDescriptor{Status: command.Failed},
		}
		if errors.Is(*resultErr, context.Canceled) {
			result.Cancelled, result.OutputDescriptor.Status = true, command.Killed
		}
		*resultErr = errors.Join(*resultErr, complete(result))
	}
}

// settle maps exec.ErrWaitDelay, which Wait returns only when the command
// otherwise succeeded, to success and records why output stopped.
func (st *asyncCmdState) settle(err error) error {
	if _, ok := errors.AsType[*CommandTreeUnverifiedError](err); ok {
		return err
	}
	if !errors.Is(err, exec.ErrWaitDelay) {
		return err
	}
	_, _ = st.Write([]byte(detachedOutputNote))
	return nil
}

// finishOutcome runs under st.mu after waiting for the owned leader. A request
// to stop is not evidence that the tree actually stopped.
func (st *asyncCmdState) finishOutcome(ctxErr, waitErr error, quiet bool) {
	st.info.finishOutcome(ctxErr, waitErr, quiet)
	st.signalOutput()
}

// quiet reports a command without output.
func (info *Info) finishOutcome(ctxErr, waitErr error, quiet bool) {
	info.EndedAt, info.Stopping = time.Now(), false
	if waitErr == nil {
		info.Status, info.ExitCode = AsyncCompleted, 0
		return
	}
	var unverified *CommandTreeUnverifiedError
	if !errors.As(waitErr, &unverified) {
		if errors.Is(waitErr, elevation.ErrAccessEnded) {
			info.Status, info.Error = AsyncKilled, waitErr.Error()
			return
		}
		switch ctxErr {
		case context.Canceled:
			info.Status, info.Error = AsyncKilled, "killed"
			return
		case context.DeadlineExceeded:
			info.Status, info.Error = AsyncKilled, "timed out"
			info.TimedOut = true
			return
		}
	}
	info.Status, info.Error = AsyncFailed, waitErr.Error()
	info.Uncertain = unverified != nil
	if exitErr, ok := errors.AsType[interface {
		error
		ExitCode() int
	}](waitErr); ok {
		info.ExitCode = exitErr.ExitCode()
		if !info.Uncertain && answers(info.Command, info.ExitCode, quiet) {
			info.Status, info.Error = AsyncCompleted, ""
		}
	}
}

// detachedOutputNote marks output the owned tree no longer controls: the
// command succeeded, but a process that left its session kept the pipe open.
const detachedOutputNote = "\n[crude: a process started by this command detached and kept its output open; its later output is not captured]\n"

// SetSettleObserver installs the owner's notification for tracked background
// commands. Launch captures the observer: a later turn must not inherit
// completion of an earlier turn’s process, even on late promotion. It runs
// once per tracked command after its terminal state is final, including one
// that settled while being promoted. A command that finished inside a blocking
// call was already reported by that call and is never tracked or reported.
func (m *Manager) SetSettleObserver(observe func(Info)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.settleObserver = observe
}

func (m *Manager) notifySettled(state *asyncCmdState) {
	select {
	case <-state.done:
	default:
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	state.mu.Lock()
	handle := state.info.Handle
	state.mu.Unlock()
	tracked := handle != "" && m.commands[handle] == state
	if state.settleObserver == nil || m.closing || !tracked || state.settleQueued {
		return
	}
	state.settleQueued = true
	start := m.settlements == nil
	m.settlements = append(m.settlements, state)
	if start {
		go m.publishSettlements()
	}
}

// Keep one pointer per waiting command, not one goroutine and expanded
// excerpt per blocked delivery. Reaping and output readers never wait for
// journal publication. The worker retires when the queue drains.
func (m *Manager) publishSettlements() {
	for {
		m.mu.Lock()
		if len(m.settlements) == 0 || m.closing {
			m.settlements = nil
			m.mu.Unlock()
			return
		}
		state := m.settlements[0]
		m.settlements[0] = nil
		m.settlements = m.settlements[1:]
		observe := state.settleObserver
		state.settleObserver = nil
		m.mu.Unlock()

		if state.interactionLease != nil {
			// An exec-session call that is returning this exit already reports
			// it. Wait for that call; its snapshot marks the outcome observed.
			state.interactionLease <- struct{}{}
			<-state.interactionLease
		}
		// Claim before publication, not around it. A later output read must
		// never wait for the journal or for the owner to handle its event.
		state.mu.Lock()
		if state.settleClaimed {
			state.mu.Unlock()
			continue
		}
		state.settleClaimed = true
		info := state.info
		state.mu.Unlock()
		info.computeDuration()
		result := state.outputExcerpt(info)
		info.OutputBytes = result.OutputDescriptor.TotalBytes
		info.SettledOutput = &result
		observe(info)
	}
}
