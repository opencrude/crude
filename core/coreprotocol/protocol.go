package coreprotocol

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"

	"crude/internal/damagedsession"
	"crude/workspace/agentstate"
	"crude/workspace/transcript"

	"crude/workspace/terminalruntime"

	"crude/agent/session"
	"crude/agent/sessiondb"
	"crude/types/attachment"
	"crude/types/insight"
	"crude/types/setting"
	"crude/types/usertext"
	"crude/workspace"
	"crude/workspace/localhistory"
)

const (
	Attach       = "workspace.attach"
	Detach       = "workspace.detach"
	Snapshot     = "workspace.snapshot"
	AgentChanges = "agent.changes"
	NewSession   = "session.create"
	// SessionIncognito changes privacy only for a new empty session.
	SessionIncognito = "session.incognito"
	// AgentRename changes a name, never the ID used to route work.
	AgentRename = "agent.rename"
	// SessionPin sets the workspace registry pin without opening the session.
	SessionPin  = "session.pin"
	OpenSession = "session.open"
	// ForkSession copies an open session (SessionID) into a new one and opens it.
	ForkSession = "session.fork"
	// EnsureSession returns the workspace's one Errand session, reopening the
	// remembered one or creating it on first use. It never submits input.
	EnsureSession  = "session.ensure"
	ListSessions   = "session.list"
	SubmitInput    = "agent.submit"
	SteerInput     = "agent.steer"
	Decide         = "agent.decide"
	CancelAgent    = "agent.cancel"
	TerminateAgent = "agent.terminate"
	// CloseUnusedAgent never cancels work. Only the creating window can
	// retire an untouched root that has not been shared with another client.
	CloseUnusedAgent = "agent.close_unused"
	GetReceipt       = "request.receipt"
	// SessionSnapshots returns the session set without agent transcripts.
	SessionSnapshots = "session.snapshots"
)

// Owner fences an attachment, not the selected tab in a shell. Epoch changes
// whenever that client establishes a new connection to a retained core.
type Owner struct {
	ClientID string `json:"client_id"`
	Epoch    uint64 `json:"epoch"`
}

// Request is one admitted command. Payload is the request value's encoding.
type Request struct {
	ID          string `json:"id"`
	Owner       Owner  `json:"owner"`
	WorkspaceID string `json:"workspace_id,omitempty"`
	Method      string `json:"method"`
	Payload     []byte `json:"payload"`
	// JSON marks a payload that is JSON text: a request the core built from a
	// semantic control document. It never crosses the wire.
	JSON bool `json:"-"`
}

// OtherBuild reports a core and a client of different builds. A new attempt
// cannot help.
func OtherBuild(err error) bool {
	var fault *Fault
	return errors.As(err, &fault) && (fault.Code == "schema_mismatch" || fault.Code == "build_mismatch")
}

type Fault struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	// Reason is what the person reads: why it failed and what to do. It is
	// empty when Crude has only diagnostic text.
	Reason string `json:"reason,omitempty"`
}

// NewFault keeps both sides of err: its text for the log and its reason for
// the person. code is empty for a failure that travels inside a result.
func NewFault(code string, err error) *Fault {
	return &Fault{Code: code, Message: err.Error(), Reason: usertext.Reason(err)}
}

// Error is the diagnostic text. The failure inside a result has no code.
func (f *Fault) Error() string {
	if f.Code == "" {
		return f.Message
	}
	return f.Code + ": " + f.Message
}

// UserText returns the reason of the failure, never the message: that is
// diagnostic text and can contain output from other tools. Some codes explain
// themselves.
func (f *Fault) UserText() string {
	switch f.Code {
	case "busy", "workspace_busy":
		return cmp.Or(f.Reason, "Crude is busy with another request.")
	case "closed":
		return "Crude is closing."
	case "detached", "not_attached":
		return "This window is no longer connected to the workspace. Open the workspace again."
	case "outcome_uncertain":
		return "Crude cannot tell if it finished. Check the result before you try again."
	case FaultDiskFull:
		return usertext.DiskFull
	case FaultFileNotFound:
		return "Crude cannot find the file."
	case FaultSessionDamaged:
		return damagedsession.Err.UserText()
	case FaultBackupUnavailable:
		return localhistory.ErrBackupUnavailable.UserText()
	case FaultFolderIdentity:
		return workspace.ErrFolderIdentity.UserText()
	case FaultSignatureHelpUnsupported:
		return insight.ErrSignatureHelpUnsupported.UserText()
	}
	return f.Reason
}

const FaultFileNotFound = "file_not_found"

// FaultProxyCheck carries the user-facing result of a proxy test that failed.
const FaultProxyCheck = "proxy_check_failed"

// FaultSignIn carries the reason of the account service or of the network.
const FaultSignIn = "sign_in_failed"

// FaultFolderIdentity means Trust could not be bound to the workspace folder.
const FaultFolderIdentity = "folder_identity"

// FaultOpenFile carries a user-facing reason from the document owner.
const FaultOpenFile = "open_file_failed"

// FaultFileTooLarge distinguishes a paged open from capacity and access failures.
const FaultFileTooLarge = "file_too_large"

// FaultFileNotEditable identifies an existing file that the text editor cannot load.
const FaultFileNotEditable = "file_not_editable"

// FaultPlanReviewRefused carries a user-facing refusal from the plan review owner.
const FaultPlanReviewRefused = "plan_review_refused"

// FaultSessionDamaged identifies a session family isolated by the startup survey.
const FaultSessionDamaged = "session_damaged"

// FaultSessionClearRefused carries only the clear owner's safe instructions.
const FaultSessionClearRefused = "session_clear_refused"

// FaultBackupUnavailable means Crude refused the operation before changing files.
const FaultBackupUnavailable = "backup_unavailable"

// FaultSignatureHelpUnsupported means the server does not offer parameter information.
const FaultSignatureHelpUnsupported = "signature_help_unsupported"

// Is preserves the domain reason for recognized faults across the connection.
func (f *Fault) Is(target error) bool {
	switch f.Code {
	case FaultFileNotFound:
		return target == fs.ErrNotExist
	case FaultSignatureHelpUnsupported:
		return target == insight.ErrSignatureHelpUnsupported
	case FaultBackupUnavailable:
		return target == localhistory.ErrBackupUnavailable
	case FaultFolderIdentity:
		return target == workspace.ErrFolderIdentity
	default:
		return false
	}
}

// FaultDocumentConflict reports that a document's file changed on disk while
// its text was unsaved. The document stays unchanged; a reload resolves it.
const FaultDocumentConflict = "document_conflict"

// FaultDiskFull means the host ran out of disk space. Message retains the diagnostic.
const FaultDiskFull = "disk_full"

// FaultSavePermission reports a refused, uncommitted manual save.
const FaultSavePermission = "save_permission"

// FaultTerminalControl reports that the caller does not hold a terminal's
// input control lease, for example because another window holds it.
const FaultTerminalControl = "terminal_control"

// Response is one command's outcome. Payload is the result value's encoding.
type Response struct {
	ID       string `json:"id"`
	Revision uint64 `json:"revision,omitempty"`
	Payload  []byte `json:"payload,omitempty"`
	Error    *Fault `json:"error,omitempty"`
	// Value is the typed result inside the core, for consumers that render it
	// in another form (semantic control output). It never crosses the wire.
	Value any `json:"-"`
}

// Receipt preserves uncertainty rather than retrying an effect after a lost
// response or core crash. Completed outcomes are immutable by request identity.
type Receipt struct {
	ClientID    string    `json:"client_id"`
	RequestID   string    `json:"request_id"`
	WorkspaceID string    `json:"workspace_id"`
	Method      string    `json:"method"`
	State       string    `json:"state"` // pending, completed, or uncertain
	Response    Response  `json:"response"`
	CreatedAt   time.Time `json:"created_at"`
}

const (
	MaxAttachEnvironmentEntries = 4096
	MaxAttachEnvironmentBytes   = 1 << 20
)

// EntryIntent distinguishes an explicit selection from startup in the current directory.
type EntryIntent struct {
	Explicit bool `json:"explicit,omitempty"`
	FileOnly bool `json:"file_only,omitempty"`
}

type AttachRequest struct {
	Entry EntryIntent `json:"entry"`
	Root  string      `json:"root"`
	// Environment is the same-host shell's initialized environment. Nil means
	// absent; an empty, non-nil slice is an explicitly empty environment. Only
	// authenticated local IPC may supply it. The core keeps it in memory for
	// new terminals, never in settings, receipts or diagnostic output.
	Environment []string `json:"environment,omitempty"`
}

// ValidateEnvironment bounds shell input without exposing variable names or
// values in errors. Byte accounting includes each entry's terminating NUL.
func (r AttachRequest) ValidateEnvironment() error {
	if len(r.Environment) > MaxAttachEnvironmentEntries {
		return fmt.Errorf("could not open the project; the shell environment has more than %d entries; remove unused variables and try again", MaxAttachEnvironmentEntries)
	}
	remaining := MaxAttachEnvironmentBytes
	for _, entry := range r.Environment {
		if len(entry) >= remaining {
			return errors.New("could not open the project; the shell environment is larger than 1 MiB; remove unused variables and try again")
		}
		remaining -= len(entry) + 1
		// Windows also supplies drive-directory entries such as =C:=C:\work.
		if len(entry) < 2 || !strings.Contains(entry[1:], "=") || strings.ContainsRune(entry, 0) {
			return errors.New("could not open the project; a shell environment entry is not valid; use NAME=value entries without NUL bytes")
		}
	}
	return nil
}

type AttachResult struct {
	WorkspaceID string            `json:"workspace_id"`
	Epoch       uint64            `json:"epoch"`
	Revision    uint64            `json:"revision"`
	View        WorkspaceSnapshot `json:"view"`
	// Topic is the last publication of the workspace topic that View contains.
	// A shell follows the topic from there; zero asks for a new snapshot.
	Topic uint64 `json:"topic"`
}

type SessionSnapshot struct {
	Incognito  bool                  `json:"incognito,omitempty"`
	Creator    Owner                 `json:"creator,omitzero"`
	ID         string                `json:"id"`
	AgentID    string                `json:"agent_id"`
	CreatedAt  time.Time             `json:"created_at"`
	Settings   SessionSettings       `json:"settings"`
	References []sessiondb.Reference `json:"references"`
	// Full is the complete redacted settings set with its revision; nil when
	// the session's runtime is not open.
	Full *SessionSettingsResult `json:"full,omitempty"`
	// ConnectionIssue explains a missing or removed connection; the transcript
	// stays readable while a shell offers explicit repair.
	ConnectionIssue string `json:"connection_issue,omitempty"`
	// HistoryBefore is the boundary of the initial archived chat page.
	HistoryBefore *sessiondb.TranscriptCursor `json:"history_before,omitempty"`
}

// WorkspaceSnapshot intentionally excludes services and credentials. It is a
// boundary snapshot, never a per-frame or per-token export.
type WorkspaceSnapshot struct {
	ID        string                `json:"id"`
	Root      string                `json:"root"`
	Username  string                `json:"username"`
	StartedAt time.Time             `json:"started_at"`
	Revision  uint64                `json:"revision"`
	Agents    []agentstate.Snapshot `json:"agents"`
	Sessions  []SessionSnapshot     `json:"sessions"`
	Settings  ShellSettings         `json:"settings"`
}

// Only display preferences and connection identifiers belong in unsolicited
// snapshots. Editable secret-bearing entities need their own explicit contract.
type ShellSettings struct {
	Theme  setting.Theme  `json:"theme"`
	Editor setting.Editor `json:"editor"`
	UI     setting.UI     `json:"ui"`
}

type SessionSettings struct {
	MainAgent      string `json:"main_agent"`
	Model          string `json:"model"`
	ProviderID     string `json:"provider_id"`
	AccountID      string `json:"account_id"`
	ThinkingEffort string `json:"thinking_effort"`
	MultiAgent     *bool  `json:"multi_agent,omitempty"`
}

// Change is actor-local publication intent. Workspace and independent state
// topics own replication; no Change invalidations cross the session stream.
type Change struct {
	WorkspaceID  string   `json:"workspace_id"`
	BaseRevision uint64   `json:"base_revision"`
	Revision     uint64   `json:"revision"`
	Agents       []string `json:"agents,omitempty"`
	// Reductions are the accepted semantic reductions, in admission order. Every
	// attached shell presents the same effects; none re-runs the reducer.
	Reductions []workspace.AgentReduction `json:"reductions,omitempty"`
	// Notices are typed service notices outside the semantic reducer.
	Notices []workspace.AgentNotice `json:"notices,omitempty"`
	// Status reports that the workspace status center changed.
	Status bool `json:"status,omitempty"`
	// Settings reports changed application settings, overrides or accounts.
	Settings bool `json:"settings,omitempty"`
	// Sessions reports a changed session set or session settings.
	Sessions bool `json:"sessions,omitempty"`
	// LSP announces a new diagnostic, outline or server-health projection.
	LSP bool `json:"lsp,omitempty"`
	// Documents advertises changed live text or savepoints, never client cursors.
	Documents       []string                    `json:"documents,omitempty"`
	Files           []FileChange                `json:"files,omitempty"`
	Terminals       []string                    `json:"terminals,omitempty"`
	TerminalEffects *terminalruntime.EffectsMsg `json:"terminal_effects,omitempty"`
}

// Session clear previews and applies the same exact selection for shells and controls.
const (
	SessionClearPreview = "session.clear-preview"
	SessionClearApply   = "session.clear"
)

// SessionClearRequest names the session to review or apply with its preview token.
type SessionClearRequest struct {
	SessionID string `json:"session_id"`
	Token     string `json:"token,omitempty"`
}

// SessionClearPlan describes the reviewed session and which data will be kept.
type SessionClearPlan struct {
	SessionID string               `json:"session_id"`
	Label     string               `json:"label"`
	Token     string               `json:"token"`
	Keep      setting.SessionClear `json:"keep"`
	Incognito bool                 `json:"incognito,omitempty"`
}

// AgentRenameRequest targets the root of SessionID unless ChildID is set.
type AgentRenameRequest struct {
	SessionID string `json:"session_id"`
	ChildID   string `json:"child_id,omitempty"`
	Previous  string `json:"previous"`
	Name      string `json:"name"`
}

// SessionPinRequest sets an absolute pin state, not a toggle.
type SessionPinRequest struct {
	SessionID string `json:"session_id"`
	Pinned    bool   `json:"pinned"`
}

// IncognitoRequest sets an explicit state so stale input cannot invert it.
type IncognitoRequest struct {
	SessionID string `json:"session_id"`
	Enabled   bool   `json:"enabled"`
}

type SessionRequest struct {
	SessionID string `json:"session_id"`
}
type AgentRequest struct {
	AgentID    string `json:"agent_id"`
	Generation uint64 `json:"generation"`
	// Manual compaction is independent of the last model turn. Stop must name
	// its exact operation so delayed cancellation cannot stop its replacement.
	OperationID string `json:"operation_id,omitempty"`
}
type InputRequest struct {
	AgentID         string              `json:"agent_id"`
	Text            string              `json:"text"`
	ReferenceIDs    []string            `json:"reference_ids,omitempty"`
	AttachmentSpans []attachment.Target `json:"attachment_spans,omitempty"`
	ActivePaths     []string            `json:"active_paths,omitempty"`
	DraftRevision   uint64              `json:"draft_revision"`
	// DisplayText and ContextParts carry prepared input such as an exact
	// skill invocation; the core still attributes it as human input.
	DisplayText  string   `json:"display_text,omitempty"`
	ContextParts []string `json:"context_parts,omitempty"`
}

// InputBusy is the fault of input that came while the turn before it ends. The
// same input can go again a moment later.
const InputBusy = "input_busy"

type InputResult struct {
	Status  session.InputAdmissionStatus  `json:"status"`
	Receipt session.InputAdmissionReceipt `json:"receipt"`
	Error   *Fault                        `json:"error,omitempty"`
}
type DecisionRequest struct {
	AgentID   string            `json:"agent_id"`
	BlockID   string            `json:"block_id"`
	Choice    string            `json:"choice,omitempty"`
	Answers   map[string]string `json:"answers,omitempty"`
	Questions map[string]string `json:"questions,omitempty"`
	// References lists each answer's attachments by answer key.
	References map[string][]string `json:"references,omitempty"`
	Cancelled  bool                `json:"cancelled,omitempty"`
	// Reject reports a shell validation failure for a question payload; the
	// model gets actionable feedback and it is never attributed to the user.
	Reject string `json:"reject,omitempty"`
}
type DecisionResult struct {
	Accepted bool `json:"accepted"`
}
type ReceiptRequest struct {
	RequestID string `json:"request_id"`
}
type AgentChangesRequest struct {
	Revisions map[string]uint64 `json:"revisions"`
}

type AgentDelta struct {
	State        agentstate.Snapshot `json:"state"`
	Conversation transcript.Delta    `json:"conversation"`
}

type AgentChangesResult struct {
	Revision uint64       `json:"revision"`
	Agents   []AgentDelta `json:"agents"`
	Removed  []string     `json:"removed"`
}

// Progress is advisory partial output for one in-flight request.
type Progress struct {
	RequestID string `json:"request_id"`
	Text      string `json:"text"`
}
