// Package commandrun launches and owns commands, interactive sessions, and retained job output.
package commandrun

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"crude/internal/elevation"
	"crude/internal/logger"
	"crude/internal/network"
	"crude/types/command"
)

// Manager owns process admission, retained job identity and captured output for one session.
type Manager struct {
	mu               sync.Mutex
	commands         map[string]*asyncCmdState
	tasks            map[string]*asyncCmdState // admitted in-process work, including before promotion
	processes        map[*asyncCmdState]bool   // independent of promotion and handle cleanup
	captures         captureStore
	reserved         map[string]bool
	autoCounter      int
	closing          bool
	grant            elevation.Grant
	rightsGeneration uint64
	rightsOwner      string
	accessAccounts   map[string]bool
	accessPrompt     *accessPrompt
	tempDir          string
	shell            func() command.Shell
	route            *network.Route
	startWg          sync.WaitGroup
	logger           *logger.Logger
	// settleObserver reports tracked commands' terminal states to their owner.
	settleObserver func(Info)
	settlements    []*asyncCmdState // nil when no publisher owns the queue
	stopWait       time.Duration    // tests shorten the wait for a stop
}

// New creates an empty command manager.
func New() *Manager {
	return &Manager{
		commands: make(map[string]*asyncCmdState),
		reserved: make(map[string]bool),
	}
}

// NewWithLogger creates an empty command manager that reports lifecycle events to lg.
func NewWithLogger(lg *logger.Logger) *Manager {
	return &Manager{
		commands: make(map[string]*asyncCmdState),
		reserved: make(map[string]bool),
		logger:   lg,
	}
}

// SetTempDir configures the cross-platform transient directory advertised to
// agents and inherited by their commands as CRUDE_TEMP_DIR.
func (m *Manager) SetTempDir(dir string) error {
	if strings.TrimSpace(dir) == "" {
		return errors.New("command temp directory is empty")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("create command temp directory: %w", err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.commands) > 0 || len(m.reserved) > 0 {
		return errors.New("cannot change command temp directory after commands started")
	}
	m.tempDir = dir
	return nil
}

// TempDir returns the configured host scratch directory, or the system default when empty.
func (m *Manager) TempDir() string {
	if m == nil {
		return ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.tempDir
}

// Check returns the current evidence for a retained handle.
func (m *Manager) Check(handle string) (*Info, bool) {
	m.mu.Lock()
	state, ok := m.commands[handle]
	m.mu.Unlock()
	if !ok {
		if m.logger != nil {
			m.logger.Debug("ASYNC", "check_not_found", "handle", handle)
		}
		return nil, false
	}
	state.mu.Lock()
	info := state.snapshotInfo()
	state.mu.Unlock()
	state.outputMu.Lock()
	info.OutputBytes = state.captureLocked().size
	state.outputMu.Unlock()
	info.computeDuration()
	if m.logger != nil {
		m.logger.Debug("ASYNC", "check", "handle", handle, "status", info.Status, "pid", info.PID)
	}
	return &info, true
}

// List returns detached evidence for all retained handles.
func (m *Manager) List() []Info {
	m.mu.Lock()
	defer m.mu.Unlock()
	list := make([]Info, 0, len(m.commands))
	for _, state := range m.commands {
		state.mu.Lock()
		info := state.snapshotInfo()
		state.mu.Unlock()
		state.outputMu.Lock()
		info.OutputBytes = state.captureLocked().size
		state.outputMu.Unlock()
		info.computeDuration()
		list = append(list, info)
	}
	return list
}

// Cleanup forgets the retained handle and wakes any readers waiting on it.
func (m *Manager) Cleanup(handle string) {
	m.mu.Lock()
	state := m.commands[handle]
	if state != nil {
		state.signalOutput()
		if m.logger != nil {
			m.logger.Debug("ASYNC", "cleanup", "handle", handle)
		}
		delete(m.commands, handle)
	}
	m.mu.Unlock()
	if state != nil {
		state.logs.close()
		state.releaseCapture()
	}
}

func (m *Manager) ownProcessLocked(state *asyncCmdState) {
	if m.processes == nil {
		m.processes = make(map[*asyncCmdState]bool)
	}
	m.processes[state] = true
}

func (m *Manager) finishProcess(state *asyncCmdState) {
	state.cancel()
	// The command inventory needs its identity and captured bytes, not a
	// copy of the launch environment and process tree for every past job.
	state.mu.Lock()
	state.cmd, state.tree, state.cleanup = nil, nil, nil
	if state.overdue != nil {
		state.overdue.Stop()
	}
	state.mu.Unlock()
	m.mu.Lock()
	delete(m.processes, state)
	close(state.done)
	m.mu.Unlock()
	m.notifySettled(state)
}

// NextAutoHandle allocates the next manager-unique handle for a command
// promoted out of synchronous execution. Handles are never reused, so a
// promoted command stays addressable for the lifetime of the manager.
func (m *Manager) NextAutoHandle() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.nextAutoHandleLocked()
}

func (m *Manager) nextAutoHandleLocked() string {
	for {
		m.autoCounter++
		handle := fmt.Sprintf("auto-%d", m.autoCounter)
		if _, ok := m.commands[handle]; ok {
			continue
		}
		if m.reserved[handle] {
			continue
		}
		return handle
	}
}

// Running reports whether a tracked command is still running.
func (m *Manager) Running() bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	states := make([]*asyncCmdState, 0, len(m.commands))
	for _, state := range m.commands {
		states = append(states, state)
	}
	m.mu.Unlock()
	for _, state := range states {
		state.mu.Lock()
		running := state.info.Status == AsyncRunning
		state.mu.Unlock()
		if running {
			return true
		}
	}
	return false
}

// CloseAndWait prevents command processes from surviving their owning session.
func (m *Manager) CloseAndWait() {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.closing = true
	grant := m.replaceAccessLocked(nil)
	m.settlements = nil
	m.mu.Unlock()
	if grant != nil {
		_ = grant.Close()
	}
	m.startWg.Wait()
	m.mu.Lock()
	states := make(map[*asyncCmdState]bool, len(m.commands))
	for _, state := range m.commands {
		states[state] = true
	}
	for _, state := range m.tasks {
		states[state] = true
	}
	for state := range m.processes {
		states[state] = true
	}
	m.mu.Unlock()
	for state := range states {
		state.killGroup()
	}
	for state := range states {
		<-state.done
		state.logs.close()
	}
	m.captures.close()
}
