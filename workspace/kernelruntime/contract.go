package kernelruntime

import (
	"encoding/json"
	"errors"
)

// Kernel states reported in Info.State and in kernel_state events.
const (
	KernelStarting   = "starting"
	KernelIdle       = "idle"
	KernelBusy       = "busy"
	KernelRestarting = "restarting"
	KernelDead       = "dead"
)

// Run states reported in RunInfo.State and in run_state events.
const (
	RunQueued  = "queued"
	RunRunning = "running"
	RunDone    = "done"
	RunFailed  = "failed"
	RunAborted = "aborted"
)

// Synthetic event types. Every other Event.MsgType is the Jupyter msg_type of
// a message that the kernel sent on iopub, shell or stdin.
const (
	// MsgKernelState reports a kernel lifecycle change: start, restart,
	// death or shutdown. Its content is {"state", "reason", "generation"}.
	MsgKernelState = "kernel_state"
	// MsgRunState reports a run state change. Its content is {"state"} and,
	// for a finished run, the execute_reply "status".
	MsgRunState = "run_state"
	// MsgInputReply reports that a stdin prompt was answered. Its content is
	// {"value"}, without the value when the prompt was a password prompt.
	MsgInputReply = "input_reply"
)

// Errors returned by Service methods.
var (
	ErrClosed         = errors.New("the kernel service is closed")
	ErrKernelNotFound = errors.New("the kernel is not running")
	ErrSpecNotFound   = errors.New("the kernel specification is not installed")
	ErrKernelDead     = errors.New("the kernel stopped; restart it to continue")
	ErrKernelNotReady = errors.New("the kernel is starting")
	ErrNoInputRequest = errors.New("the kernel does not wait for this input")
)

// Source identifies an explicit kernel location for the workspace lifetime.
// The zero value means the installed kernels. Labels never contain credentials.
type Source struct {
	ID, Label string
	Remote    bool
}

// SourceRequest changes one location before listing kernels. An empty
// request reads the inventory without contacting any server.
type SourceRequest struct {
	Environment string
	ServerURL   string
	Refresh     string
	Forget      string
}

// Spec describes a Jupyter kernel. Launch details are private to the core.
type Spec struct {
	Source Source
	// Name is the lowercase folder name that identifies the kernel spec.
	Name        string
	DisplayName string
	Language    string
	Argv        []string
	Env         map[string]string
	// InterruptMode is "signal" (the default) or "message".
	InterruptMode string
	// ResourceDir is the folder that holds kernel.json.
	ResourceDir     string
	ProtocolVersion string
}

// LanguageInfo is the language_info of a kernel_info_reply.
type LanguageInfo struct {
	Name, Version, MIMEType, FileExtension, PygmentsLexer, CodeMirrorMode string
}

// RunInfo describes one execute request.
type RunInfo struct {
	// RunID is the msg_id of the execute_request.
	RunID        string
	CellID       string
	SourceDigest string
	// Generation is the kernel generation that owns the run.
	Generation     uint64
	State          string
	ExecutionCount int
	// FirstSeq is the sequence number of the run's first event.
	FirstSeq uint64
	// Owner is the ExecuteRequest.Owner token of the client that started
	// the run.
	Owner string
	// Writer is the token of the one client that writes the run's outputs
	// into the shared notebook document. It is the owner while the owner
	// polls for events, else the live poller with the smallest token, else
	// the owner. It is fixed when the run finishes. Clients that are not the
	// writer show the run but do not write its outputs, so two shells on one
	// kernel do not write each output twice.
	Writer string
}

// Info is a snapshot of one kernel. It never holds the connection key,
// the ports or the connection file.
type Info struct {
	ID     string
	Source Source
	// Notebook is the absolute notebook path that leases the kernel.
	Notebook     string
	Spec         string
	DisplayName  string
	Language     string
	Generation   uint64
	State        string
	Banner       string
	LanguageInfo LanguageInfo
	StartedAtMs  int64
	// Runs holds the queued and running runs and the most recent finished
	// runs, oldest first. It is bounded.
	Runs []RunInfo
	// Pending is nil unless the kernel waits for stdin.
	Pending *InputRequest
}

// InputRequest is a stdin prompt that waits for InputReply.
type InputRequest struct {
	RunID, Prompt string
	Password      bool
}

// Event is one retained kernel event.
type Event struct {
	// Seq increases by one for each event of a kernel, starting at 1.
	Seq        uint64
	Generation uint64
	RunID      string
	CellID     string
	// MsgType is the Jupyter msg_type, or one of the synthetic MsgKernelState,
	// MsgRunState and MsgInputReply types.
	MsgType string
	// Content is the Jupyter content as received, or the synthetic content.
	Content json.RawMessage
	// State is the kernel state for kernel_state and status events and the
	// run state for other events of a run.
	State          string
	ExecutionCount int
	TimeMs         int64
}

// EventsPage is the answer to Events.
type EventsPage struct {
	Events []Event
	// Next is the After value for the next call. When After is past the
	// newest event, Next is the newest sequence, so the caller resynchronizes.
	Next uint64
	// Truncated reports that events after the requested After value were
	// dropped from retention before this call.
	Truncated bool
	Info      Info
}

// StartRequest opens a kernel for a notebook.
type StartRequest struct {
	SourceID string
	// Notebook is the absolute notebook path; it is the kernel's lease owner.
	Notebook string
	// Spec is the kernel spec name.
	Spec string
	// Dir is the working directory. It defaults to the notebook folder.
	Dir string
}

// ExecuteRequest runs code in a kernel.
type ExecuteRequest struct {
	Kernel, CellID, Code, SourceDigest string
	AllowStdin                         bool
	StoreHistory                       bool
	// Owner is an opaque token of the client that starts the run. The same
	// client sends it in EventsRequest.Owner. See RunInfo.Writer.
	Owner string
}

// EventsRequest reads retained events after a sequence number.
type EventsRequest struct {
	Kernel string
	After  uint64
	// WaitMs waits up to this many milliseconds (at most 30 000) for an event
	// when none follows After.
	WaitMs int
	// Limit bounds the number of returned events (default 256, at most 4096).
	Limit int
	// Owner is the client's ExecuteRequest.Owner token. A client that sends
	// it counts as live while it polls; see RunInfo.Writer.
	Owner string
}

// CompleteReply is a complete_reply. Cursor positions count Unicode code
// points, as in Jupyter protocol 5.2 and later.
type CompleteReply struct {
	Matches                []string
	CursorStart, CursorEnd int
	Status                 string
}
