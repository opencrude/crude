package terminalruntime

import (
	"time"

	"crude/types/usertext"
)

// ProcessState says what Crude knows about the terminal child. Silence is
// output evidence, not proof that the child is stopped or hung.
type ProcessState string

// Child states distinguish actions accepted by Crude from observed exits.
const (
	ProcessRunning     ProcessState = "running"
	ProcessStopped     ProcessState = "stopped"
	ProcessTerminating ProcessState = "terminating"
	ProcessExited      ProcessState = "exited"
	ProcessKilled      ProcessState = "killed"
	ProcessUnknown     ProcessState = "unknown"
)

// ProcessObservation binds a child state to the last output and observation
// time. A quiet child can still be healthy and accept input.
type ProcessObservation struct {
	ID           string       `json:"id"`
	State        ProcessState `json:"state"`
	ObservedAt   time.Time    `json:"observed_at"`
	LastOutputAt time.Time    `json:"last_output_at"`
	Sequence     uint64       `json:"sequence"`
	ExitCode     *int         `json:"exit_code,omitempty"`
	Error        string       `json:"error,omitempty"`
}

// ProcessStatus reads the same child and output state as the mounted terminal.
func (s *Service) ProcessStatus(id string, owner Controller) (ProcessObservation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	resource, err := s.outputResourceLocked(id, owner)
	if err != nil {
		return ProcessObservation{}, err
	}
	info, ok := s.manager.Get(id)
	if !ok {
		return ProcessObservation{}, usertext.InputError("Terminal no longer exists.")
	}
	result := ProcessObservation{ID: id, State: info.ProcessState, ObservedAt: time.Now(), LastOutputAt: resource.output.last, Sequence: resource.output.sequence}
	if !info.Alive && info.ProcessState != ProcessUnknown {
		result.ExitCode = &info.ExitCode
	}
	result.Error = info.ExitErr
	return result, nil
}

// ControlProcess controls only the exact retained PTY child. It never signals
// a caller-supplied PID, and the lease is checked in the ordered input lane.
func (s *Service) ControlProcess(lease Lease, action string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	resource, err := s.controlled(lease)
	if err != nil {
		return err
	}
	if resource.command != nil {
		return ErrControl
	}
	if err := s.manager.controlProcess(lease.TerminalID, action); err != nil {
		return err
	}
	s.notify(resource)
	return nil
}

func (m *Manager) controlProcess(id, action string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	child := m.items[id]
	if child == nil || !child.alive || child.state == ProcessTerminating {
		return usertext.InputError("The terminal process is no longer available.")
	}
	native, ok := child.io.(interface{ controlProcess(string) error })
	if !ok {
		return usertext.InputError("Process control is not available for this terminal.")
	}
	var next ProcessState
	switch action {
	case "stop":
		if child.state == ProcessStopped {
			return nil
		}
		next = ProcessStopped
	case "resume":
		if child.state != ProcessStopped {
			return usertext.InputError("Crude did not stop this process.")
		}
		next = ProcessRunning
	case "kill":
		next = ProcessTerminating
	default:
		return usertext.InputError("Use stop, resume, or kill.")
	}
	if err := native.controlProcess(action); err != nil {
		return err
	}
	child.state = next
	return nil
}
