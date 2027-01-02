package turnloop

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	rootprompt "crude/agent/prompt"
	"crude/agent/provider"
	"crude/agent/safety"
	"crude/agent/tools"
	"crude/internal/logger"
	"crude/types/attachment"
	"crude/types/command"
	"crude/types/control"
	"crude/types/conversation"
	"crude/types/insight"
	"crude/types/reasoning"
	"crude/types/setting"
	"crude/workspace/commandrun"
)

// CommandPolicyFor is the command review policy for one command tool call: the
// configured policy, read in the syntax of the shell that will run the call.
func (a *Agent) CommandPolicyFor(tool string, params map[string]any) safety.CommandPolicy {
	policy := a.CommandPolicy
	agentSyntax := command.SyntaxPOSIX
	if a.CommandShell != nil {
		agentSyntax = a.CommandShell().Syntax
	}
	policy.Syntax = safety.CallSyntax(tool, getStr(params, "shell"), agentSyntax)
	return policy
}

type AgentEvent struct {
	Type     string
	Data     any
	AgentID  string
	Identity conversation.RuntimeEventIdentity
	// ResponseMessageID links streamed output to its eventual transcript record.
	// It is local provenance, not a provider response or prompt-cache key.
	ResponseMessageID string
}

const (
	loopDetectWindow        = 8
	loopDetectRepeats       = 4
	maxAutoContinuations    = 4
	maxFinalReportReminders = 1
)

type StepRecord struct {
	Content      string
	ToolName     string
	ToolInput    string
	ToolResult   string
	FinishReason string
}

type Agent struct {
	Provider *provider.Provider
	Model    string
	// MediaReadPolicy is the exact resolved role's immutable input-modality
	// snapshot for this Agent instance. Native reads and dynamic tool results
	// must use it instead of another role's settings or the mutable model catalog.
	// Nil remains available for standalone agents that inherit catalog policy.
	MediaReadPolicy      *tools.MediaReadPolicy
	ControlTarget        *control.Target
	ReasoningContentKind reasoning.Kind
	condensedSamples     int
	rawSamples           int
	sawRawReasoning      bool
	CompactionProvider   *provider.Provider
	// NativeCompactionProvider is the main connection for a detached extraction agent.
	NativeCompactionProvider *provider.Provider
	// checkpointRoute belongs to one Run attempt and its extraction workers.
	checkpointRoute  *checkpointRoute
	boundaryTurn     provider.BoundaryTurn
	thresholdReceipt *provider.ThresholdReceipt
	// CompactionConfigError preserves a missing Errand binding; the serving
	// model writes checkpoints instead unless the account requires Errand.
	CompactionConfigError  error
	CompactionTargetOutput int
	// servingCacheRatio is the share of the last request's input the serving
	// route read from its cache: evidence for a cheaper serving checkpoint.
	servingCacheRatio float64
	// portableOnly marks the serving model writing a portable checkpoint
	// after native negotiation already ended for this boundary.
	portableOnly           bool
	CompactionTargetModel  string
	CompactionTargetWindow int
	CompactionTargetTokens int
	CompactionMaxOutput    int
	CompactionAgentProfile string
	// compactionWriter names who writes this agent's checkpoints in the
	// transcript; empty is the agent's own model.
	compactionWriter string
	AgentID          AgentID
	// RunID is the immutable durable owner of this instance's effects. Never
	// discover a replacement run from current inventory during tool execution.
	RunID          string
	TurnGeneration uint64
	Policy         safety.Policy
	CommandPolicy  safety.CommandPolicy
	// CommandShell resolves the shell that runs this agent's commands now.
	// Command review uses its syntax; nil is a POSIX shell.
	CommandShell       func() command.Shell
	PermissionReviewer PermissionReviewer
	// CommandApprovals holds the session's "Always allow" answers for
	// commands. Nil records nothing.
	CommandApprovals CommandApprovals
	// PermissionDecisions keeps the user's answers to this session's
	// permission prompts for Auto Review. Nil records nothing.
	PermissionDecisions PermissionDecisions
	// PlanInvestigation is set only on a root turn that started in Plan mode.
	// It grants no generic execution or file-write capability.
	PlanInvestigation *PlanInvestigationPolicy
	// PermissionPolicyChanged returns a channel that closes at the next
	// change of the session's permission policy, such as Auto Review being
	// turned on. A waiting permission request is then checked again.
	PermissionPolicyChanged func() <-chan struct{}
	Depth                   int
	ParentID                AgentID
	WorkDir                 string
	GuidancePaths           []string
	// GuidanceEpoch, when its base prompt matches the run's, keeps the system
	// prompt of an earlier run of the same context generation.
	GuidanceEpoch   *GuidanceEpoch
	MaxRetries      int
	MaxOutputTokens int
	// ContextCompactionPercent is the user's compaction choice: 0 lets Crude
	// decide from cost and capacity (the default), 1-100 compacts at that
	// fullness of the window, and CompactionOff disables automatic compaction.
	ContextCompactionPercent int
	// CompactionRetentionTokens bounds older verbatim human input carried
	// through compaction; 0 sizes it to the checkpoint itself.
	CompactionRetentionTokens int
	// Precompaction is the agent's background checkpoint slot. Owners that
	// span runs (sessions, child handles) provide it; nil uses a run-local one.
	Precompaction *PrecompactionSlot
	// NoPreparation writes every checkpoint when it is due, not before.
	NoPreparation bool
	// NoWorkRecord leaves the record of files, commands and Git state out of a
	// checkpoint.
	NoWorkRecord bool
	// ManualFollowsWriter lets the automatic rule choose the writer of a
	// checkpoint that the user asks for. Otherwise Errand writes it.
	ManualFollowsWriter bool
	// PriorCheckpointTokens is the size of this agent's last checkpoint,
	// learned from earlier runs.
	PriorCheckpointTokens int
	ContextArchive        []provider.ChatMessage
	// External runs each turn in an agent program instead of a model API.
	// The turn loop keeps the transcript, approvals, steering and the
	// subagent report contract; the program owns its model and tools.
	External ExternalRunner
	// ReportSessionTitle accepts the first title supplied by a root agent program.
	ReportSessionTitle func(string)
	// BindProgramCompactor publishes the exact session that can accept a command
	// between prompts. It does not grant another turn or permission to run tools.
	BindProgramCompactor func(ProgramCompactor)
	// runSessionID is the session of the running Run. Only a session's run
	// gives model steps to an MCP client.
	runSessionID string
	// ReviewArchive reads the sealed evidence that predates ContextArchive.
	// It is not part of the provider request or the unsealed recovery suffix.
	ReviewArchive     func(requests, callRows int) ([]provider.ChatMessage, error)
	FrozenPrefix      []provider.ChatMessage
	lastActiveContext []provider.ChatMessage
	FilteredTools     []tools.ToolDef
	// PrepareStep snapshots live tools and runtime notices between requests,
	// never while a parallel tool batch is using the previous snapshot.
	PrepareStep func() ([]tools.ToolDef, []provider.ChatMessage)
	// LiveSettings, when set, reads the owner's current passive settings
	// before each step. They change no cached request prefix, so a change made
	// while a run works applies at its next step without a cache miss.
	LiveSettings func() LiveSettings
	// Persistent adds continuation guidance only to the main agent's model
	// requests. It does not change reasoning effort, access or completion rules.
	Persistent bool
	// RequestBoundary lets the owner apply a pending connection change (account,
	// model, thinking effort) strictly between requests, before the step reads
	// the provider. It reports whether the connection changed.
	RequestBoundary func() bool
	// RetryRouteChanged is set by the request boundary. It closes when the
	// owner saves a new route and wakes only a cooldown, not an active attempt.
	RetryRouteChanged <-chan struct{}
	// ModelSwitchContext reads the application's handoff choice at the boundary.
	ModelSwitchContext func() setting.ModelSwitchMode
	// FlushRuntimeMessages fences the durable inbox before an empty lane can
	// end a turn. Async delivery alone cannot prove there is no pending input.
	FlushRuntimeMessages func(context.Context) error
	// SealRuntimeMessages atomically closes human steering admission and flushes
	// every input accepted before that fence. Resume reopens it only if those
	// inputs require another model step.
	SealRuntimeMessages   func(context.Context) error
	ResumeRuntimeMessages func()
	// RefreshConversation incorporates independently committed dialogue at
	// the request boundary. It must not change an accepted request prefix.
	RefreshConversation func([]provider.ChatMessage) ([]provider.ChatMessage, error)
	// Runtime notices are admitted at model-request boundaries. Preparation
	// borrows the active context, without the system message, for deduplication.
	// Human steering uses the separately fenced runtime-message lane.
	PrepareRuntimeNotices  func([]provider.ChatMessage) []provider.ChatMessage
	CommitRuntimeNotices   func([]provider.ChatMessage) error
	RuntimeNoticesAccepted func()
	ToolFn                 func(ctx context.Context, tool string, params map[string]any) (tools.ToolResult, error)
	// OpenDocument returns the editor's text of an open file, unsaved
	// changes included, so an external agent reads what the person sees.
	// Nil, or false, reads the file on disk.
	OpenDocument func(path string) (string, bool)
	ToolMetadata func(string) (tools.ToolMetadata, bool)
	// AnswerAttachments resolves the attachments a person added to a question
	// answer into tool-result parts this agent's model can take. Nil leaves
	// only the answer text and a note.
	AnswerAttachments func(ctx context.Context, referenceIDs []string, policy *tools.MediaReadPolicy) []provider.ContentPart
	// AnswerReferences names the retained attachments of a question answer
	// by their labels, so the transcript can open them. Nil keeps the labels
	// as plain text.
	AnswerReferences func(referenceIDs []string) []attachment.Target
	// OpenQuestion gives a question to the person while the agent goes on. The
	// answer arrives as their message. Nil makes the question wait.
	OpenQuestion       func(id, questionsJSON string) error
	ToolResultAccepted func(string, string, []provider.ChatMessage)
	// RecallMemories starts to choose the saved memories for the task of the
	// active context, or returns nil when it already did.
	RecallMemories    func(context.Context, []provider.ChatMessage) *MemoryRecall
	logger            *logger.Logger
	turn              *logger.TurnLogger
	Emit              func(AgentEvent)
	PrepareCompaction func(CompactionSource) error
	// CompactionNote resolves the private note of this exact request, if any.
	CompactionNote func(operationID string) string
	// CompactionRequest takes a human compaction request accepted while the
	// run is active (its request ID, or ""). The run then compacts before its
	// next model request, even when automatic compaction is off.
	CompactionRequest func() string
	// FinishCompactionRequest releases a taken request even if preparation
	// fails and the supervisor retries this turn.
	FinishCompactionRequest func(id string)
	// CompactionWake is closed while a human compaction request waits for
	// the run. A request that waits to retry after a provider failure ends
	// that wait on it: the run compacts now and then sends the request again.
	CompactionWake func() <-chan struct{}
	// CheckpointBasePrompt snapshots the current root contract for a candidate checkpoint.
	CheckpointBasePrompt func() string
	CommitCompaction     func(CompactionCommit) error
	Checkpoint           func(archive, active []provider.ChatMessage) error
	// CheckpointTools stores unfinished wrapper evidence separately from immutable
	// accepted messages. A later completed result must not rewrite that evidence
	// as though it were an already-committed protocol message.
	CheckpointTools     func(archive, active, inFlight []provider.ChatMessage) error
	ContinuationContext func(context.Context) (rootprompt.SessionContinuityData, error)
	// WorkingTree reads the repository owner's uncommitted state. A checkpoint
	// calls it once; nil or a nil result means this checkout has no evidence.
	WorkingTree          func(context.Context) *insight.WorkingTreeEvidence
	LatestHumanTurnState func(context.Context) (string, bool, error)
	GuidanceCacheLoad    func(string) (string, bool)
	GuidanceCacheStore   func(string, string)
	Ctx                  context.Context
	Yolo                 bool
	// YoloMode supplies the owning session's live policy to roots and children.
	// Yolo remains the fallback for standalone agents.
	YoloMode    func() bool
	AsyncMgr    *commandrun.Manager
	SubAgentMgr *SubAgentManager
	// testHTTPClient, when set, is injected into the provider transport for
	// tests. Production agents use the provider's own tuned transport.
	testHTTPClient       *http.Client
	compactionRetryDelay func(int) time.Duration
	contextBaseline      contextMeter

	fileMu              sync.Map
	reviewBlocks        reviewBlocks
	reportPublished     bool
	preserveReportState bool
	guidance            *projectGuidance
	// pendingGuidanceUpdate is guidance that changed since the epoch's system
	// prompt; the run appends it once as runtime context.
	pendingGuidanceUpdate string

	runFailure      error
	runFailureKind  RecoveryFailureKind
	runRecoveryKind rootprompt.RecoveryKind
	lastArchive     []provider.ChatMessage
	// permissionEvidence is what Auto Review sees of the conversation: a
	// native step sets it before its tool calls start, an agent program's
	// turn before each of its actions.
	permissionEvidence atomic.Pointer[permissionEvidence]
}

// SeedContextUsage carries the latest provider-reported request baseline across
// Session's per-turn Agent instances. requestMessages is the prior assistant
// boundary in the new request's canonical message slice.
func (a *Agent) SeedContextUsage(inputTokens, completionTokens, requestMessages int) {
	if a == nil {
		return
	}
	a.contextBaseline.observe(inputTokens, completionTokens, requestMessages)
}

func (a *Agent) ActiveContext() []provider.ChatMessage {
	if a == nil {
		return nil
	}
	return append([]provider.ChatMessage(nil), a.lastActiveContext...)
}

func (a *Agent) ArchiveContext() []provider.ChatMessage {
	if a == nil {
		return nil
	}
	return append([]provider.ChatMessage(nil), a.lastArchive...)
}

func (a *Agent) RunFailure() error {
	if a == nil {
		return nil
	}
	return a.runFailure
}

func (a *Agent) RunRecoveryKind() rootprompt.RecoveryKind {
	if a == nil {
		return ""
	}
	return a.runRecoveryKind
}

func (a *Agent) RunFailureKind() RecoveryFailureKind {
	if a == nil {
		return ""
	}
	return a.runFailureKind
}

func (a *Agent) setRunFailure(err error, kind rootprompt.RecoveryKind, failureKind ...RecoveryFailureKind) {
	if a == nil || err == nil {
		return
	}
	a.runFailure = err
	if len(failureKind) > 0 && failureKind[0] != "" {
		a.runFailureKind = failureKind[0]
	}
	if kind != "" {
		a.runRecoveryKind = kind
	}
}

func (a *Agent) RestorePublishedReport() {
	if a != nil {
		a.reportPublished = true
	}
}

func (a *Agent) yoloEnabled() bool {
	if a != nil && a.YoloMode != nil {
		return a.YoloMode()
	}
	return a != nil && a.Yolo
}

func (a *Agent) providerDisplayName() string {
	if a == nil || a.Provider == nil {
		return "provider"
	}
	if name := strings.TrimSpace(a.Provider.Name); name != "" {
		return name
	}
	if preset := provider.LookupPreset(a.Provider.ID); preset != nil && preset.Name != "" {
		return preset.Name
	}
	if id := strings.TrimSpace(a.Provider.ID); id != "" {
		return id
	}
	return "provider"
}

func (a *Agent) fileMutex(path string) *sync.Mutex {
	val, _ := a.fileMu.LoadOrStore(path, &sync.Mutex{})
	return val.(*sync.Mutex)
}

func (a *Agent) SetHTTPClient(client *http.Client) {
	if client != nil {
		a.testHTTPClient = client
	}
}

func NewAgent(p *provider.Provider, model string, lg *logger.Logger) *Agent {
	var turn *logger.TurnLogger
	if lg != nil {
		turn = lg.Turn()
	}
	return &Agent{
		Provider:      p,
		Model:         model,
		CommandPolicy: safety.DefaultCommandPolicy(),
		ToolFn: func(ctx context.Context, tool string, params map[string]any) (tools.ToolResult, error) {
			return tools.ToolResult{}, nil
		},
		External: externalRunner.Load().runner,
		logger:   lg,
		turn:     turn,
	}
}

type externalRunnerBox struct{ runner ExternalRunner }

var externalRunner atomic.Pointer[externalRunnerBox]

func init() { externalRunner.Store(&externalRunnerBox{}) }

// SetExternalRunner sets the runner that every new agent uses for a turn on
// an external agent account. agent/harness installs it at startup.
func SetExternalRunner(runner ExternalRunner) {
	externalRunner.Store(&externalRunnerBox{runner: runner})
}

func IsToolError(content string) bool {
	prefixes := []string{"Error:", "Command failed:", "Search error:", "Fetch error:", "[SAFETY BLOCK]"}
	for _, p := range prefixes {
		if strings.HasPrefix(strings.TrimSpace(content), p) {
			return true
		}
	}
	return false
}

// LiveSettings are the user's settings a run applies between steps: they
// change no system prompt, tool list or history bytes. Model, account,
// thinking effort, tools and instructions are not here; they change the
// cached prefix and apply at the next run or attempt.
type LiveSettings struct {
	CompactionPercent   int // as ContextCompactionPercent
	RetentionTokens     int // as CompactionRetentionTokens
	MaxOutputTokens     int
	CompactionProvider  *provider.Provider
	CompactionMaxOutput int
	CompactionWriter    string // for an account without its own choice
	NoPreparation       bool   // as Agent.NoPreparation
	NoWorkRecord        bool   // as Agent.NoWorkRecord
	ManualFollowsWriter bool   // as Agent.ManualFollowsWriter
}

// applyLiveSettings adopts the owner's current passive settings and reports
// whether any of them changed.
func (a *Agent) applyLiveSettings(live LiveSettings) bool {
	changed := live.CompactionPercent != a.ContextCompactionPercent || live.RetentionTokens != a.CompactionRetentionTokens ||
		live.MaxOutputTokens != a.MaxOutputTokens || live.CompactionProvider != a.CompactionProvider ||
		live.CompactionMaxOutput != a.CompactionMaxOutput || live.NoPreparation != a.NoPreparation || live.NoWorkRecord != a.NoWorkRecord ||
		live.ManualFollowsWriter != a.ManualFollowsWriter
	a.NoPreparation, a.NoWorkRecord, a.ManualFollowsWriter = live.NoPreparation, live.NoWorkRecord, live.ManualFollowsWriter
	before := a.Provider.CompactionMethod()
	a.Provider.SetCompactionDefault(live.CompactionWriter)
	changed = changed || a.Provider.CompactionMethod() != before
	a.ContextCompactionPercent, a.CompactionRetentionTokens = live.CompactionPercent, live.RetentionTokens
	a.MaxOutputTokens = live.MaxOutputTokens
	a.CompactionProvider, a.CompactionMaxOutput = live.CompactionProvider, live.CompactionMaxOutput
	return changed
}
