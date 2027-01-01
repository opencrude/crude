package session

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"crude/workspace/localhistory"

	"crude/agent/collaboration"
	"crude/agent/memory"
	"crude/agent/plan"
	"crude/agent/provider"
	"crude/agent/safety"
	"crude/agent/sessiondb"
	"crude/agent/tools"
	"crude/agent/turnloop"
	"crude/agent/websearch"
	"crude/internal/clipboard"
	"crude/internal/logger"
	"crude/internal/retry"
	"crude/text/unidiff"
	captypes "crude/types/capability"
	"crude/types/control"
	"crude/types/conversation"
	"crude/types/insight"
	recoverytypes "crude/types/recovery"
	"crude/types/setting"
	"crude/types/statuscenter"
	"crude/workspace/commandrun"
	"crude/workspace/fileio"
	"crude/workspace/tempfiles"
)

type EventSender interface {
	SendAgentEvent(typ string, data any)
	SendAgentEventWithID(typ string, data any, agentID string)
	// SendAgentEventEnvelope is the exact-run seam. Runtime sources preserve a
	// supplied identity rather than regenerating it on duplicate delivery.
	SendAgentEventEnvelope(event turnloop.AgentEvent)
}

type Session struct {
	idle       idleAdmission
	plans      atomic.Pointer[plan.Store]
	childPlans sync.Map // exact agent ID -> *plan.Store; retained after child DB closure
	agentName  string
	nameHome   string
	ID         string
	cfg        *Config
	mu         sync.Mutex

	provider     *provider.Provider
	exec         fileio.Executer
	editor       *fileio.Editor
	logger       *logger.Logger
	permStore    *safety.PermissionStore
	asyncMgr     *commandrun.Manager
	memoryStore  *memory.Store
	capabilities captypes.Runtime
	execution    ExecutionService
	// executionSelection is the next-input checkout, not a mutable working
	// directory. Already admitted input and live runs retain their own binding.
	executionSelection    string
	executionRevision     uint64
	controlRuntime        control.Runtime
	fileOwnership         *turnloop.FileOwnership
	collaborationStore    *collaboration.Store
	collaborationInstance string
	collaborationAgents   map[string]collaboration.Agent
	collaborationCancel   context.CancelFunc
	collaborationWg       sync.WaitGroup
	resumed               bool
	memorySummary         atomic.Pointer[memory.SessionSummary]
	modelSwitchContext    atomic.Pointer[setting.ModelSwitchMode]

	// workDir is the workspace root this session executes tools against.
	// Relative tool paths and commands without an explicit cwd resolve
	// against it. Empty means the process working directory (tests).
	workDir string
	// tempDir is the stable session-owned cross-platform directory advertised
	// to models for transient files and inherited by command processes.
	tempDir     string
	releaseTemp func() // ends the claim on tempDir

	// touchedFiles accumulates files touched by tools this session; they
	// boost recall of memories scoped to the same paths.
	touchedFiles map[string]struct{}
	touchedMu    sync.Mutex

	// memoryJobs serializes background memory work (extraction, summary,
	// consolidation) for this session.
	memoryJobs memoryJobState

	msgs                      []provider.ChatMessage
	msgTurns                  []int
	displayMetas              []sessiondb.DisplayMeta
	createdAts                []int64
	firstAcceptedAt           map[string]int64 // Loaded evidence only; never written back to transcript.
	msgsMu                    sync.Mutex
	archive                   acceptedArchive
	promptEpoch               rootPromptEpoch // guarded by msgsMu
	activeContext             []provider.ChatMessage
	contextRevision           uint64
	dialogueRevision          uint64 // last direct conversation publication; guarded by msgsMu
	heldSpeechMu              sync.Mutex
	heldSpeech                []heldSpeech
	contextGeneration         uint64
	contextReason             string
	recoveredSubAgentMessages map[string][]sessiondb.MessageWithMeta
	recoveredTurnGenerations  map[string]uint64

	sessionID      string
	sessionStart   time.Time
	yolo           atomic.Bool
	reviewOverride atomic.Pointer[bool] // nil follows the workspace; writes hold settingsOperationMu and mu
	planMode       atomic.Bool
	// lastTurnPlanMode is the mode the latest turn ran in.
	lastTurnPlanMode atomic.Bool
	// Scoped edits and command evidence share one lease until settlement.
	planInvestigationToolMu planInvestigationToolGate
	planInvestigationTurns  sync.Map // *planInvestigationTurn -> struct{}
	// planReviewMu serializes file and database changes. Snapshots read the
	// last committed immutable record without waiting for I/O.
	planReviewMu sync.Mutex
	planReview   atomic.Pointer[planReviewRecord]
	goalMu       sync.Mutex
	goal         goalRuntime
	// goalMu owns the private handover sidecar and its one-runtime admission
	// permit. A cold load never reconstructs the permit from a consumed record.
	goalHandover         sessiondb.GoalHandoverRecord
	goalHandoverLoaded   bool
	goalHandoverSource   goalHandoverSource
	goalHandoverTarget   *control.Target
	goalHandoverBoundary *goalHandoverBoundary
	// goalPlanAccounting tracks the mode of the current turn, or the next
	// turn while idle, independently of a mid-turn mode toggle.
	goalPlanAccounting bool
	// goalWake prompts the run loop to reconsider continuing the goal.
	goalWake chan struct{}
	// goalShownMu orders goal publications; goalShown is the last goal the
	// transcript was told about, from which each change derives its row.
	goalShownMu sync.Mutex
	goalShown   *conversation.Goal
	// loopOpMu serializes schedule commits and their publications; loopMu
	// protects detached reads without holding a lock during event delivery.
	loopOpMu sync.Mutex
	loopMu   sync.Mutex
	// The questions that wait for the person (questions.go).
	questionMu sync.Mutex
	questions  []OpenQuestion
	questionWg sync.WaitGroup
	loops      []conversation.Loop

	usageMu       sync.RWMutex
	usageRecords  map[string]sessiondb.UsageRecord
	tokens        *TokenTracker
	guidanceMu    sync.Mutex
	guidanceCache map[string]string

	toolCallCount   int
	toolCallCountMu sync.Mutex

	db         *sql.DB
	dbPath     string
	turnNumber int
	closing    atomic.Int32
	// pruned records that Close found nothing durable to keep and removed the
	// session's storage; the workspace registry must then forget the session.
	pruned        atomic.Bool
	retained      atomic.Bool // a workspace service owns this identity even before its first input
	hardCancelled atomic.Int32
	activeTurns   atomic.Int32
	turnGate      turnGate
	compactionMu  sync.Mutex
	// precompaction holds each root agent's background checkpoint slot.
	capabilitySharing        capabilitySharing
	precompactionMu          sync.Mutex
	precompaction            map[string]*turnloop.PrecompactionSlot
	precompactionCtx         context.Context
	precompactionCancel      context.CancelFunc
	compactionCancel         context.CancelFunc
	compactionRun            func() conversation.CompactResultMsg
	compactionID             string
	compactionAgent          string
	compactionStarted        bool
	compactionSealed         bool   // terminal outcome or checkpoint commit won the Stop race
	compactionStopping       bool   // explicit Stop, never worker/transport shutdown
	queueEpoch               uint64 // under compactionMu; fences sends prepared before Stop
	compactionWg             sync.WaitGroup
	sender                   EventSender
	subAgentSup              *SubAgentRunner
	subAgentMu               sync.Mutex
	settingsRevision         uint64     // protected by mu; successful settings publication generation
	settingsOperationMu      sync.Mutex // settings lifetime fence; precedes delegationMu and mu
	delegationMu             sync.Mutex
	delegationNoticeMu       sync.Mutex
	permissionReviewRevision atomic.Uint64
	// permissionPolicyChange closes when the Auto Review settings change.
	permissionPolicyMu     sync.Mutex
	permissionPolicyChange chan struct{}
	delegationNotices      []provider.ChatMessage
	orchestrators          map[string]*Orchestrator
	orchMu                 sync.Mutex
	orchWg                 sync.WaitGroup
	orchNextID             atomic.Int64
	recoveryMu             sync.Mutex
	recoverySlots          map[string]*recoverySlot
	pendingRecoveries      map[string]sessiondb.RecoveryCheckpoint
	admissionMu            sync.Mutex
	pendingAdmissions      map[*InputAdmissionIntent]struct{}
	// queued is the durable input queue held while the root compacts.
	queueMu      sync.Mutex
	queueAdmitMu sync.Mutex
	queued       []QueuedInput
	queueHold    queueHold
	lifecycleMu  sync.Mutex

	// runtimeProfile holds ephemeral per-orchestrator config overrides
	// that never persist to disk.
	runtimeProfile *RuntimeProfile

	// workspaceCfg is the inherited workspace baseline. s.cfg is the effective
	// per-session config after applying overrides loaded from this session's DB.
	workspaceCfg      *Config
	sessionOverrides  map[string]sessiondb.AgentSettingOverride
	selectedMainAgent string
	// multiAgentOverride is the explicit session flag. nil inherits workspace.
	multiAgentOverride *bool
	// codeIntelOverride is the explicit session code-intelligence flag; nil
	// follows the workspace's LSP switch.
	codeIntelOverride *bool
	incognito         bool  // guarded by mu; a live privacy floor, never a saved preference
	memoryOverride    *bool // saved choice; memoryJobs applies it at turn admission
	codeIntel         CodeIntelligence
	// maxSubAgentsOverride caps this session's running children; nil
	// follows the workspace setting.
	maxSubAgentsOverride *int
	turnLogsOverride     *bool
	// disabledCapabilities is the session-wide capability gate. Every agent
	// of this session (root and children) reads it live at each request and
	// tool call; settings operations replace it atomically.
	disabledCapabilities atomic.Pointer[[]string]
	historyMu            sync.RWMutex
	historyStart         func(context.Context, string, string) error
	historyEnd           func(context.Context, string, string) error
	historyContinue      func(context.Context, string, string) error
	historyContinueEnd   func(context.Context, string, string) error
	beforeTurn           func(context.Context, string) error
	historyMutation      func(context.Context, localhistory.AgentMutation) error
	workingSet           func(string) *insight.WorkingSetEvidence
	workingTree          func(context.Context, string) *insight.WorkingTreeEvidence
	openDocument         func(string) (string, bool)
	agentStatus          func(string) (statuscenter.AgentStatusSnapshot, bool)
	historyWg            sync.WaitGroup
	historyFinalizers    atomic.Int32
	archivePrime         archivePrime
}

type historyScope struct {
	sessionID string
	messageID string
	agentID   string
}

type historyScopeKey struct{}

func withHistoryScope(ctx context.Context, sessionID, messageID, agentID string) context.Context {
	return context.WithValue(ctx, historyScopeKey{}, historyScope{sessionID: sessionID, messageID: messageID, agentID: agentID})
}

func withHistoryActor(ctx context.Context, agentID string) context.Context {
	scope, ok := historyScopeFromContext(ctx)
	if !ok {
		return ctx
	}
	scope.agentID = agentID
	return context.WithValue(ctx, historyScopeKey{}, scope)
}

func historyScopeFromContext(ctx context.Context) (historyScope, bool) {
	if ctx == nil {
		return historyScope{}, false
	}
	scope, ok := ctx.Value(historyScopeKey{}).(historyScope)
	return scope, ok && scope.sessionID != "" && scope.messageID != "" && scope.agentID != ""
}

func (s *Session) SetHistoryHooks(start, end func(context.Context, string, string) error) {
	s.historyMu.Lock()
	s.historyStart, s.historyEnd = start, end
	s.historyMu.Unlock()
}

func (s *Session) SetHistoryContinuationHooks(start, end func(context.Context, string, string) error) {
	s.historyMu.Lock()
	s.historyContinue, s.historyContinueEnd = start, end
	s.historyMu.Unlock()
}

func (s *Session) SetBeforeTurnHook(hook func(context.Context, string) error) {
	s.historyMu.Lock()
	s.beforeTurn = hook
	s.historyMu.Unlock()
}

func (s *Session) runBeforeTurn(ctx context.Context) error {
	s.historyMu.RLock()
	hook := s.beforeTurn
	s.historyMu.RUnlock()
	if hook == nil {
		return nil
	}
	return hook(ctx, s.sessionID)
}

// SetHistoryMutationHook binds the workspace history owner to scoped file effects.
func (s *Session) SetHistoryMutationHook(record func(context.Context, localhistory.AgentMutation) error) {
	s.historyMu.Lock()
	s.historyMutation = record
	s.historyMu.Unlock()
}

func (s *Session) HasActiveTurns() bool {
	if s == nil {
		return false
	}
	return s.activeTurns.Load() > 0 || s.historyFinalizers.Load() > 0 ||
		(s.SubAgentRunner() != nil && s.SubAgentRunner().Running()) || (s.asyncMgr != nil && s.asyncMgr.Running())
}

func newMessageID() string { return provider.NewMessageID() }

func (s *Session) historyHooks() (func(context.Context, string, string) error, func(context.Context, string, string) error) {
	s.historyMu.RLock()
	defer s.historyMu.RUnlock()
	return s.historyStart, s.historyEnd
}

func (s *Session) historyContinuationHooks() (func(context.Context, string, string) error, func(context.Context, string, string) error) {
	s.historyMu.RLock()
	defer s.historyMu.RUnlock()
	return s.historyContinue, s.historyContinueEnd
}

func (s *Session) prepareHistoryMutation(ctx context.Context, receipt fileio.MutationReceipt) (fileio.MutationComplete, error) {
	if !receipt.HasChanges() {
		return nil, nil
	}
	scope, ok := historyScopeFromContext(ctx)
	if !ok || len(receipt.Paths) == 0 {
		return nil, nil
	}
	s.historyMu.RLock()
	record := s.historyMutation
	s.historyMu.RUnlock()
	if record == nil {
		return nil, nil
	}
	identity, _ := ctx.Value(tools.ExecutionIdentityKey{}).(tools.ExecutionIdentity)
	if identity.AgentID != scope.agentID {
		identity.RunID = ""
	}
	if err := record(ctx, localhistory.AgentMutation{SessionID: scope.sessionID, MessageID: scope.messageID, AgentID: scope.agentID, RunID: identity.RunID, Receipt: receipt}); err != nil {
		if errors.Is(err, localhistory.ErrDisabled) {
			// Local History is off: the mutation proceeds unrecorded.
			return nil, nil
		}
		if s.logger != nil {
			s.logger.Warn("HISTORY", "agent_mutation_prepare_failed", "agent_id", scope.agentID, "source", receipt.OperationName, "error", err.Error())
		}
		return nil, err
	}
	return func(operationID string, committed bool) error {
		completion := committed
		return record(context.Background(), localhistory.AgentMutation{
			SessionID: scope.sessionID, MessageID: scope.messageID, AgentID: scope.agentID,
			Receipt: fileio.MutationReceipt{OperationID: operationID, OperationName: receipt.OperationName}, Committed: &completion,
		})
	}, nil
}

// New creates a backend session in the global sessions directory.
// It is a thin wrapper around NewWithSessionDir using the legacy
// ~/.crude/sessions/ root. New workspaces should use NewWithSessionDir
// to place session data under the workspace folder.
func New(id string, cfg *Config, homeDir string) (*Session, error) {
	sessionsRoot, _ := SessionsRoot()
	return NewWithSessionDir(id, cfg, homeDir, sessionsRoot)
}

// NewWithSessionDir creates a backend session with an explicit session
// directory. All session artifacts (logs, DB, reports) live under that
// directory. Used by workspace/ to keep sessions inside the workspace
// folder.
func NewWithSessionDir(id string, cfg *Config, homeDir, sessionDir string) (*Session, error) {
	return NewWithRootConnection(id, cfg, homeDir, sessionDir, setting.Category{})
}

// NewWithRootConnection installs the selected connection before constructing
// a provider or publishing the backend. Removing it restores the live baseline.
func NewWithRootConnection(id string, cfg *Config, homeDir, sessionDir string, pin setting.Category) (*Session, error) {
	workspaceCfg := copyConfig(cfg)
	workspaceCfg.SelectedAgent = ""
	workspaceCfg.selectedMainOverride = nil
	overrides := rootConnectionOverrides(cfg.SelectedAgent, pin)
	cfg = cfg.withRootOverrides(overrides)
	mainCat := cfg.ActiveDefaultCategory()
	p, err := cfg.providerForCategory(mainCat)
	if err != nil {
		return nil, fmt.Errorf("provider standard: %w", err)
	}
	if strings.TrimSpace(mainCat.Model) == "" {
		return nil, ErrModelRequired
	}
	// Register the configured modality set so tool-boundary capability
	// checks see the settings truth immediately, before any turn runs.
	provider.MergeModelModalities(mainCat.Model, mainCat.ModelModalities)

	if sessionDir != "" {
		_ = os.MkdirAll(sessionDir, 0700)
	}

	lg, err := logger.New(logger.Options{
		HomeDir:        homeDir,
		TurnLogEnabled: cfg.TurnLogsEnabled,
		SessionsDir:    sessionDir,
	})
	if err != nil {
		return nil, fmt.Errorf("logger: %w", err)
	}
	resourcesTransferred := false
	var editor *fileio.Editor
	var db *sql.DB
	defer func() {
		if !resourcesTransferred {
			if db != nil {
				_ = db.Close()
			}
			_ = lg.Close()
		}
	}()
	exec := fileio.NewLocalExecWithLogger(lg)
	sessionID := lg.SessionID()
	tempDir, releaseTemp, err := claimSessionTempDir(lg.SessionDir(), sessionID)
	if err != nil {
		_ = lg.Close()
		return nil, fmt.Errorf("session temp directory: %w", err)
	}
	keepTempDir := false
	defer func() {
		if !keepTempDir {
			releaseTemp()
			_ = os.RemoveAll(tempDir)
		}
	}()
	asyncMgr := commandrun.NewWithLogger(lg)
	if err := asyncMgr.SetTempDir(tempDir); err != nil {
		_ = lg.Close()
		return nil, fmt.Errorf("command temp directory: %w", err)
	}
	// When callers pass an empty id (workspace CreateSession), reuse the
	// logger-generated sessionID that already keys the session directory
	// and SQLite file. This keeps Session.ID aligned with on-disk identity
	// without inventing a second scheme.
	if id == "" {
		id = sessionID
	}
	lg.Info("SESSION", "start", "version", "1.0")
	lg.Info("SESSION", "config", "template", p.ID, "account", p.AccountID, "model", mainCat.Model)

	permStore := safety.NewPermissionStore()
	permStore.SetLogger(lg)
	safety.SetCapabilitiesLogger(lg)

	provider.SetLogger(lg)
	websearch.SetLogger(lg)
	clipboard.SetLogger(lg)
	unidiff.SetLogger(lg)
	fileio.SetSafetyLogger(lg)

	editor = fileio.NewEditor(sessionID, lg)

	name := setting.AgentNameForRole(cfg.SelectedAgent, "")
	if name == "" {
		var nameErr error
		name, nameErr = allocateAgentName(homeDir)
		if nameErr != nil {
			_ = lg.Close()
			return nil, fmt.Errorf("allocate agent name: %w", nameErr)
		}
	}
	var dbPath string
	if sessionDir != "" {
		dbPath = filepath.Join(sessionDir, sessionID+".db")
		openDB, dbErr := sessiondb.OpenAndMigrate(dbPath)
		if dbErr != nil {
			if cfg.SelectedAgent != "" || len(overrides) != 0 {
				return nil, fmt.Errorf("save initial session settings: %w", dbErr)
			}
			lg.Warn("SESSION", "db_open_error", "error", fmt.Sprintf("%v", dbErr))
		} else {
			db = openDB
			wd, _ := os.Getwd()
			projectName := "unknown"
			if wd != "" {
				projectName = filepath.Base(wd)
			}
			if sErr := sessiondb.Create(db, sessiondb.SessionMeta{
				ID:          sessionID,
				AgentName:   sql.NullString{String: name, Valid: true},
				ProjectPath: wd,
				ProjectName: projectName,
				Model:       mainCat.Model,
				Provider:    p.ID,
				AccountID:   mainCat.AccountID,
				CreatedAt:   time.Now().UnixNano(),
			}); sErr != nil {
				_ = db.Close()
				_ = lg.Close()
				return nil, fmt.Errorf("create session metadata: %w", sErr)
			}
		}
	}

	if db != nil && (cfg.SelectedAgent != "" || len(overrides) > 0) {
		if err := sessiondb.SaveSessionSettings(db, sessionID, p.ID, mainCat.AccountID, overrides, sessiondb.SessionFlags{MainAgent: cfg.SelectedAgent}); err != nil {
			return nil, fmt.Errorf("save initial session settings: %w", err)
		}
	}
	sess := &Session{
		agentName: name, nameHome: homeDir,
		ID:                  id,
		cfg:                 cfg,
		selectedMainAgent:   cfg.SelectedAgent,
		provider:            p,
		exec:                exec,
		editor:              editor,
		logger:              lg,
		permStore:           permStore,
		asyncMgr:            asyncMgr,
		tempDir:             tempDir,
		releaseTemp:         releaseTemp,
		subAgentSup:         nil,
		sessionID:           sessionID,
		sessionStart:        time.Now(),
		usageRecords:        make(map[string]sessiondb.UsageRecord),
		tokens:              NewTokenTracker(lg),
		db:                  db,
		dbPath:              dbPath,
		collaborationAgents: make(map[string]collaboration.Agent),
		orchestrators:       make(map[string]*Orchestrator),
		goalWake:            make(chan struct{}, 1),
		recoverySlots:       make(map[string]*recoverySlot),
		pendingRecoveries:   make(map[string]sessiondb.RecoveryCheckpoint),
		runtimeProfile:      NewRuntimeProfile(cfg),
		workspaceCfg:        workspaceCfg,
		sessionOverrides:    overrides,
	}
	asyncMgr.SetShell(sess.agentShell)
	asyncMgr.SetRoute(sess.route())

	sess.yolo.Store(cfg.Safety.FullAccessEverywhere())
	if err := sess.loadQueuedInputs(); err != nil {
		return nil, err
	}
	if err := sess.loadExecutionSelection(); err != nil {
		return nil, err
	}
	if dir := lg.SessionDir(); dir != "" {
		_ = os.MkdirAll(filepath.Join(dir, "reports"), 0755)
	}

	keepTempDir = true
	resourcesTransferred = true
	registerDriven(sess)
	return sess, nil
}

func (s *Session) Close() {
	if !s.closing.CompareAndSwap(0, 1) {
		return
	}
	s.finishClose()
}

// CloseIdle joins a session after reserving the same admission owners used by
// idle handover. The closing boundary takes effect before work can enter again.
func (s *Session) CloseIdle(ctx context.Context) error {
	release, err := s.beginIdleLease(ctx, true)
	if err != nil {
		return err
	}
	return s.closeReserved(release)
}

// CloseUnused closes a new conversation only while admission is fenced and
// both its context and durable work are empty. As with CloseIdle, the
// optional workspace memory sweep is joined at close, not treated as input.
func (s *Session) CloseUnused(ctx context.Context) error {
	// Initial registration briefly reserves autonomous admission. Give only
	// that transient fence time to settle, never retry a busy conversation.
	deadline, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	release, err := s.beginIdleLease(deadline, true)
	for attempt := 1; errors.Is(err, conversation.ErrIdleSettling); attempt++ {
		if err := retry.Wait(deadline, retry.Exponential(attempt, 5*time.Millisecond, 100*time.Millisecond)); err != nil {
			return err
		}
		release, err = s.beginIdleLease(deadline, true)
	}
	if err != nil {
		return err
	}
	if _, goal := s.Goal(); goal || s.hasRetainedWork() {
		release()
		return errors.New("the session has work")
	}
	if store := s.CollaborationStore(); store != nil {
		used, err := store.SessionHasWork(deadline, s.sessionID)
		if err != nil || used {
			release()
			if err != nil {
				return err
			}
			return errors.New("the session has collaboration work")
		}
	}
	if err := deadline.Err(); err != nil {
		release()
		return err
	}
	return s.closeReserved(release)
}

func (s *Session) closeReserved(release func()) error {
	if !s.closing.CompareAndSwap(0, 1) {
		release()
		return errors.New("the session is already closing")
	}
	s.memoryJobs.mu.Lock()
	s.memoryJobs.closed = true
	s.memoryJobs.mu.Unlock()
	release()
	s.finishClose()
	return nil
}

func (s *Session) finishClose() {
	unregisterDriven(s)
	// Closing rejects new settings work before joining operations already admitted.
	// Publish the closing log only after their final settings logs have completed;
	// do not hold mu (or the lifetime fence) during the remaining shutdown.
	s.settingsOperationMu.Lock()
	s.logger.Info("SESSION", "close", "has_messages", s.HasMessages())
	s.settingsOperationMu.Unlock()
	phaseStarted := time.Now()
	finishPhase := func(phase string) {
		now := time.Now()
		if elapsed := now.Sub(phaseStarted); elapsed >= time.Second {
			s.logger.Warn("SESSION", "slow_close", "phase", phase, "elapsed", elapsed.Round(time.Millisecond).String())
		}
		phaseStarted = now
	}
	s.stopCompactionForClose()
	s.compactionWg.Wait()
	s.closePrecompaction("")
	// Join any accepted queue admission before closing its database. Late
	// kicks recheck closing under this same barrier and cannot touch storage.
	s.queueAdmitMu.Lock()
	s.admissionMu.Lock()
	pendingAdmissions := make([]*InputAdmissionIntent, 0, len(s.pendingAdmissions))
	for intent := range s.pendingAdmissions {
		pendingAdmissions = append(pendingAdmissions, intent)
	}
	s.admissionMu.Unlock()
	s.queueAdmitMu.Unlock()
	for _, intent := range pendingAdmissions {
		result := s.CommitInputAdmission(context.Background(), intent)
		if result.Status == InputAdmissionRejected && s.logger != nil {
			s.logger.Error("INPUT", "close_admission_preserve_failed", "input_id", intent.InputID, "error", result.Err)
		}
	}
	s.mu.Lock()
	collaborationCancel := s.collaborationCancel
	s.collaborationCancel = nil
	s.mu.Unlock()
	if collaborationCancel != nil {
		collaborationCancel()
		s.collaborationWg.Wait()
	}
	s.orchMu.Lock()
	orchIDs := make([]string, 0, len(s.orchestrators))
	for id := range s.orchestrators {
		orchIDs = append(orchIDs, id)
	}
	s.orchMu.Unlock()
	for _, id := range orchIDs {
		s.CloseOrchestrator(id)
	}
	s.orchWg.Wait()
	if s.asyncMgr != nil {
		s.asyncMgr.CloseAndWait()
	}
	s.reconcileRootExecutionPins()
	if s.subAgentSup != nil {
		s.subAgentSup.SessionCancel()
		for _, h := range s.subAgentSup.Manager().ActiveHandles() {
			if h.Cancel != nil {
				h.Cancel()
			}
		}
		s.subAgentSup.Wait()
	}
	s.historyWg.Wait()
	s.questionWg.Wait()
	s.releaseSpeech(context.Background(), func(heldSpeech) bool { return true })
	finishPhase("join_work")

	// Join memory workers before their workspace DB is closed. Optional
	// provider work resumes from durable watermarks on the next open.
	s.finishMemoryJobs()
	finishPhase("memory")
	hasMsgs := s.hasRetainedWork()
	// Collaboration lives in the workspace database. A peer's delivery to this
	// idle session, or any run, event or claim of its agents, is work it must
	// keep even without a transcript; otherwise its directory entry retires.
	if store := s.CollaborationStore(); store != nil && !hasMsgs {
		retired, err := store.RetireUnreferencedSession(context.Background(), s.sessionID)
		if err != nil {
			s.logger.Error("COLLAB", "close_retire_failed", "error", err.Error())
		}
		hasMsgs = err != nil || !retired
	}

	if s.db != nil {
		s.stopArchivePrime()
		if err := sessiondb.CloseSession(s.db, s.sessionID); err != nil {
			s.logger.Error("SESSION", "close_session_error", "error", err.Error())
		}
		if err := sessiondb.Close(s.db); err != nil {
			s.logger.Error("SESSION", "db_close_error", "error", err.Error())
		}
	}
	finishPhase("saved_session")

	// The next run of this session continues from what it put there. The
	// workspace removes the folder when nobody came back for it.
	if s.releaseTemp != nil {
		s.releaseTemp()
	}
	if s.tempDir != "" && !hasMsgs {
		_ = os.RemoveAll(s.tempDir)
	}
	finishPhase("temporary_files")
	s.logger.Close()
	if !hasMsgs {
		_ = s.logger.Remove()
		pruned := true
		if s.dbPath != "" {
			if err := os.Remove(s.dbPath); err != nil && !os.IsNotExist(err) {
				pruned = false // The database stays resumable and registered.
			}
		}
		s.pruned.Store(pruned)
	}
}

// A preflight-blocked turn can own a pending input without a transcript.
// Check under the idle reservation or after joining all producers on close.
func (s *Session) hasRetainedWork() bool {
	s.planReviewMu.Lock()
	hasReview := s.planReview.Load() != nil
	s.planReviewMu.Unlock()
	if hasReview || s.retained.Load() || s.HasMessages() || len(s.QueuedInputs()) != 0 || len(s.Loops()) != 0 {
		return true
	}
	if s.db == nil {
		return false
	}
	checkpoints, err := sessiondb.LoadOpenRecoveryCheckpoints(s.db, s.sessionID)
	if err != nil {
		s.logger.Error("RECOVERY", "close_pending_read_failed", "error", err.Error())
		return true
	}
	return len(checkpoints) != 0
}

// Pruned reports that Close removed this empty session's storage, so it no
// longer exists anywhere and must not stay registered.
func (s *Session) Pruned() bool { return s != nil && s.pruned.Load() }

// Retain keeps a service-owned session on close even before its first input.
// The service's saved identity is authoritative; it calls this again on resume.
func (s *Session) Retain() { s.retained.Store(true) }

func (s *Session) SessionDir() string {
	return s.logger.SessionDir()
}

// claimSessionTempDir makes the temporary folder of a session. No cleanup
// touches it until release.
func claimSessionTempDir(sessionDir, sessionID string) (dir string, release func(), err error) {
	base := ""
	if sessionDir != "" {
		base = filepath.Join(sessionDir, "tmp")
	} else {
		base = filepath.Join(os.TempDir(), "crude", "sessions", filepath.Base(sessionID))
	}
	dir = filepath.Join(base, "agent")
	release, err = tempfiles.Claim(dir)
	return dir, release, err
}

func (s *Session) TempDir() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tempDir
}

// WorkDir returns the workspace root this session resolves relative paths
// and commands against.
func (s *Session) WorkDir() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	dir := s.workDir
	s.mu.Unlock()
	if dir != "" {
		return dir
	}
	cwd, _ := os.Getwd()
	return cwd
}

// SetWorkDir re-roots this session's tool execution. Called by workspace
// create/switch so a resumed or newly created session follows its project.
func (s *Session) SetWorkDir(dir string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.workDir = dir
	s.mu.Unlock()
	s.guidanceMu.Lock()
	s.guidanceCache = nil
	s.guidanceMu.Unlock()
	if s.db != nil && dir != "" {
		if err := sessiondb.UpdateProject(s.db, s.sessionID, dir, filepath.Base(dir)); err != nil && s.logger != nil {
			s.logger.Warn("SESSION", "project_root_update_failed", "path", dir, "error", err.Error())
		}
	}
}

func (s *Session) DB() *sql.DB { return s.db }

func (s *Session) Editor() *fileio.Editor { return s.editor }

func (s *Session) Config() *Config { return s.cfg }

func (s *Session) RuntimeProfile() *RuntimeProfile { return s.runtimeProfile }

// ModelName returns the display name of the active (main agent) model.
func (s *Session) ModelName() string {
	return s.cfg.ActiveDefaultCategory().Model
}

// ModelIdentity reports configuration, not the last request's historical usage.
func (s *Session) ModelIdentity() conversation.TurnIdentity {
	s.mu.Lock()
	defer s.mu.Unlock()
	main := s.cfg.ActiveDefaultCategory()
	return conversation.TurnIdentity{ModelID: main.Model, AccountID: main.AccountID, ProviderID: s.cfg.Accounts[main.AccountID].ProviderID, ThinkingEffort: main.ThinkingEffort}
}

func (s *Session) SessionID() string {
	return s.sessionID
}

func (s *Session) SessionStart() time.Time {
	return s.sessionStart
}

func (s *Session) CostSnapshot() CostSnapshot {
	s.usageMu.RLock()
	defer s.usageMu.RUnlock()
	snapshot := CostSnapshot{ByModel: make(map[string]ModelCost)}
	var latest int64
	for _, record := range s.usageRecords {
		snapshot.TotalPromptTokens += record.PromptTokens
		snapshot.TotalCompletionTokens += record.CompletionTokens
		snapshot.TotalCachedTokens += record.CachedTokens
		if record.CostKnown {
			snapshot.TotalCost += record.CostUSD
		}
		model := snapshot.ByModel[record.ModelID]
		model.PromptTokens += record.PromptTokens
		model.CompletionTokens += record.CompletionTokens
		model.CachedTokens += record.CachedTokens
		if record.CostKnown {
			model.Cost += record.CostUSD
		}
		snapshot.ByModel[record.ModelID] = model
		if record.RequestKind != "permission_review" && record.UpdatedAt >= latest {
			latest = record.UpdatedAt
			snapshot.LastPromptTokens = record.PromptTokens
			snapshot.LastCompletionTokens = record.CompletionTokens
			snapshot.LastCachedTokens = record.CachedTokens
		}
	}
	return snapshot
}

func (s *Session) Logger() *logger.Logger { return s.logger }

// initSubAgentRunner creates the runner only on demand. Registration and
// identity are published together, including when Settings enabled delegation
// after the orchestrator had already started.
func (s *Session) initSubAgentRunner() bool { return s.initSubAgentRunnerFor(false) }

// initSubAgentRunnerFor with runtime set creates the runner for a child the
// runtime itself starts (the goal verifier), which the user's multi-agent
// setting does not govern.
func (s *Session) initSubAgentRunnerFor(runtime bool) bool {
	s.orchMu.Lock()
	defer s.orchMu.Unlock()
	s.subAgentMu.Lock()
	defer s.subAgentMu.Unlock()
	if s.closing.Load() != 0 {
		return false
	}
	if s.subAgentSup != nil {
		return true
	}
	var owner *Orchestrator
	for _, o := range s.orchestrators {
		if !o.closing.Load() {
			owner = o
			break
		}
	}
	var cfg *Config
	if s.runtimeProfile != nil {
		id := ""
		if owner != nil {
			id = owner.ID
		}
		cfg = s.runtimeProfile.EffectiveConfig(id)
	} else {
		s.mu.Lock()
		if s.cfg != nil {
			cfg = copyConfig(s.cfg)
		}
		s.mu.Unlock()
	}
	if !runtime && (cfg == nil || !cfg.IsMultiAgentEnabled()) {
		return false
	}
	runner := NewSubAgentRunner(s, s.effectiveMaxSubAgents())
	if owner != nil {
		runner.SetSender(owner.sender)
		runner.SetOrchestratorID(owner.ID)
		owner.turnMu.Lock()
		runner.SetParentTurnGeneration(owner.turnGeneration)
		owner.turnMu.Unlock()
	}
	s.subAgentSup = runner
	return true
}

func (s *Session) SubAgentRunner() *SubAgentRunner {
	s.subAgentMu.Lock()
	defer s.subAgentMu.Unlock()
	return s.subAgentSup
}

// SubAgentSnapshot is the durable review state for a completed child. The
// child remains part of its parent session; it is never a root resumable
// session even though it owns a separate transcript database.
type SubAgentSnapshot struct {
	Result      turnloop.SubAgentResult
	Model       string
	Messages    []sessiondb.MessageWithMeta
	Compactions []sessiondb.CompactionRecord
	Recovery    *recoverytypes.Status
}

func (s *Session) CompletedSubAgentSnapshots() []SubAgentSnapshot {
	if s == nil || s.SubAgentRunner() == nil {
		return nil
	}
	results := s.SubAgentRunner().Manager().CompletedResults()
	snapshots := make([]SubAgentSnapshot, 0, len(results))
	for _, result := range results {
		snapshot := SubAgentSnapshot{Result: result}
		if dbPath := s.completedSubAgentDBPath(result.SessionID); dbPath != "" {
			if meta, messages, compactions, err := loadSubAgentSnapshotDB(dbPath, string(result.AgentID)); err == nil {
				snapshot.Model = meta.Model
				for i := range messages {
					if messages[i].Msg.Role == "user" {
						messages[i].Meta.DisplayRole = "assignment"
						break
					}
				}
				snapshot.Messages = messages
				snapshot.Compactions = compactions
			}
		}
		if len(snapshot.Messages) == 0 && s.recoveredSubAgentMessages != nil {
			snapshot.Messages = append([]sessiondb.MessageWithMeta(nil), s.recoveredSubAgentMessages[result.SessionID]...)
		}
		snapshots = append(snapshots, snapshot)
	}
	return snapshots
}

func (s *Session) completedSubAgentDBPath(childSessionID string) string {
	childSessionID = filepath.Base(childSessionID)
	if childSessionID == "" || childSessionID == "." {
		return ""
	}
	if dir := s.SessionDir(); dir != "" {
		path := filepath.Join(dir, "subagents", childSessionID+".db")
		if _, err := os.Stat(path); err == nil {
			return path
		}
	}
	return ""
}

func loadSubAgentSnapshotDB(dbPath, agentID string) (sessiondb.SessionMeta, []sessiondb.MessageWithMeta, []sessiondb.CompactionRecord, error) {
	db, err := sessiondb.OpenAndMigrate(dbPath)
	if err != nil {
		return sessiondb.SessionMeta{}, nil, nil, err
	}
	db.SetMaxOpenConns(1)
	defer func() { _ = db.Close() }()
	meta, err := sessiondb.LoadMeta(db)
	if err != nil {
		return sessiondb.SessionMeta{}, nil, nil, err
	}
	if err := sessiondb.InterruptRunningCompactions(db, meta.ID); err != nil {
		return sessiondb.SessionMeta{}, nil, nil, err
	}
	messages, err := sessiondb.LoadMessagesWithMeta(db)
	if err != nil {
		return sessiondb.SessionMeta{}, nil, nil, err
	}
	compactions, err := sessiondb.ListCompactionRecords(db, meta.ID, agentID)
	return meta, messages, compactions, err
}

func (s *Session) HardCancel() {
	s.hardCancelled.Store(1)
	s.CancelCompaction("")
	s.orchMu.Lock()
	orchestrators := make([]*Orchestrator, 0, len(s.orchestrators))
	for _, orchestrator := range s.orchestrators {
		orchestrators = append(orchestrators, orchestrator)
	}
	s.orchMu.Unlock()
	for _, orchestrator := range orchestrators {
		orchestrator.CancelTurn()
	}
	if runner := s.SubAgentRunner(); runner != nil {
		runner.CancelAllActive()
	}
	s.logger.Info(
		"CANCEL", "hard_cancel",
		"orchestrators", len(orchestrators), "sub_agents_cancelled", s.SubAgentRunner() != nil,
	)
}

// CancelOrchestrator stops one generation and returns its journal identity
// from the same critical section. Zero targets the current turn.
func (s *Session) CancelOrchestrator(id string, generation uint64) (bool, collaboration.Run) {
	if s == nil || id == "" {
		return false, collaboration.Run{}
	}
	s.orchMu.Lock()
	orchestrator := s.orchestrators[id]
	s.orchMu.Unlock()
	if orchestrator == nil {
		if s.logger != nil {
			s.logger.Warn("AGENT", "cancel_unrouted", "orchestrator_id", id)
		}
		return false, collaboration.Run{}
	}
	cancelled, run := orchestrator.cancelTurnForGeneration(generation)
	if s.logger != nil {
		s.logger.Info("AGENT", "cancel_requested", "orchestrator_id", id, "cancelled", cancelled, "run_id", run.ID)
	}
	return cancelled, run
}

// SubmitInput registers a cancellable turn before handing it to the session
// loop, eliminating the enqueue-to-context race.
func (s *Session) SubmitInput(id string, input provider.UserInput) bool {
	if s == nil || id == "" {
		return false
	}
	if s.compactionActive(id) {
		return false
	}
	s.orchMu.Lock()
	orchestrator := s.orchestrators[id]
	s.orchMu.Unlock()
	return orchestrator != nil && orchestrator.SubmitInput(input)
}

// ResolveBlock routes a request-correlated blocking outcome to its owning
// orchestrator. Stale panels cannot resolve a later tool request.
func (s *Session) ResolveBlock(id string, response conversation.BlockResponse) bool {
	if s == nil || id == "" || response.RequestID == "" {
		return false
	}
	s.orchMu.Lock()
	orchestrator := s.orchestrators[id]
	s.orchMu.Unlock()
	if orchestrator != nil {
		return orchestrator.ResolveBlock(response)
	}
	runner := s.SubAgentRunner()
	return runner != nil && runner.ResolveBlock(turnloop.AgentID(id), response)
}

func (s *Session) isHardCancelled() bool {
	return s.hardCancelled.Load() == 1
}

// IsTurnActive reports whether this session currently owns a provider/tool
// turn. Context and journal mutation commands use it to reject unsafe overlap.
func (s *Session) IsTurnActive() bool {
	if s == nil {
		return false
	}
	if s.HasActiveTurns() {
		return true
	}
	if s.activeTurns.Load() > 0 {
		return true
	}
	if s.compactionActive("") {
		return true
	}
	s.orchMu.Lock()
	orchestrators := make([]*Orchestrator, 0, len(s.orchestrators))
	for _, orchestrator := range s.orchestrators {
		orchestrators = append(orchestrators, orchestrator)
	}
	s.orchMu.Unlock()
	for _, orchestrator := range orchestrators {
		if orchestrator.TurnActive() {
			return true
		}
	}
	return false
}

func (s *Session) clearHardCancel() {
	s.hardCancelled.Store(0)
}

// OfRootAgent returns the session that a root agent's ID names.
func OfRootAgent(agentID string) (string, bool) {
	id, number, ok := strings.Cut(agentID, "_orch_")
	return id, ok && id != "" && number != ""
}

func (s *Session) NewOrchestrator(sender EventSender) (*Orchestrator, error) {
	release, available := s.beginIdleWork()
	if !available {
		return nil, errors.New("session is reserved for core shutdown")
	}
	transferred := false
	defer func() {
		if !transferred {
			release()
		}
	}()
	// The registry lists the root under its session's root role, so the
	// workspace Errand is found as category "errand". Read it before orchMu.
	s.mu.Lock()
	rootCategory := s.selectedMainAgent
	s.mu.Unlock()
	if rootCategory == "" {
		rootCategory = CategoryDefault
	}
	s.orchMu.Lock()
	if s.closing.Load() == 1 {
		s.orchMu.Unlock()
		return nil, fmt.Errorf("session is closing")
	}
	for _, existing := range s.orchestrators {
		if existing != nil && !existing.closing.Load() {
			s.orchMu.Unlock()
			return existing, nil
		}
	}
	nextID := s.orchNextID.Add(1)
	o := NewOrchestrator(fmt.Sprintf("%s_orch_%d", s.ID, nextID), s)
	o.sender = sender

	// Initialize a runtime profile override for this orchestrator.
	// This is a fresh, empty override that starts from base config.
	s.runtimeProfile.EnsureOverride(o.ID)

	// A restored runner is attached before the orchestrator is published.
	if runner := s.SubAgentRunner(); runner != nil {
		runner.SetSender(sender)
		runner.SetOrchestratorID(o.ID)
	}

	if s.closing.Load() == 1 {
		s.orchMu.Unlock()
		s.runtimeProfile.RemoveOverride(o.ID)
		return nil, fmt.Errorf("session is closing")
	}
	var validated *sessiondb.RecoveryCheckpoint
	if s.resumed && nextID == 1 {
		s.recoveryMu.Lock()
		if checkpoint, found := s.pendingRecoveries[o.ID]; found && checkpoint.ContextOwnerID == s.sessionID {
			validated = &checkpoint
		}
		s.recoveryMu.Unlock()
	}
	registered, err := s.registerCollaboratorWithCheckpoint(context.Background(), o.ID, s.AgentName(), s.sessionID, "", rootCategory, s.db, validated)
	if err != nil {
		s.orchMu.Unlock()
		s.runtimeProfile.RemoveOverride(o.ID)
		return nil, fmt.Errorf("register workspace agent: %w", err)
	}
	o.RuntimeEpoch = registered.RuntimeEpoch
	if s.resumed {
		s.recoveryMu.Lock()
		for previousID, checkpoint := range s.pendingRecoveries {
			if checkpoint.ContextOwnerID != s.sessionID {
				continue
			}
			delete(s.pendingRecoveries, previousID)
			checkpoint.Status.AgentID = o.ID
			s.pendingRecoveries[o.ID] = checkpoint
			o.turnGeneration = max(o.turnGeneration, checkpoint.Status.Generation)
			if err := sessiondb.RebindRecoveryAgent(s.db, s.sessionID, previousID, o.ID); err != nil {
				s.recoveryMu.Unlock()
				s.orchMu.Unlock()
				s.detachCollaborator(context.Background(), o.ID)
				s.runtimeProfile.RemoveOverride(o.ID)
				return nil, fmt.Errorf("rebind passive recovery: %w", err)
			}
			break
		}
		_, hasRecovery := s.pendingRecoveries[o.ID]
		s.recoveryMu.Unlock()
		if err := s.recoverChildCollaborators(context.Background(), o.ID); err != nil {
			s.orchMu.Unlock()
			s.detachCollaborator(context.Background(), o.ID)
			return nil, fmt.Errorf("recover workspace children: %w", err)
		}
		if store := s.CollaborationStore(); store != nil {
			sequence, err := store.LatestSequence(context.Background())
			if err != nil {
				s.orchMu.Unlock()
				s.detachCollaborator(context.Background(), o.ID)
				return nil, fmt.Errorf("capture passive resume boundary: %w", err)
			}
			o.passiveThrough.Store(sequence)
		}
		if !hasRecovery {
			s.primeRecoveryArchive(o.ID)
		}
	}
	if s.orchestrators == nil {
		s.orchestrators = make(map[string]*Orchestrator)
	}
	s.orchestrators[o.ID] = o
	s.orchWg.Add(1)
	s.orchMu.Unlock()

	transferred = true
	go func() {
		defer s.orchWg.Done()
		defer release()
		s.RunOrchestrator(o, sender, release)
	}()

	return o, nil
}

func (s *Session) CloseOrchestrator(id string) {
	s.orchMu.Lock()
	o, ok := s.orchestrators[id]
	delete(s.orchestrators, id)
	if ok && s.asyncMgr != nil {
		if grant := s.asyncMgr.EndAccess(); grant != nil {
			defer func() { _ = grant.Close() }()
		}
	}
	s.orchMu.Unlock()
	if ok && o.closing.CompareAndSwap(false, true) {
		s.closePrecompaction(id)
		o.CancelTurn()
		if runner := o.subAgentRunner(); runner != nil {
			runner.CancelAllActive()
		}
		close(o.stopCh)
		o.turnMu.Lock()
		generation := o.turnGeneration
		o.turnMu.Unlock()
		o.endTurn(generation)
	}
	// Clean up the runtime profile override for this orchestrator.
	s.runtimeProfile.RemoveOverride(id)
}
