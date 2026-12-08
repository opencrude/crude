package langserver

import (
	"context"
	"errors"
	"slices"
	"time"

	"crude/lsp/lspclient"
	"crude/types/insight"
	"crude/types/setting"
)

// A server that offers workspace diagnostics (LSP 3.17 workspace/diagnostic)
// reports the whole project when asked, so Crude does not check its closed
// files one at a time. Like VS Code's language client, Crude keeps one
// workspace request per server: when the server ends it, Crude asks again
// after a short rest, and it stops after repeated errors, when the closed-file
// check covers the server instead. **Check closed files** governs the request
// like the check: Off starts none, When idle starts and repeats it only when
// the check's own gate allows, Always whenever the server runs. A running
// request is not cancelled for typing, because the server would start over.

// lspWorkspaceDiagnosticsClient is implemented by transports whose server
// offers workspace diagnostics.
type lspWorkspaceDiagnosticsClient interface {
	WorkspaceDiagnostics() bool
	PullWorkspaceDiagnostics(context.Context) error
}

// workspacePullState is one server instance's workspace request loop.
type workspacePullState struct {
	ctx    context.Context
	cancel context.CancelFunc
	// Keep the launch through its first request, including the handoff from
	// capability registration. Later requests pin only active or changed work.
	active, attempted bool
	// An observation is pending before delivery, and runnable only afterwards.
	observed, delivered, requested, completed uint64
	delivery                                  int
	wake                                      chan struct{}
	cancelRequest                             context.CancelCauseFunc
	// failed ends the loop for this instance after repeated errors.
	failed bool
}

func (pull *workspacePullState) signal() {
	select {
	case pull.wake <- struct{}{}:
	default:
	}
}

// VS Code stops after its sixth error in a row.
const workspacePullErrorLimit = 6

// A provider that hangs without answering must release its background slot.
const workspacePullDeadline = 30 * time.Second

// VS Code requests again two seconds after a workspace request ends.
var workspacePullRest = 2 * time.Second

// workspacePullLocked reports whether the server covers the project through
// workspace diagnostics: it offers them, they work, and the user lets Crude
// look at closed files.
func (m *Manager) workspacePullLocked(state *lspClientState) bool {
	if m.forceFallback || state == nil || state.client == nil || state.closing || state.stopped || state.workspacePull.failed ||
		!m.settings.Diagnostics || m.settings.ProjectCheckMode() == setting.ProjectCheckOff {
		return false
	}
	client, ok := state.client.(lspWorkspaceDiagnosticsClient)
	return ok && client.WorkspaceDiagnostics()
}

func (m *Manager) workspacePullPinnedLocked(state *lspClientState) bool {
	return m.workspacePullLocked(state) && (!state.workspacePull.attempted || state.workspacePull.active ||
		state.workspacePull.observed != state.workspacePull.completed)
}

// tickWorkspacePullLocked starts the loop for each server that covers the
// project through workspace diagnostics and stops loops that may not run.
func (m *Manager) tickWorkspacePullLocked() {
	for key, state := range m.states {
		wanted := state.status == insight.LSPConnected && m.projectCheckAllowedLocked() && m.workspacePullLocked(state)
		switch {
		case !wanted && state.workspacePull.cancel != nil && state.workspacePull.ctx.Err() == nil:
			state.workspacePull.cancel()
			// The loop releases its slot on return, before a replacement starts.
			if m.projectCheckAllowedLocked() && !state.closing && !state.stopped {
				m.requestProjectCheckLocked()
			}
		case wanted && state.workspacePull.cancel == nil:
			// Late registration can arrive during fallback for this root. End
			// that pass without turning borrowed views into failed checks. Its
			// retained answers still count when the other roots resume.
			if m.checkRunning && m.checkTargets[key] > 0 {
				m.cancelProjectCheckLocked()
				continue
			}
			// Reconcile sends the queued didClose before trying again. If the
			// first workspace report arrives before then, it can be ignored as
			// an open-file report and never be sent again on the live request.
			if slices.ContainsFunc(m.closedDocuments, func(doc lspClosedDocument) bool { return doc.client == state.client }) {
				continue
			}
			ctx, cancel := context.WithCancel(context.Background())
			state.workspacePull.ctx, state.workspacePull.cancel = ctx, cancel
			state.workspacePull.wake = make(chan struct{}, 1)
			m.workspacePulls.Add(1)
			go m.runWorkspacePull(ctx, key, state, state.client.(lspWorkspaceDiagnosticsClient), m.settingsGeneration, state.workspacePull.wake)
		}
	}
}

func (m *Manager) runWorkspacePull(ctx context.Context, key string, state *lspClientState, client lspWorkspaceDiagnosticsClient, generation uint64, wake <-chan struct{}) {
	defer m.workspacePulls.Done()
	defer func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if state.workspacePull.ctx == ctx {
			state.workspacePull.cancel()
			state.workspacePull.ctx, state.workspacePull.cancel = nil, nil
			if !m.closed && m.states[key] == state {
				if !m.workspacePullLocked(state) && m.projectCheckAllowedLocked() {
					m.requestProjectCheckLocked()
				} else {
					m.signalLocked()
				}
			}
		}
	}()
	errorsInRow := 0
	for {
		if !m.awaitWorkspacePullTurn(ctx, key, state, generation) {
			return
		}
		m.mu.Lock()
		if ctx.Err() != nil || m.states[key] != state || state.workspacePull.ctx != ctx || state.closing {
			m.mu.Unlock()
			return
		}
		if state.workspacePull.delivery != 0 {
			m.mu.Unlock()
			continue
		}
		delivered := state.workspacePull.delivered
		deadline, stop := context.WithTimeout(ctx, workspacePullDeadline)
		request, cancel := context.WithCancelCause(deadline)
		state.workspacePull.active, state.workspacePull.requested, state.workspacePull.cancelRequest = true, delivered, cancel
		m.mu.Unlock()
		err := client.PullWorkspaceDiagnostics(request)
		if cause := context.Cause(request); cause != nil {
			err = cause
		}
		cancel(nil)
		stop()
		m.mu.Lock()
		state.workspacePull.active, state.workspacePull.cancelRequest = false, nil
		if ctx.Err() == nil && state.workspacePull.ctx == ctx && !errors.Is(err, lspclient.ErrWorkspacePullRefresh) {
			state.workspacePull.attempted = true
		}
		if err == nil && ctx.Err() == nil && state.workspacePull.ctx == ctx {
			state.workspacePull.completed = delivered
		}
		if !m.closed {
			m.signalLocked()
		}
		m.mu.Unlock()
		if ctx.Err() != nil {
			return
		}
		rest := workspacePullRest
		switch {
		case errors.Is(err, lspclient.ErrWorkspacePullRefresh):
			errorsInRow, rest = 0, 0
		case err != nil:
			errorsInRow++
			if m.logger != nil {
				m.logger.Warn("lsp", "workspace diagnostics failed", "server", state.cmd, "error", err.Error())
			}
			if errorsInRow >= workspacePullErrorLimit {
				m.mu.Lock()
				if ctx.Err() == nil && m.states[key] == state && state.workspacePull.ctx == ctx {
					// The closed-file check covers the server from now on.
					state.workspacePull.failed = true
					m.bumpVersionLocked()
					m.requestProjectCheckLocked()
				}
				m.mu.Unlock()
				return
			}
		default:
			errorsInRow = 0
		}
		timer := time.NewTimer(rest)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-wake:
			timer.Stop()
		case <-timer.C:
		}
	}
}

// awaitWorkspacePullTurn waits until the closed-file gate lets the server's
// workspace request start. It reports false when the loop must end.
func (m *Manager) awaitWorkspacePullTurn(ctx context.Context, key string, state *lspClientState, generation uint64) bool {
	for {
		// The probe reads the system; never under the manager lock.
		load := m.loadSample()
		m.mu.Lock()
		if ctx.Err() != nil || m.states[key] != state || generation != m.settingsGeneration ||
			!m.projectCheckAllowedLocked() || !m.workspacePullLocked(state) {
			m.mu.Unlock()
			return false
		}
		pull := &state.workspacePull
		urgent := pull.delivered != pull.completed
		wait := m.projectCheckWaitLocked(key, load, urgent)
		measuring := load.Warming && wait == "" && !m.checkAlwaysLocked() && !urgent
		delivering := pull.delivery != 0
		wake := pull.wake
		m.mu.Unlock()
		if !delivering && wait == "" && !measuring {
			return true
		}
		timer := time.NewTimer(projectCheckPoll)
		select {
		case <-ctx.Done():
			timer.Stop()
			return false
		case <-wake:
			timer.Stop()
		case <-timer.C:
		}
	}
}
