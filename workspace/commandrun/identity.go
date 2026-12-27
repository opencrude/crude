package commandrun

import (
	"errors"
	"time"

	"crude/types/command"
)

// Command status values are shared with the tool and background-jobs views.
const (
	AsyncRunning   = command.Running
	AsyncCompleted = command.Completed
	AsyncFailed    = command.Failed
	AsyncKilled    = command.Killed
)

// Info is detached evidence of a command or an admitted in-process job.
type Info struct {
	TaskID   string
	Progress command.Progress
	Handle   string
	Command  string
	CWD      string
	// LogFiles names the sources the command opted into, not readable paths.
	LogFiles  []string
	PID       int
	Status    command.Status
	StartedAt time.Time
	EndedAt   time.Time
	Duration  time.Duration
	ExitCode  int
	Error     string
	TimedOut  bool
	// Stopping means that a stop was accepted and the end is not confirmed yet.
	Stopping  bool
	Uncertain bool
	// OutputBytes is the complete number of raw stdout+stderr bytes retained
	// under Handle at the instant this snapshot was taken.
	OutputBytes int
	// Captured once at settlement for durable human audit, without advancing
	// either model output cursor. Never included in ordinary status snapshots.
	SettledOutput *command.Result
}

// Ref identifies an exact job within one command owner.
type Ref struct {
	TaskID    string
	Handle    string
	PID       int
	StartedAt time.Time
}

var (
	// ErrAsyncCommandNotFound means this owner does not retain the requested handle.
	ErrAsyncCommandNotFound = errors.New("async command not found")
	// ErrAsyncCommandNotRunning means the exact job has already settled or is not stoppable.
	ErrAsyncCommandNotRunning = errors.New("async command is no longer running")
	// ErrAsyncCommandReplaced means the handle belongs to a different job.
	ErrAsyncCommandReplaced = errors.New("async command identity no longer matches")
)

// Ref returns the immutable identity for subsequent reads and stop requests.
func (info Info) Ref() Ref {
	return Ref{TaskID: info.TaskID, Handle: info.Handle, PID: info.PID, StartedAt: info.StartedAt}
}

// ExecutionID is the immutable identity shared by job controls and the transcript.
func (ref Ref) ExecutionID() string { return command.JobID(ref.TaskID, ref.PID, ref.StartedAt) }

func (ref Ref) matches(info Info) bool {
	return ref.Handle == info.Handle && ref.TaskID == info.TaskID && ref.PID == info.PID && ref.StartedAt.Equal(info.StartedAt) && ref.ExecutionID() != ""
}

// HasExitCode distinguishes a process exit from completion of an in-process job.
func (info Info) HasExitCode() bool {
	return info.TaskID == "" && (info.Status == AsyncCompleted || info.Status == AsyncFailed)
}

func (info *Info) computeDuration() {
	if info.Status == AsyncRunning {
		info.Duration = time.Since(info.StartedAt)
	} else {
		info.Duration = info.EndedAt.Sub(info.StartedAt)
	}
}
