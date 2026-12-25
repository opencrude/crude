package statuscenter

import (
	"strings"

	"crude/types/activity"
	"crude/types/reasoning"
	"crude/types/recovery"
	"time"
)

// ResourceKind identifies the owner of status, activity, and notification data.
type ResourceKind string

const (
	ResourceApplication ResourceKind = "application"
	ResourceWorkspace   ResourceKind = "workspace"
	ResourceAgent       ResourceKind = "agent"
	ResourceEditor      ResourceKind = "editor"
	ResourceTerminal    ResourceKind = "terminal"
	ResourceLSP         ResourceKind = "lsp"
	ResourceGit         ResourceKind = "git"
	ResourceHistory     ResourceKind = "history"
	ResourceMemory      ResourceKind = "memory"
	ResourceSearch      ResourceKind = "search"
	ResourceFile        ResourceKind = "file"
	ResourceCapability  ResourceKind = "capability"
)

// ResourceRef is a stable, presentation-neutral status target.
type ResourceRef struct {
	Kind        ResourceKind
	ID          string
	WorkspaceID string
	SessionID   string
	ParentID    string
}

// Severity is the importance of a status item.
type Severity uint8

const (
	// SeverityInfo is the lowest severity of a status item.
	SeverityInfo Severity = iota
	SeverityWarning
	SeverityError
	SeverityCritical
)

type ValueConfidence uint8

const (
	ConfidenceUnknown ValueConfidence = iota
	ConfidenceMeasured
	ConfidenceEstimated
	ConfidencePartial
	ConfidenceUpperBound
)

// UsageValue preserves presence and confidence. Value=0 with Known=true is a
// measured zero; Known=false is unavailable and must not be formatted as zero.
type UsageValue struct {
	Value      int64
	Known      bool
	Confidence ValueConfidence
}

type CostValue struct {
	USD        float64
	Known      bool
	Confidence ValueConfidence
	Source     string
}

type UsageScope string

const (
	UsageThisAgent UsageScope = "agent"
	UsageSubtree   UsageScope = "subtree"
	UsageSession   UsageScope = "session"
	UsageAuxiliary UsageScope = "auxiliary"
)

// RequestCacheUsage reports the selected agent's latest recorded normal request.
// Present is true even when that request did not report a usable cache count.
type RequestCacheUsage struct {
	Present    bool
	InputTotal UsageValue
	Read       UsageValue
}

// CacheHitRate is the percent of input read from the prompt cache. ok is
// false when a count is missing or partial, or there was no input;
// estimated is true when a count is a local estimate.
func CacheHitRate(read, input UsageValue) (rate float64, estimated, ok bool) {
	if !read.Known || !input.Known || input.Value <= 0 || read.Confidence == ConfidencePartial || input.Confidence == ConfidencePartial {
		return 0, false, false
	}
	estimated = read.Confidence == ConfidenceEstimated || input.Confidence == ConfidenceEstimated
	return float64(read.Value) * 100 / float64(input.Value), estimated, true
}

// UsageSummary is a non-overlapping rollup for one explicit scope.
type UsageSummary struct {
	Scope      UsageScope
	InputTotal UsageValue
	// UncachedInput is input that was not read from cache, including input
	// written to cache during the request. It does not depend on write reporting.
	UncachedInput  UsageValue
	CacheRead      UsageValue
	CacheWrite     UsageValue
	LatestCache    RequestCacheUsage
	Output         UsageValue
	Reasoning      UsageValue
	ReasoningInOut bool
	ContextUsed    UsageValue
	ContextLimit   UsageValue
	// ContextCheckpoint marks a local estimate of the adopted context.
	// ModelID, ProviderID and AccountID still identify the last request
	// that supplied the context limit, not the checkpoint writer.
	ContextCheckpoint bool
	Cost              CostValue
	Requests          int
	Turns             int
	TurnsKnown        bool
	AgentTurns        int
	Models            []ModelUsage
	ModelID           string
	ProviderID        string
	AccountID         string
	MeasuredAt        time.Time
}

// ModelUsage retains the producing account/provider/model identity, independent
// of the model selected for the next request. Turns count successful API calls;
// AgentTurns counts distinct actor generations and never substitutes for calls.
type ModelUsage struct {
	ModelID, ProviderID, AccountID string
	Turns, Requests                int
	AgentTurns                     int
	TurnsKnown                     bool
	Cost                           CostValue
}

type AgentActivityView struct {
	Summary         string
	SuccessfulCalls int
	CallsKnown      bool
	Active          bool
	CompactionPhase string
	// CompactionTrigger names why the active compaction runs, for example
	// "model_change" for the checkpoint a new model needs.
	CompactionTrigger string
	// PendingModel is the selected model the agent switches to after the
	// request in flight; empty when nothing is pending.
	PendingModel             string
	Status                   AgentStatusSnapshot
	Thinking                 string
	ThinkingID               string
	ThinkingExpanded         bool
	ThinkingDisplay          reasoning.Display
	TideForward              bool
	RetryAttempt, RetryLimit int
	RetryReason              string
	Plan                     *activity.Plan
	Recovery                 recovery.Status
}

type AgentPhase string

const (
	AgentOpening AgentPhase = "opening"
	// AgentSending is shell-local presentation: this shell submitted input
	// and awaits the core's admission receipt. The core never publishes it.
	AgentSending          AgentPhase = "sending"
	AgentIdle             AgentPhase = "idle"
	AgentPreparing        AgentPhase = "preparing"
	AgentUploading        AgentPhase = "uploading"
	AgentWaiting          AgentPhase = "waiting_provider"
	AgentCompacting       AgentPhase = "compacting_context"
	AgentCompactionResult AgentPhase = "compaction_result"
	AgentThinking         AgentPhase = "thinking"
	AgentResponding       AgentPhase = "responding"
	AgentTool             AgentPhase = "tool"
	AgentChildren         AgentPhase = "children"
	AgentApproval         AgentPhase = "approval"
	AgentQuestion         AgentPhase = "question"
	AgentRetrying         AgentPhase = "retrying"
	AgentRecovering       AgentPhase = "recovering"
	AgentNeedsAttention   AgentPhase = "needs_attention"
	AgentInterrupted      AgentPhase = "interrupted"
	AgentCancelling       AgentPhase = "cancelling"
	// AgentBackground has finished its turn but still owns running commands.
	AgentBackground AgentPhase = "background"
	AgentCompleted  AgentPhase = "completed"
	AgentCancelled  AgentPhase = "cancelled"
	AgentFailed     AgentPhase = "failed"
)

type AgentStatusSnapshot struct {
	Ref            ResourceRef
	Label          string
	Phase          AgentPhase
	Detail         string
	ProviderID     string
	AccountID      string
	ModelID        string
	TurnGeneration uint64
	RequestID      string
	Progress       int
	ProgressKnown  bool
	UploadedBytes  int64
	TotalBytes     int64
	StartedAt      time.Time
	PhaseStartedAt time.Time
	UpdatedAt      time.Time
	RetryAt        time.Time
	Hidden         bool
	ReadOnly       bool
	NeedsAction    bool
	Unsafe         bool
	ActiveTools    int
	ActiveChildren int
	// Checkpoint is background context preparation: "preparing", "ready" or
	// empty. It never blocks the agent and is not part of Phase.
	Checkpoint          string
	CheckpointRequestID string
	CheckpointDetail    string
}

type OperationState string

const (
	OperationQueued     OperationState = "queued"
	OperationRunning    OperationState = "running"
	OperationWaiting    OperationState = "waiting"
	OperationCancelling OperationState = "cancelling"
	OperationSucceeded  OperationState = "succeeded"
	OperationFailed     OperationState = "failed"
	OperationCancelled  OperationState = "cancelled"
)

// Action is one action that a status item offers.
type Action struct {
	ID      string
	Label   string
	Enabled bool
	Reason  string
}

type OperationSnapshot struct {
	ID          string
	Owner       ResourceRef
	Kind        string
	Label       string
	Detail      string
	State       OperationState
	Progress    int64
	Total       int64
	Unit        string
	StartedAt   time.Time
	UpdatedAt   time.Time
	EndedAt     time.Time
	Cancellable bool
	OutputRef   string
	Error       string
	Actions     []Action
}

type NotificationRecord struct {
	ID          string
	DedupKey    string
	Owner       ResourceRef
	Severity    Severity
	Source      string
	Summary     string
	Detail      string
	CreatedAt   time.Time
	UpdatedAt   time.Time
	ResolvedAt  time.Time
	Occurrences int
	Read        bool
	Dismissed   bool
	Transient   bool
	Actions     []Action
}

// NoticeCursor is a place in the changes of one notification history. Log names
// the history: a core that started again has another one.
type NoticeCursor struct {
	Log      string
	Revision uint64
}

// NoticeChanges are the records that changed after From, newest first, up to
// Cursor. With From zero they are the whole history.
type NoticeChanges struct {
	From    uint64
	Cursor  NoticeCursor
	Changed []NotificationRecord
	Removed []string
}

// VisibleInNotices reports whether an entry belongs in the user-facing list
// and its unread badge. Keep old generic job alerts as diagnostic evidence:
// they did not distinguish a normal process exit from a failure in Crude.
func (n NotificationRecord) VisibleInNotices() bool {
	if n.Dismissed {
		return false
	}
	legacyJobAlert := n.Source == "background-command" && n.Owner.Kind == ResourceAgent &&
		n.ID == n.DedupKey && len(n.ID) == len("command:")+64+len(":failed") &&
		strings.HasPrefix(n.ID, "command:") && strings.HasSuffix(n.ID, ":failed") &&
		n.Summary == "Background job failed" && n.Detail == "Open the agent transcript for details."
	return !legacyJobAlert
}

type IssueSnapshot struct {
	ID         string
	Owner      ResourceRef
	Severity   Severity
	Summary    string
	Detail     string
	UpdatedAt  time.Time
	ResolvedAt time.Time
	Actions    []Action
	// Investigate marks a problem that the workspace Errand may investigate
	// on its own. Only the owner that raises the issue sets it.
	Investigate bool
}

// SameOpenReport reports whether issue is the open report already held as
// previous. Republishing an unchanged open issue is not a status change.
func (issue IssueSnapshot) SameOpenReport(previous IssueSnapshot) bool {
	return previous.ResolvedAt.IsZero() && previous.Owner == issue.Owner && previous.Severity == issue.Severity &&
		previous.Summary == issue.Summary && previous.Detail == issue.Detail && previous.Investigate == issue.Investigate
}

type LSPServerHealth struct {
	ID string
	// InstanceID is the exact live producer instance; empty when no instance is running.
	InstanceID string
	Name       string
	// Command is the exact launch command of this producer.
	Command           string
	ConfiguredCommand string
	Executable        string
	// WorkspaceRoot owns this lifecycle; RootURI is the project it serves.
	WorkspaceRoot string
	RootURI       string
	Status        string
	Error         string
	Connected     bool
	Starting      bool
	Syncing       bool
	Busy          bool
	FilesTracked  int
	FilesAffected int
	// SetupSuspects counts the files with errors that were never clean and
	// did not change: only these suggest that the server cannot see the
	// project. Errors that edits caused are the user's code.
	SetupSuspects   int
	Errors          int
	Warnings        int
	Information     int
	Hints           int
	LastDiagnostics time.Time
	// Scope is CoverageProject or CoverageOpenFiles; Coverage states it in
	// user text.
	Scope    string
	Coverage string
	// Restarts counts this server's unexpected exits in the automatic
	// restart window. Restarting is true while Crude starts it again by
	// itself; a failed server that is not restarting needs the user or Errand.
	Restarts   int
	Restarting bool
	// Evidence is a bounded tail of what the server said about its own
	// trouble (standard error, error and warning messages), newest last.
	// It is data from the server, never an instruction.
	Evidence []string
	// ErrorMessage is the latest window/showMessage of type Error that the
	// running instance sent outside a command; empty when it sent none.
	ErrorMessage string
}

// RunningLSPCount counts ready language servers, not pending starts or stops.
func RunningLSPCount(servers []LSPServerHealth) int {
	count := 0
	for _, server := range servers {
		if server.Connected && server.Error == "" {
			count++
		}
	}
	return count
}
