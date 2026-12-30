package workspace

import (
	"context"
	"crude/agent/sessiondb"
	"crude/types/usertext"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"crude/internal/damagedsession"
	"crude/workspace/agentstate"
	"crude/workspace/livedoc"
	"crude/workspace/projectstore"

	"crude/workspace/historyruntime"

	"crude/workspace/gitrepo"
	"crude/workspace/langserver"

	"crude/agent/capability"
	"crude/agent/collaboration"
	"crude/agent/session"
	"crude/agent/turnloop"
	"crude/internal/logger"
	"crude/types/conversation"
	"crude/workspace/localhistory"
	"crude/workspace/workstatus"
)

var errSessionDatabaseMissing = errors.New("session database unavailable")

// SessionLifecycleOperation captures resources on the serialized workspace owner.
// Run only touches the captured backend/services, never workspace collections.
// Apply installs the completed backend and its cold transcript on that owner.
type SessionLifecycleOperation struct {
	root, directory, home, sessionID, instanceID string
	cfg                                          *session.Config
	logger                                       Logger
	database                                     *DB
	collaboration                                *collaboration.Store
	capabilities                                 *capability.Service
	executions                                   *livedoc.ExecutionService
	lsp                                          *langserver.Manager
	documents                                    *livedoc.Service
	git                                          *gitrepo.Service
	status                                       *workstatus.Center
	claims                                       *turnloop.FileOwnership
	sender                                       session.EventSender
	history                                      *historyruntime.Service
	historyErr                                   error
	historyEnabled                               bool
	existing                                     *Session
	backend                                      *session.Session
	expectedAgentID                              string
	start                                        bool
	// createIfMissing lets an ensure operation replace a remembered session
	// whose database was removed, instead of failing the workspace agent.
	createIfMissing bool
	// rememberRole makes a created session persist its root role, so resume
	// restores the same role. rememberErrand records it as the workspace's one
	// Errand session.
	rememberRole   string
	rememberErrand bool
	explicitOpen   bool
	// fork, when set, writes a new saved session before it is opened: a copy
	// of an open session, or an import from an agent program. The operation
	// then names that new session.
	fork   func(context.Context) error
	once   sync.Once
	result SessionLifecycleResult
}

type SessionLifecycleResult struct {
	Err             error
	owner           *Session
	views           []conversation.Message
	children        []preparedSubAgent
	cold            bool
	agentID         string
	registryErr     error
	gate            *lifecycleEventGate
	expectedAgentID string
	// errandSessionID is the exact session recorded as the workspace's Errand.
	errandSessionID string
	// pendingRestores are Local History restore notifications this resumed
	// session never received. The worker reads them: retention can hold the
	// history store for seconds, and the installing owner must not wait on it.
	pendingRestores    []localhistory.RestoreResult
	pendingRestoresErr error
}

// Cold runtimes may announce retained recovery immediately. Keep that evidence
// until inventory exists, then reduce it on the installing owner, in order.
type lifecycleEventGate struct {
	mu       sync.Mutex
	sender   session.EventSender
	events   []turnloop.AgentEvent
	open     bool
	overflow bool
}

// errSessionSettings means that no settings are loaded for a new session.
const errSessionSettings = usertext.InputError("Crude could not load its settings. Restart Crude, then try again.")

func (g *lifecycleEventGate) SendAgentEvent(kind string, data any) {
	g.SendAgentEventWithID(kind, data, "")
}
func (g *lifecycleEventGate) SendAgentEventWithID(kind string, data any, id string) {
	g.SendAgentEventEnvelope(turnloop.AgentEvent{Type: kind, Data: data, AgentID: id})
}
func (g *lifecycleEventGate) SendAgentEventEnvelope(event turnloop.AgentEvent) {
	g.mu.Lock()
	if !g.open {
		if len(g.events) == 1024 {
			g.overflow = true
			g.mu.Unlock()
			return
		}
		g.events = append(g.events, event)
		g.mu.Unlock()
		return
	}
	g.mu.Unlock()
	g.sender.SendAgentEventEnvelope(event)
}
func (g *lifecycleEventGate) activate(w *Workspace) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, event := range g.events {
		w.ApplyAgentEvent(agentstate.Event{Type: event.Type, Data: event.Data, AgentID: event.AgentID, Identity: event.Identity})
	}
	g.events = nil
	g.open = true
}

func (w *Workspace) PrepareAgentSession(sessionID string) (*SessionLifecycleOperation, error) {
	if w == nil || w.sessionCfg == nil {
		return nil, errSessionSettings
	}
	if w.sender == nil {
		return nil, errors.New("Session event transport is unavailable")
	}
	op, err := w.prepareSessionLifecycle(sessionID, w.sessionCfg, w.homeDir, true)
	if err == nil {
		op.explicitOpen = sessionID != ""
	}
	return op, err
}

// EnsureSessionResources opens the services shared by session workers. An
// in-process shell has no core factory, so it runs this before owner capture.
func (w *Workspace) EnsureSessionResources(ctx context.Context) error {
	if w.sessionCfg == nil {
		return errSessionSettings
	}
	return w.ensureSessionServices(ctx)
}

func (w *Workspace) ensureSessionServices(ctx context.Context) error {
	if err := w.ensureWorkspacePersistence(); err != nil {
		return fmt.Errorf("workspace persistence unavailable: %w", err)
	}
	if err := w.ensureCapabilities(ctx); err != nil {
		return err
	}
	return w.ensureExecutions()
}

func (w *Workspace) prepareSessionLifecycle(id string, cfg *session.Config, home string, start bool) (*SessionLifecycleOperation, error) {
	if cfg == nil {
		return nil, errSessionSettings
	}
	// Exceptional startup repair remains serialized: it replaces workspace-wide
	// services. Normal configured workspace lifetimes already have these resources.
	if err := w.ensureSessionServices(context.Background()); err != nil {
		return nil, err
	}
	configuration := *cfg
	configuration.AccountManager = nil
	raw, err := json.Marshal(configuration)
	if err != nil {
		return nil, err
	}
	var captured session.Config
	if err := json.Unmarshal(raw, &captured); err != nil {
		return nil, err
	}
	captured.AccountManager = cfg.AccountManager
	op := &SessionLifecycleOperation{root: w.RootPath, directory: w.WorkspaceDir, home: home,
		sessionID: id, instanceID: w.instanceID, cfg: &captured, logger: w.Logger,
		database: w.WorkspaceDB, collaboration: w.Collaboration, capabilities: w.Capabilities, executions: w.Executions, lsp: w.LSPMgr, documents: w.LiveDocuments, git: w.Git, status: w.Status,
		claims: w.FileOwnership, sender: w.sender, history: w.HistoryService,
		historyErr: w.localHistoryErr, historyEnabled: w.EffectiveAppSettings().LocalHistory.EnabledValue(),
		existing: w.SessionsByID[id], start: start}
	if op.existing != nil {
		op.backend = op.existing.backend
		op.expectedAgentID = op.existing.AgentID
		if op.backend == nil {
			return nil, errors.New("session backend is unavailable")
		}
	}
	return op, nil
}

// PrepareForkSession validates the open source session on the owner and
// returns an operation that copies it into a new saved session and opens that
// session like any other. The source keeps running unchanged.
func (w *Workspace) PrepareForkSession(sourceID string) (*SessionLifecycleOperation, error) {
	source := w.SessionsByID[sourceID]
	if source != nil && source.Incognito {
		return nil, errors.New("you cannot fork an Incognito session")
	}
	if source == nil || source.backend == nil {
		return nil, errors.New("only an open session can be forked")
	}
	if w.sessionCfg == nil {
		return nil, errSessionSettings
	}
	if w.sender == nil {
		return nil, errors.New("Session event transport is unavailable")
	}
	id := logger.NewSessionID()
	path, err := projectstore.SessionDBPath(w.RootPath, id)
	if err != nil {
		return nil, err
	}
	op, err := w.prepareSessionLifecycle(id, w.sessionCfg, w.homeDir, true)
	if err != nil {
		return nil, err
	}
	backend := source.backend
	op.fork = func(context.Context) error { return backend.Fork(filepath.Dir(path), id) }
	return op, nil
}

// ForkAgentSession forks an open session and registers the new one's runtime
// without selecting it in any shell.
func (w *Workspace) ForkAgentSession(sourceID string) *NewSessionResult {
	op, err := w.PrepareForkSession(sourceID)
	if err != nil {
		return &NewSessionResult{Error: err.Error(), Reason: usertext.Reason(err)}
	}
	return w.ApplyAgentSession(op.Run(context.Background()))
}

func (op *SessionLifecycleOperation) Run(ctx context.Context) SessionLifecycleResult {
	op.once.Do(func() {
		op.result = op.run(ctx)
		if op.explicitOpen {
			op.recordOpen(ctx, &op.result)
		}
	})
	return op.result
}

// Record only a saved session that was successfully opened. Keep this on the
// lifecycle worker, before the core publishes the changed registry.
func (op *SessionLifecycleOperation) recordOpen(ctx context.Context, result *SessionLifecycleResult) {
	if result.Err != nil || !result.cold || result.owner == nil || op.sessionID == "" || ctx.Err() != nil {
		return
	}
	if err := op.database.recordSessionOpen(ctx, result.owner.SessionID, time.Now()); err != nil {
		result.registryErr = errors.Join(result.registryErr, fmt.Errorf("record session open: %w", err))
	}
}

func (op *SessionLifecycleOperation) run(ctx context.Context) (result SessionLifecycleResult) {
	if err := ctx.Err(); err != nil {
		result.Err = err
		return
	}
	owner := op.existing
	if owner == nil {
		var backend *session.Session
		var err error
		created := false
		root := filepath.Join(op.directory, "sessions")
		if op.sessionID != "" && op.database.SettingContext(ctx, clearPendingPrefix+op.sessionID) != "" {
			result.Err = errors.New("this session was cleared. It cannot be reopened")
			return
		}
		if op.fork != nil {
			if err := op.fork(ctx); err != nil {
				result.Err = err
				return
			}
		}
		create := op.sessionID == ""
		resumed := false
		if !create {
			path, pathErr := projectstore.SessionDBPath(op.root, op.sessionID)
			if pathErr != nil {
				result.Err = pathErr
				return
			}
			if _, statErr := os.Stat(path); statErr == nil {
				backend, err = session.ResumeSessionWithDir(path, op.cfg, op.home, root)
				resumed = err == nil && op.fork == nil
				if err == nil && op.rememberRole != "" && backend.SettingsSnapshot().SessionMainAgent != op.rememberRole {
					// The saved session now belongs to a different root role.
					// Keep that user choice and make the missing role session.
					backend.Close()
					backend, err = nil, nil
					create, resumed = true, false
				}
			} else if op.createIfMissing && errors.Is(statErr, os.ErrNotExist) {
				create = true
			} else if errors.Is(statErr, os.ErrNotExist) {
				err = fmt.Errorf("%w: %w", errSessionDatabaseMissing, statErr)
			} else {
				err = fmt.Errorf("session database unavailable: %w", statErr)
			}
		}
		if err == nil && create {
			op.sessionID = ""
			backend, err = session.NewWithSessionDir("", op.cfg, op.home, root)
			created = err == nil
		}
		if err != nil {
			result.Err = err
			return
		}
		if op.rememberRole != "" && created {
			settings := backend.SettingsSnapshot()
			settings.SessionMainAgent = op.rememberRole
			if _, err := backend.SaveSettingsSnapshot(settings); err != nil {
				backend.Close()
				result.Err = fmt.Errorf("persist session role: %w", err)
				return
			}
		}
		if op.rememberErrand {
			// Retain the identity, not a permission override. Errand uses
			// the same configured review policy as any other session.
			backend.Retain()
		}
		backend.SetWorkDir(op.root)
		backend.SetMemoryStore(op.database.Memory)
		backend.SetCollaboration(op.collaboration, op.instanceID)
		backend.SetCapabilities(op.capabilities, op.claims)
		if op.executions != nil {
			backend.SetExecutionService(op.executions)
		}
		if op.documents != nil {
			backend.SetWorkingSet(op.documents.WorkingSetBrief)
			docs := op.documents
			backend.SetOpenDocuments(func(path string) (string, bool) {
				snapshot, ok := docs.SnapshotIfOpen(path)
				if !ok {
					return "", false
				}
				return string(snapshot.Text), true
			})
		}
		if op.git != nil {
			backend.SetWorkingTree(op.git.WorkingTreeBrief)
		}
		if op.status != nil {
			backend.SetAgentStatus(op.status.Agent)
		}
		if op.lsp != nil {
			backend.SetCodeIntelligence(op.lsp)
		}
		if op.history != nil {
			backend.SetHistoryHooks(op.history.BeginMessage, op.history.EndMessage)
			backend.SetHistoryContinuationHooks(op.history.BeginContinuation, op.history.EndContinuation)
			backend.SetHistoryMutationHook(op.history.RecordAgentMutation)
		} else {
			backend.SetHistoryHooks(func(context.Context, string, string) error {
				if !op.historyEnabled {
					return localhistory.ErrDisabled
				}
				if op.historyErr != nil {
					return fmt.Errorf("local history is required but unavailable: %w", op.historyErr)
				}
				return errors.New("local history is required but unavailable")
			}, nil)
		}
		owner = NewSession(backend.SessionID(), backend.SessionDir(), backend.DB(), op.logger)
		owner.attachBackend(backend)
		owner.CanIncognito = created && !op.rememberErrand && op.fork == nil
		owner.installSettings(backend.SettingsSnapshots())
		result.cold = true
		result.registryErr = op.database.RegisterSession(owner.SessionID, op.root, filepath.Base(op.root), backend.ModelName(), backend.SettingsSnapshot().ProviderID)
		if source, ok, err := sessiondb.LoadImported(context.Background(), backend.DB()); err == nil && ok {
			// The session holds a session of another agent: the session list
			// marks it and finds it by that agent's name.
			if err := op.database.SetSetting(importedFromPrefix+owner.SessionID, source.SourceName); err != nil {
				result.registryErr = errors.Join(result.registryErr, fmt.Errorf("record the source of an imported session: %w", err))
			}
		}
		if op.rememberErrand {
			if err := op.database.SetSetting(workspaceErrandSessionKey, owner.SessionID); err != nil {
				result.registryErr = errors.Join(result.registryErr, fmt.Errorf("remember workspace Errand: %w", err))
			}
			result.errandSessionID = owner.SessionID
		}
		if op.sessionID == "" || op.fork != nil {
			_ = op.database.SetAgentName(owner.SessionID, backend.AgentName())
		}
		// Restore notifications belong to an existing session ID. A created or
		// forked session has none, so it never touches the history store.
		if resumed && op.history != nil {
			result.pendingRestores, result.pendingRestoresErr = op.history.PendingRestoreNotifications(owner.SessionID)
		}
	}
	result.owner = owner
	result.expectedAgentID = op.expectedAgentID
	if op.start {
		backend := op.backend
		sender := op.sender
		if result.cold {
			backend = owner.backend
			result.gate = &lifecycleEventGate{sender: op.sender}
			sender = result.gate
		}
		orch, err := backend.NewOrchestrator(sender)
		if err != nil {
			result.Err = err
			if result.cold {
				owner.backend.Close()
			}
			return result
		}
		if result.gate != nil {
			result.gate.mu.Lock()
			overflow := result.gate.overflow
			result.gate.mu.Unlock()
			if overflow {
				backend.Close()
				result.Err = errors.New("session startup event buffer exhausted")
				return result
			}
		}
		// Existing frontend values must remain owner-thread-only.
		result.agentID = orch.ID
		if result.cold && op.sessionID != "" {
			// The temporary reader owns no shared collections or lifecycle state.
			reader := &Workspace{Logger: op.logger}
			result.views = reader.prepareSessionHydration(ctx, owner, result.agentID)
			children := owner.backend.CompletedSubAgentSnapshots()
			children = append(children, owner.backend.PendingSubAgentSnapshots()...)
			result.children = prepareSubAgentViews(ctx, children, backend.CollaborationStore(), op.logger)
		}
	}
	if err := ctx.Err(); err != nil {
		result.Err = err
		if result.cold {
			owner.backend.Close()
		}
	}
	return result
}

func (w *Workspace) installSessionLifecycle(result SessionLifecycleResult) {
	if result.Err != nil && result.cold && result.owner != nil && result.owner.backend.Pruned() && w.WorkspaceDB != nil {
		// A failed new session closed as empty; its registry row must not outlive it.
		if err := w.WorkspaceDB.ForgetSession(result.owner.SessionID); err != nil {
			w.noteRegistryErr("session_forget_failed", err)
		}
	}
	if result.Err != nil || result.owner == nil {
		return
	}
	owner := result.owner
	if result.cold && w.SessionsByID[owner.SessionID] == nil {
		w.addSession(owner)
		// History notification retry and live setting policy keep their existing
		// authoritative owner; Run does not invoke callbacks over workspace maps.
		w.bindSessionHistory(owner.backend)
		owner.backend.StartMemoryMaintenance()
		w.deliverPendingHistoryNotifications(owner.SessionID, result.pendingRestores, result.pendingRestoresErr)
		w.noteRegistryErr("session_register_failed", result.registryErr)
	}
}

// DiscardAgentSession closes only an uninstalled, newly opened backend. The
// caller has joined the worker and still owns the original registry.
func (w *Workspace) DiscardAgentSession(result SessionLifecycleResult) {
	if result.cold && result.owner != nil && w.SessionsByID[result.owner.SessionID] != result.owner {
		result.owner.backend.Close()
		persistSessionRegistry(w.WorkspaceDB, w.RootPath, result.owner, nil, w.noteRegistryErr)
	}
}

func (w *Workspace) ApplyAgentSession(result SessionLifecycleResult) *NewSessionResult {
	if result.Err != nil {
		return &NewSessionResult{
			Error: result.Err.Error(), Reason: usertext.Reason(result.Err), Damaged: errors.Is(result.Err, damagedsession.Err),
			Missing:      errors.Is(result.Err, errSessionDatabaseMissing),
			NeedsAccount: errors.Is(result.Err, session.ErrAccountRequired), NeedsModel: errors.Is(result.Err, session.ErrModelRequired),
		}
	}
	if result.owner == nil || result.cold && w.SessionsByID[result.owner.SessionID] != nil && w.SessionsByID[result.owner.SessionID] != result.owner {
		return &NewSessionResult{Error: "Session owner changed"}
	}
	if !result.cold && (w.SessionsByID[result.owner.SessionID] != result.owner || result.owner.AgentID != result.expectedAgentID) {
		return &NewSessionResult{Error: "Session runtime changed during open"}
	}
	w.installSessionLifecycle(result)
	owner := result.owner
	if owner == nil || w.SessionsByID[owner.SessionID] != owner {
		return &NewSessionResult{Error: "Session owner changed"}
	}
	if result.errandSessionID != "" {
		w.errandSessionID = result.errandSessionID
	}
	owner.AgentID = result.agentID
	if owner.AgentID == "" {
		// A warm frontend without a runtime is rare, but the backend factory is
		// idempotent and the completed operation has already registered it.
		return &NewSessionResult{Error: "Session runtime is unavailable"}
	}
	w.SessionsByAgent[owner.AgentID] = owner
	if node := w.RegisterAgentRoot(owner.AgentID); node != nil && node.State != nil && node.State.Goal == nil {
		// Later goal events describe changes from this restored goal.
		if goal, ok := w.GoalForAgent(owner.AgentID); ok {
			node.State.Goal = &goal
		}
	}
	if result.cold && !owner.hydrated {
		w.installSessionHydration(owner, result.views)
	}
	if result.cold {
		w.installPreparedSubAgents(owner.AgentID, owner, result.children)
	}
	if result.gate != nil {
		result.gate.activate(w)
	}
	return &NewSessionResult{SessionID: owner.SessionID, OrchID: owner.AgentID}
}
