package coreprotocol

import (
	"time"

	captypes "crude/types/capability"
)

// A session starts on the first stream of a carrier (class control): the
// client sends Hello, the core answers Welcome and keeps the stream open for
// the carrier's lifetime. Closing it cleanly ends the session; losing the
// carrier keeps the session for its grace period so any carrier can resume it.
//
// Hello and Welcome both begin with the frozen pair [Schema, Build]. Every other
// field may change between builds; those two positions never move, so any two
// builds can read each other's identity (HandshakeIdentity) and report a typed
// mismatch instead of a tuple decode error.
type Hello struct {
	// Schema must equal the core's exactly; any difference is a different
	// protocol and is refused before application traffic.
	Schema string `json:"schema"`
	// Build is the exact source cohort, independent of native executable bytes.
	// Both Schema and Build must match before any application traffic.
	Build    string `json:"build"`
	ClientID string `json:"client_id"`
	// Resume continues an existing session; nil starts a new one.
	Resume *SessionResume `json:"resume,omitempty"`
	// DataUpdate asks only for the progress of the core's data update. It
	// never starts a session.
	DataUpdate *DataUpdateRequest `json:"data_update,omitempty"`
	// Device can only narrow an OS-authenticated local connection to the
	// authority of one paired device: the browser shell that the core hosts
	// for that device. The core checks the device and refuses it on any other
	// carrier.
	Device string `json:"device,omitempty"`
}

type SessionResume struct {
	SessionID string `json:"session_id"`
	Secret    string `json:"secret"`
}

type Welcome struct {
	// Schema and Build are the frozen identity prefix; see Hello.
	Schema string `json:"schema"`
	Build  string `json:"build"`
	// Owner is the session identity. It stays the same across resumes, so
	// leases and attachments survive carrier loss within the grace period.
	Owner     Owner         `json:"owner"`
	SessionID string        `json:"session_id"`
	Secret    string        `json:"secret"`
	Resumed   bool          `json:"resumed"`
	Grace     time.Duration `json:"grace"`
	Fault     *Fault        `json:"fault,omitempty"`
	// LocalHost is immutable admission provenance, not a carrier guess.
	// Paired-device sessions never gain local host administration when they resume.
	LocalHost bool `json:"local_host"`
	// CoreBuildID is the actual native core image, not the source cohort
	// agreed above and not an assumption about the attaching shell image.
	CoreBuildID string `json:"core_build_id"`
	// CoreVersion is the core binary's own version label, for display only.
	CoreVersion string `json:"core_version"`
	// ComputerName is what the computer of the core calls itself. A shell
	// names a new connection after it.
	ComputerName string `json:"computer_name,omitempty"`
	// CoreStartedAt is when this core process started serving. Shells show
	// it as core uptime; a resume always reaches the same process.
	CoreStartedAt time.Time `json:"core_started_at"`
	// CoreTime is the core's clock when it sent this message. The clock of a
	// phone can be minutes away from it, and all times in the state are the
	// core's.
	CoreTime time.Time `json:"core_time"`
	// DataUpdate is the progress of the core's data update: on a
	// FaultCoreUpdating refusal and on each message a watcher receives.
	DataUpdate *DataUpdate `json:"data_update,omitempty"`
}

// SessionEnd is the core's last message on the control stream: the session
// is over (the core is shutting down or replaced it) and cannot be resumed.
type SessionEnd struct {
	Reason string `json:"reason"`
}

// SessionDrainTimeout preserves the one-second local budget and allows two
// measured round trips for the close exchange and transport recovery. Cap
// the extra time: a missing receipt must not hold shutdown indefinitely.
func SessionDrainTimeout(rtt time.Duration) time.Duration {
	return time.Second + 2*min(max(rtt, 0), 2*time.Second)
}

// ReleaseCommands tells the core that this session no longer awaits the named
// commands' results. The core forgets a completed result at once and an
// in-flight one when it completes; the work itself is not cancelled. The core
// answers on the command stream but never retains this request, so it is
// admitted even when every retained-result slot is occupied.
const ReleaseCommands = "session.release_commands"

// CommandRetainsResult separates commands from idempotent session cleanup.
// Cancellation and release must remain available when the result window is full.
func CommandRetainsResult(method string) bool {
	return method != CancelRequest && method != ReleaseCommands
}

// ReleaseCommandsMax bounds one release request.
const ReleaseCommandsMax = 256

// The retained-command limits are the core's
// per-session capacity for commands whose results it retains. A client keeps
// its own unreleased commands within this window, so a burst over a slow link
// waits for a slot instead of being refused as busy.
const (
	SessionRetainedCommands     = 16
	SessionRetainedPrompts      = 128
	SessionRetainedCommandBytes = 128 << 20
)

type ReleaseCommandsRequest struct {
	Commands []CommandIdentity `json:"commands"`
}

// CommandIdentity names one command by its method and request identity.
type CommandIdentity struct {
	Method string `json:"method"`
	ID     string `json:"id"`
}

// StreamKind is the role of a stream, named by its first message.
type StreamKind uint8

const (
	// StreamCommand carries one request and its reply.
	StreamCommand StreamKind = 1
	// StreamTopic carries a subscription: snapshot, then ordered updates.
	StreamTopic StreamKind = 2
	// StreamInput carries ordered, unreplied input under a lease.
	StreamInput StreamKind = 3
	// StreamBulk carries credit-controlled digest-verified chunks.
	StreamBulk StreamKind = 4
	// StreamLive carries one live exchange: the shell's opening value, then
	// values in both directions until either side closes. Nothing is retained
	// or resumed; a lost carrier ends the exchange.
	StreamLive StreamKind = 5
)

// Open is the first message on every stream after the control stream. A
// command's request value follows Open in the same message.
type Open struct {
	Kind        StreamKind `json:"kind"`
	ID          string     `json:"id,omitempty"`
	WorkspaceID string     `json:"workspace_id,omitempty"`
	Method      string     `json:"method,omitempty"`
	Topic       string     `json:"topic,omitempty"`
	Key         string     `json:"key,omitempty"`
	// Since is the last sequence the client applied, when resuming a topic or
	// an input stream; zero asks for a snapshot or a fresh stream.
	Since             uint64 `json:"since,omitempty"`
	DisplayIntervalNS int64  `json:"display_interval_ns,omitempty"`
}

// Reply is a command stream message: zero or more progress notes, then one
// final reply whose result value follows it in the same message.
type Reply struct {
	Progress string `json:"progress,omitempty"`
	// Admitted fences exact request cancellation: Dispatch has synchronously
	// enqueued the original request before this note is published.
	Admitted bool   `json:"admitted,omitempty"`
	Final    bool   `json:"final,omitempty"`
	Revision uint64 `json:"revision,omitempty"`
	Fault    *Fault `json:"fault,omitempty"`
}

// TopicHeader precedes every topic value. Reset marks a full snapshot that
// replaces the subscriber's replica; it follows a subscribe, a resume whose
// gap the journal no longer covers, or a journal overrun.
type TopicHeader struct {
	Seq   uint64 `json:"seq"`
	Reset bool   `json:"reset,omitempty"`
}

// TopicAck travels client to core on a topic stream. Paced topics send the
// next update only after recent ones were applied, so a slow viewer receives
// fewer, newer states instead of a backlog.
type TopicAck struct {
	Seq               uint64 `json:"seq"`
	DisplayIntervalNS int64  `json:"display_interval_ns,omitempty"`
}

// Topic names.
const (
	// TopicSession delivers core-initiated requests to this session
	// (shell control, capability host requests and private clipboard offers).
	TopicSession = "session"
	// TopicWorkspace delivers one attached workspace's state and events.
	TopicWorkspace = "workspace"
	// TopicTerminal delivers one terminal's grid frames (Key = terminal ID).
	TopicTerminal = "terminal"
	// TopicTerminalInput is the input stream for one terminal.
	TopicTerminalInput = "terminal.input"
)

// SessionEvent is one core-initiated request for this session.
type SessionEvent struct {
	WorkspaceID       string                `json:"workspace_id"`
	Control           *ControlEnvelope      `json:"control,omitempty"`
	CapabilityHost    *captypes.HostRequest `json:"capability_host,omitempty"`
	TerminalClipboard *TerminalClipboard    `json:"terminal_clipboard,omitempty"`
}

// TerminalClipboard is an explicit copy offer to the exact terminal controller,
// never a workspace invalidation or an automatic desktop clipboard write.
type TerminalClipboard struct {
	TerminalID string   `json:"terminal_id"`
	Generation uint64   `json:"generation"`
	Clipboard  [][]byte `json:"clipboard"`
}

const SessionPrivateMaxOutstanding = 16
const SessionPrivateMaxBytes = 1 << 20
