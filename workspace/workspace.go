package workspace

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"crude/internal/network"
	"crude/types/usertext"
	"crude/workspace/agentstate"
	"crude/workspace/editorprediction"
	"crude/workspace/eventbus"
	"crude/workspace/fileops"
	"crude/workspace/livedoc"
	"crude/workspace/projectstore"
	"crude/workspace/subpane"

	"crude/workspace/historyruntime"
	"crude/workspace/projectcontext"
	"crude/workspace/workstatus"

	"crude/workspace/docsave"
	"crude/workspace/langserver"

	"crude/workspace/gitrepo"

	"crude/workspace/kernelruntime"
	"crude/workspace/terminalruntime"

	"crude/agent/capability"
	"crude/agent/collaboration"
	"crude/agent/session"
	"crude/agent/turnloop"
	"crude/insight/textindex"
	captypes "crude/types/capability"
	"crude/types/setting"
	"crude/types/statuscenter"
	"crude/workspace/fileio"
	"crude/workspace/folderkind"
	"crude/workspace/localhistory"
	"crude/workspace/tempfiles"
)

// NewSessionResult identifies the orchestrator created by a launcher action.
// Turn input, blocking responses, human steering, and cancellation are routed through
// generation-bound Workspace methods rather than cross-layer channels.
type NewSessionResult struct {
	SessionID    string
	OrchID       string
	Error        string // Diagnostic text; empty after a success.
	Reason       string // What the person reads about Error, if Crude knows it.
	NeedsAccount bool
	NeedsModel   bool
	Missing      bool // Only the requested session database was not found.
	Damaged      bool // The session remains listed but must not be opened.
	// Busy means other session work or a history restore held admission.
	// Nothing was created; the same request can be sent again later.
	Busy bool
}

// Workspace composes the services retained for one project root: sessions,
// canonical documents, analysis, repository operations, and terminals. It
// owns project settings and metadata under CRUDE_HOME. The core owns admission
// and connection lifetimes. Each shell owns its tabs, focus, and unsent drafts.
type Workspace struct {
	// route is how everything in this workspace reaches the network.
	route *network.Route

	// eventBus publishes workspace-originated events to the active frontend.
	eventBus *eventbus.Bus

	// RootPath is the absolute path to the project directory this workspace
	// is rooted at. The file tree, LSP manager, and file watcher all key
	// off this path.
	RootPath         string
	entry            setting.Entry
	deferredAnalysis chan struct{} // Closed once a top-level actor needs project analysis.
	analysisActive   bool

	// Workspace-level persistence            ─
	//
	// Each workspace has its own SQLite database for project-scoped
	// metadata that persists across sessions: workspace settings,
	// session registry, usage statistics. This is separate from
	// per-conversation session databases.

	// WorkspaceDB is the workspace-level database. Stores workspace
	// settings, session registry, and project metadata. Created in
	// NewWorkspace from the project directory's hash-based path.
	WorkspaceDB *DB

	// WorkspaceDir is the dedicated folder for this workspace.
	// Layout: ~/.crude/workspaces/<hash>/
	WorkspaceDir string

	// LocalHistory owns immutable project snapshots and restore plans. Capture
	// scheduling remains opt-in until the watcher/settings phase is enabled.
	LocalHistory    *localhistory.Store
	HistoryService  *historyruntime.Service
	localHistoryErr error

	// ── Managers (workspace-scoped) ──
	//
	// Each manager is the single source of truth for its concern. All are
	// created in NewWorkspace and live for the workspace's lifetime.

	// AgentMgr owns the agent tree (orchestrator + sub-agents). Each
	// AgentNode.State is a *Session (frontend session for one agent).
	AgentMgr *agentstate.Manager

	// PaneMgr owns the sub-pane display state (thinking panes, agent panes).
	// Sub-panes are rendered inline in the parent agent's message list.
	PaneMgr *subpane.PaneManager

	// LSPMgr owns all LSP server connections for this workspace's root
	// directory. One langserver.Manager per workspace (rooted at RootPath).
	LSPMgr *langserver.Manager

	// ProjectContext owns passive artifact observations across shell attachments.
	// It is not document text, a second LSP fleet or an execution authority.
	ProjectContext *projectcontext.Service

	// ProjectSearch owns Find in Files execution identity and cancellation.
	// The TUI owns query/result presentation only.
	ProjectSearch *ProjectSearchService

	// FileOps owns all filesystem mutations for this workspace.
	// Every file creation, deletion, rename, and LSP workspace edit
	// goes through this service. Callers own the returned operation results.
	FileOps *fileops.Service

	// Git owns source-control reads and mutations for this workspace.
	// Frontends consume neutral snapshots and never execute Git directly.
	Git              *gitrepo.Service
	Capabilities     *capability.Service
	Collaboration    *collaboration.Store
	FileOwnership    *turnloop.FileOwnership
	capabilityMu     sync.RWMutex
	collaborationErr error
	instanceID       string
	// Documents is the single scheduler and disk-commit authority for editor
	// buffers in this workspace.
	Documents     *docsave.Service
	LiveDocuments *livedoc.Service
	// TextIndex is the in-memory text index of the project. The core starts
	// it with the file watch; Find in Files and suggestions read it.
	TextIndex *textindex.Index
	// suggestions owns Errand's editor suggestion requests.
	suggestions *editorprediction.Service
	Executions  *livedoc.ExecutionService

	// TermMgr owns in-app PTY sessions (the terminal multiplexer).
	TermMgr *terminalruntime.Manager
	// Terminals owns the one parser/reply state for every PTY. Shells consume
	// immutable projections; they never parse a second reply-capable byte stream.
	Terminals *terminalruntime.Service
	// Kernels owns the Jupyter kernels of notebooks. A kernel outlives the
	// notebook tab that started it; it stops with the workspace.
	Kernels *kernelruntime.Service
	// Status retains typed workspace-scoped lifecycle, activity, issue, and
	// notification projections. Resource managers remain authoritative.
	Status             *workstatus.Center
	registryCostWriter *registryCostWriter
	// stopTempCleanup ends the cleanup of the agents' temporary folders.
	stopTempCleanup func()

	// ── Sessions
	//
	// The workspace owns all AI conversations for this project. Sessions
	// is the canonical list; SessionsByID indexes by session ID for fast
	// lookup. Selection belongs to each shell, not this runtime.

	// Sessions is the canonical list of all frontend sessions in this workspace.
	Sessions []*Session

	// SessionsByID indexes sessions by their session ID.
	SessionsByID map[string]*Session

	// SessionsByAgent maps every live orchestrator to its frontend session.
	// A session may own more than one orchestrator over its lifetime.
	SessionsByAgent map[string]*Session

	// errandSessionID is the workspace's one Errand session. It is persisted in
	// workspace_metadata so a restart reopens the existing agent instead of
	// creating another one. The zero value means Errand has not been created.
	errandSessionID string

	// Agent admission and snapshots share the workspace's serialized owner.
	// These are runtime facts, never a client's selected tab or pane geometry.
	agentRevision uint64
	agentPrompts  map[string]agentstate.Prompt

	// ── Backend session config (set by app layer)
	//
	// These carry the backend knowledge needed to create/resume sessions
	// without callback indirection. Set once during app.Run().

	// sessionCfg is the session config derived from app config.
	sessionCfg *session.Config
	openRouter openRouterCache

	// appDefaults is the application-layer settings snapshot supplied by
	// app/ from ~/.crude/config.json. Workspace overrides layer on top.
	appDefaults setting.App
	// The factory worker and successful preference publications install this
	// observation. Actor reads never inspect the filesystem to derive settings.
	analysisRootIdentity string
	analysisRootChecked  bool

	// homeDir is the user's home directory.
	homeDir string

	// sender is the EventSender (the TUI) for starting orchestrators.
	// Set after TUI creation.
	sender session.EventSender

	// OnAppSettingsSave persists application-layer settings to config.json.
	// Workspace overrides are stored separately in workspace.db.
	OnAppSettingsSave func(s setting.App) (setting.App, error)
	// OnAppAccountChange persists one application account without writing other
	// settings drafts. The app layer owns the config file and account manager.
	OnAppAccountChange func(change setting.AccountChange) error
	// Core commits return an immutable durable snapshot. Only the serialized
	// workspace owner publishes it; workers must never call SetAppDefaults.
	OnAppAccountCommit     func(setting.AccountChange) (setting.App, error)
	OnAppPreferencesCommit func(edits []setting.Edit) (setting.App, error)
	// OnAppCapabilityRegistration persists one service-initiated application
	// capability registration. The app layer owns config.json, so it applies the
	// shared registration owner under its config lock rather than replacing
	// sibling registrations with a stale snapshot.
	OnAppCapabilityRegistration func(change captypes.RegistrationChange) (captypes.Settings, error)

	// ── Shared state (references, not owned)
	//
	// These are references to objects shared with the TUI layer.

	// Logger is the global logger.
	Logger Logger

	// InitialModelName is startup display metadata, not a selected session.
	InitialModelName string

	// InitialSettings is the neutral settings snapshot supplied by the app
	// layer. The TUI may use it to initialize its presentation state.
	InitialSettings setting.Settings

	// Username is the resolved username (for message attribution).
	Username string

	// StartTime is when this workspace was created.
	StartTime time.Time

	// registryErr holds the most recent non-fatal workspace_sessions
	// registry write failure (RegisterSession / SyncSessionMeta / CloseSession).
	// Cleared on the next successful registry write. Session create/resume
	// must not fail because of this; it is surfaced for logging/UI only.
	registryErr    error
	persistenceMu  sync.Mutex
	workspaceDBErr error
	startupIssues  []statuscenter.OperationIssue
}

// SetEventBus connects workspace services to the workspace-to-frontend event path.
func (w *Workspace) SetEventBus(bus *eventbus.Bus) {
	w.eventBus = bus
	if w.TermMgr != nil {
		w.setTerminalEventSink(bus)
	}
	if w.HistoryService != nil {
		if bus == nil {
			w.HistoryService.SetEventSink(nil)
		} else {
			w.HistoryService.SetEventSink(bus.Send)
		}
	}
	if w.Documents != nil {
		w.Documents.SetDelivery(documentSaveDelivery(bus))
	}
}

func documentSaveDelivery(bus *eventbus.Bus) func(context.Context, docsave.Due) {
	if bus == nil {
		return nil
	}
	return func(ctx context.Context, due docsave.Due) { bus.SendContext(ctx, due) }
}

// EnsureDocumentSaves prepares the local save owner when an attachment needs it.
func (w *Workspace) EnsureDocumentSaves(bus *eventbus.Bus) *docsave.Service {
	if w.Documents == nil {
		w.Documents = docsave.New()
		w.Documents.SetDelivery(documentSaveDelivery(bus))
	}
	return w.Documents
}

// NewWorkspace creates an empty workspace rooted at the given directory.
//
// Parameters:
//   - rootPath: the project directory (file tree root, LSP root). If empty,
//     the current working directory is used.
//   - modelName, username: display metadata.
//   - initial: the initial settings snapshot.
//   - lg: the logger.
//
// Sessions are created separately via Bootstrap() / CreateSession() /
// ResumeSession(). This constructor only prepares the workspace shell.
func NewWorkspace(
	rootPath string,
	modelName string,
	username string,
	initial setting.Settings,
	lg Logger,
) *Workspace {
	if rootPath == "" {
		rootPath, _ = os.Getwd()
	}

	lspMgr := langserver.New(lg)
	lspMgr.SetWorkspaceRoot(rootPath)

	// Initialize workspace-level persistence. Each workspace gets a
	// dedicated folder and database based on the project directory hash.
	wsDir, wsErr := projectstore.Dir(rootPath)
	if wsErr != nil {
		lg.Warn("WORKSPACE", "dir_create_failed", "error", wsErr.Error())
	}
	wsDB, dbErr := OpenWorkspaceDB(rootPath)
	if dbErr != nil {
		lg.Warn("WORKSPACE", "db_open_failed", "error", dbErr.Error())
	}
	errandSessionID := ""
	if wsDB != nil {
		wsDB.recoverUnclosedSessions(rootPath, func(operation string, err error) {
			lg.Warn("WORKSPACE", operation, "error", err.Error())
		})
		errandSessionID = wsDB.Setting(workspaceErrandSessionKey)
	}
	location, classificationErr := folderkind.Inspect(rootPath)

	instanceID := collaboration.NewInstanceID()
	var collaborationStore *collaboration.Store
	var collaborationErr error
	if wsDB != nil {
		collaborationStore, collaborationErr = wsDB.AttachCollaboration(
			projectstore.CanonicalPath(rootPath), filepath.Join(wsDir, "collaboration-locks"),
		)
		if collaborationErr != nil {
			lg.Warn("WORKSPACE", "collaboration_open_failed", "error", collaborationErr.Error())
		}
	}

	route := new(network.Route)
	ws := &Workspace{
		route:              route,
		RootPath:           rootPath,
		WorkspaceDir:       wsDir,
		WorkspaceDB:        wsDB,
		entry:              setting.Entry{FolderKind: location.Kind},
		AgentMgr:           agentstate.NewManager(),
		PaneMgr:            subpane.NewPaneManager(),
		LSPMgr:             lspMgr,
		ProjectSearch:      NewProjectSearchService(),
		FileOps:            fileops.New(rootPath, lg),
		Git:                gitrepo.New(rootPath),
		Collaboration:      collaborationStore,
		collaborationErr:   collaborationErr,
		instanceID:         instanceID,
		FileOwnership:      turnloop.NewFileOwnership(),
		Documents:          docsave.New(),
		TermMgr:            terminalruntime.NewManager(rootPath),
		Kernels:            newKernelService(lg, route),
		Status:             workstatus.New(workspaceSQLDB(wsDB), lg),
		registryCostWriter: newRegistryCostWriter(wsDB, lg),
		Sessions:           make([]*Session, 0),
		SessionsByID:       make(map[string]*Session),
		SessionsByAgent:    make(map[string]*Session),
		errandSessionID:    errandSessionID,
		Logger:             lg,
		InitialModelName:   modelName,
		InitialSettings:    initial,
		Username:           username,
		StartTime:          time.Now(),
		workspaceDBErr:     dbErr,
	}
	if classificationErr != nil {
		ws.localHistoryErr = classificationErr
	} else if location.Kind == "" || ws.EffectiveAppSettings().LocalHistory.EnabledValue() {
		ws.LocalHistory, ws.localHistoryErr = openLocalHistory(rootPath, wsDir)
		if ws.LocalHistory != nil {
			ws.HistoryService = historyruntime.New(rootPath, ws.LocalHistory, lg)
		}
	}
	ws.TermMgr.SetRoute(route)
	ws.LSPMgr.SetRoute(route)
	ws.applyRoute()
	ws.Terminals, _ = terminalruntime.NewService(ws.TermMgr) // newly allocated, empty manager
	if ws.Terminals != nil && wsDir != "" {
		ws.Terminals.SetRevivalPath(filepath.Join(wsDir, "terminal-buffers.json"))
	}
	ws.LiveDocuments = livedoc.New(rootPath, ws.Documents, ws.LSPMgr, workspaceSQLDB(wsDB))
	ws.ProjectContext = projectcontext.New(rootPath, ws.LiveDocuments.Insight.Generation())
	ws.installSuggestions(rootPath, wsDB)

	ws.queuePersistenceStartupIssues()

	return ws
}

// ensureWorkspacePersistence repairs a transient startup open failure before
// any session can begin. Memory and the session registry are mandatory parts
// of a workspace session; silently launching without them creates a degraded
// runtime that cannot self-heal later.
func (w *Workspace) ensureWorkspacePersistence() error {
	if w == nil {
		return fmt.Errorf("workspace is nil")
	}
	w.persistenceMu.Lock()
	defer w.persistenceMu.Unlock()
	if w.instanceID == "" {
		w.instanceID = collaboration.NewInstanceID()
	}
	if w.WorkspaceDB != nil && w.WorkspaceDB.Memory != nil {
		if w.Collaboration != nil {
			return nil
		}
		store, err := w.WorkspaceDB.AttachCollaboration(
			projectstore.CanonicalPath(w.RootPath), filepath.Join(w.WorkspaceDir, "collaboration-locks"),
		)
		if err != nil {
			w.collaborationErr = err
			return fmt.Errorf("attach collaboration runtime: %w", err)
		}
		w.Collaboration = store
		w.collaborationErr = nil
		return nil
	}

	previousErr := w.workspaceDBErr
	db, err := OpenWorkspaceDB(w.RootPath)
	if err != nil {
		w.workspaceDBErr = err
		return err
	}
	oldDB := w.WorkspaceDB
	oldStatus := w.Status
	oldWriter := w.registryCostWriter
	oldErrandSessionID := w.errandSessionID
	w.WorkspaceDB = db
	w.workspaceDBErr = nil
	w.errandSessionID = db.Setting(workspaceErrandSessionKey)
	collaborationStore, collaborationErr := db.AttachCollaboration(
		projectstore.CanonicalPath(w.RootPath), filepath.Join(w.WorkspaceDir, "collaboration-locks"),
	)
	if collaborationErr != nil {
		_ = db.Close()
		w.WorkspaceDB = oldDB
		w.workspaceDBErr = previousErr
		w.errandSessionID = oldErrandSessionID
		return fmt.Errorf("restore collaboration runtime: %w", collaborationErr)
	}
	w.Collaboration = collaborationStore
	w.collaborationErr = nil
	if w.LiveDocuments != nil {
		w.LiveDocuments.AttachStateIfEmpty(db.DB)
	}
	for _, frontendSession := range w.Sessions {
		if frontendSession != nil && frontendSession.backend != nil {
			frontendSession.backend.SetMemoryStore(db.Memory)
			frontendSession.backend.StartMemoryMaintenance()
		}
	}
	w.Status = workstatus.New(workspaceSQLDB(db), w.Logger)
	w.registryCostWriter = newRegistryCostWriter(db, w.Logger)
	if oldWriter != nil {
		oldWriter.Close()
	}
	if oldStatus != nil {
		oldStatus.Close()
	}
	if oldDB != nil {
		_ = oldDB.Close()
	}
	if w.Logger != nil {
		w.Logger.Info("WORKSPACE", "persistence_recovered", "had_startup_error", previousErr != nil)
	}
	status := w.Status
	bus := w.eventBus
	go func() {
		if err := status.Hydrate(); err != nil {
			if w.Logger != nil {
				w.Logger.Warn("STATUS", "notification_hydrate_failed", "error", err.Error())
			}
			return
		}
		if bus != nil {
			bus.Send(StatusCenterHydratedMsg{})
		}
	}()
	return nil
}

// WorkspaceRoot returns the project root path (alias for RootPath).
// Provided as a method for interface compatibility.
func (w *Workspace) WorkspaceRoot() string {
	return w.RootPath
}

// Close shuts down the workspace and releases all resources.
// This includes closing the workspace database and stopping LSP connections.
// Called when the IDE instance is shutting down.
func (w *Workspace) Close() {
	w.capabilityMu.Lock()
	defer w.capabilityMu.Unlock()
	w.endTemporaryCleanup()
	w.CloseAllSessions()
	w.ProjectSearch.Close()
	if err := CloseExecutionHistory(w); err != nil {
		w.Logger.Warn("HISTORY", "execution_history_close_failed", "error", err.Error())
	}
	w.closeSuggestions()
	if w.LiveDocuments != nil {
		w.LiveDocuments.Close()
	}
	if w.Documents != nil {
		w.Documents.Close()
	}
	if w.Capabilities != nil {
		w.Capabilities.Close()
	}
	if w.Terminals != nil {
		w.Terminals.CloseAll()
	} else if w.TermMgr != nil {
		w.TermMgr.CloseAll()
	}
	if w.Kernels != nil {
		w.Kernels.Close()
	}
	if w.LSPMgr != nil {
		w.LSPMgr.Close()
	}
	if w.ProjectContext != nil {
		w.ProjectContext.Close()
	}
	if w.Status != nil {
		w.Status.Close()
		w.Status = nil
	}
	if w.registryCostWriter != nil {
		w.registryCostWriter.Close()
		w.registryCostWriter = nil
	}
	if w.Collaboration != nil {
		_ = w.Collaboration.Close()
		w.Collaboration = nil
	}
	if w.WorkspaceDB != nil {
		_ = w.WorkspaceDB.Close()
		w.WorkspaceDB = nil
	}
	if w.HistoryService != nil {
		w.HistoryService.Stop()
		w.HistoryService = nil
	}
	if w.LocalHistory != nil {
		_ = w.LocalHistory.Close()
		w.LocalHistory = nil
	}
}

// StartTemporaryCleanup keeps what closed agents leave in their temporary
// folders within the limits of tempfiles, until the workspace closes.
func (w *Workspace) StartTemporaryCleanup() {
	w.endTemporaryCleanup()
	if w.WorkspaceDir == "" {
		return
	}
	logger := w.Logger
	w.stopTempCleanup = tempfiles.Keep(w.WorkspaceDir, func(result tempfiles.Result, err error) {
		if logger != nil && (err != nil || result.Removed > 0) {
			logger.Info("WORKSPACE", "old_temporary_files_removed", "folders", result.Removed, "bytes", result.Freed, "error", fmt.Sprint(err))
		}
	})
}

func (w *Workspace) endTemporaryCleanup() {
	if w.stopTempCleanup != nil {
		w.stopTempCleanup()
		w.stopTempCleanup = nil
	}
}

// CloseAllSessions closes every open backend session.
func (w *Workspace) CloseAllSessions() {
	for _, fs := range w.Sessions {
		if fs != nil && fs.backend != nil {
			fs.backend.Close()
		}
		if fs != nil && fs.SessionID != "" {
			// Close joined finalization and closed the borrowed session handle.
			// Read the final on-disk metadata, including shutdown-preserved input.
			if fs.Incognito {
				if err := w.incognitoClear(fs.SessionID).eraseIncognito(context.Background()); err != nil {
					w.noteRegistryErr("incognito_cleanup_failed", err)
				}
			} else {
				persistSessionRegistry(w.WorkspaceDB, w.RootPath, fs, nil, w.noteRegistryErr)
			}
		}
	}
	w.Sessions = w.Sessions[:0]
	w.SessionsByID = make(map[string]*Session)
	w.SessionsByAgent = make(map[string]*Session)
}

// LastRegistryError returns the most recent non-fatal session-registry write
// failure, or nil. Callers may surface it in the status bar; it must not abort
// session creation or agent teardown.
func (w *Workspace) LastRegistryError() error {
	if w == nil {
		return nil
	}
	return w.registryErr
}

// noteRegistryErr records and logs a non-fatal registry persistence failure.
func (w *Workspace) noteRegistryErr(op string, err error) {
	if err == nil {
		w.registryErr = nil
		return
	}
	w.registryErr = err
	if w.Logger != nil {
		w.Logger.Error("WORKSPACE", op, "error", err.Error())
	}
}

// persistSessionRegistry ensures the session is listed in workspace_sessions
// with up-to-date metadata and a closed_at stamp. Reuses RegisterSession,
// SyncSessionMeta / syncSessionMetaFromDB, and CloseSession. Never deletes the
// session DB. Safe to call when the session was never registered (legacy).
func persistSessionRegistry(db *DB, root string, fs *Session, sessionDB *sql.DB, note func(string, error)) {
	if db == nil || fs == nil || fs.SessionID == "" {
		return
	}
	if fs.backend != nil && fs.backend.Pruned() {
		// The backend owns retention: an empty session removed its storage, so
		// the registry forgets it rather than resurrecting a row for a deleted DB.
		if err := db.ForgetSession(fs.SessionID); err != nil {
			note("session_forget_failed", err)
		}
		return
	}
	model, provider := "", ""
	if fs.backend != nil {
		model = fs.backend.ModelName()
		provider = fs.backend.SettingsSnapshot().ProviderID
	}
	projectName := filepath.Base(root)
	if err := db.RegisterSession(fs.SessionID, root, projectName, model, provider); err != nil {
		note("session_register_failed", err)
		// Still attempt meta sync / close stamp; Register may have failed for
		// an unrelated reason while the row already exists.
	} else {
		note("", nil)
	}
	var syncErr error
	if sessionDB != nil {
		if syncErr = db.syncSessionMetaFromDB(sessionDB, fs.SessionID); syncErr != nil {
			note("session_sync_failed", syncErr)
			syncErr = db.SyncSessionMeta(root, fs.SessionID)
		}
	} else {
		syncErr = db.SyncSessionMeta(root, fs.SessionID)
	}
	if syncErr != nil {
		// Without the close stamp, the next start reads the session again
		// (recoverUnclosedSessions).
		note("session_sync_failed", syncErr)
		return
	}
	if err := db.CloseSession(fs.SessionID); err != nil {
		note("session_close_registry_failed", err)
	}
}

// ── File operation methods ──
//
// These methods delegate to FileOpsService and return command-owned results.
// The TUI calls them instead of performing filesystem mutations directly.

// CreateFile creates an empty file at the given path.
// The path must be absolute and under the workspace root.
// The result is returned directly to the caller.
func (w *Workspace) CreateFile(path string) fileops.ResultMsg {
	if w.FileOps == nil {
		w.FileOps = fileops.New(w.RootPath, w.Logger)
	}
	return w.FileOps.CreateFile(path)
}

// CreateFolder creates a directory (and parents) at the given path.
// The path must be absolute and under the workspace root.
// The result is returned directly to the caller.
func (w *Workspace) CreateFolder(path string) fileops.ResultMsg {
	if w.FileOps == nil {
		w.FileOps = fileops.New(w.RootPath, w.Logger)
	}
	return w.FileOps.CreateFolder(path)
}

// RenamePath renames a file or folder from oldPath to newPath.
// Both paths must be absolute and under the workspace root.
// The result is returned directly to the caller.
func (w *Workspace) RenamePath(oldPath, newPath string) fileops.ResultMsg {
	if w.FileOps == nil {
		w.FileOps = fileops.New(w.RootPath, w.Logger)
	}
	return w.FileOps.RenamePath(oldPath, newPath)
}

// DeletePath removes a file or directory at the given path.
// Directories are removed recursively.
// The path must be absolute and under the workspace root.
// The result is returned directly to the caller.
func (w *Workspace) DeletePath(path string) fileops.ResultMsg {
	if w.FileOps == nil {
		w.FileOps = fileops.New(w.RootPath, w.Logger)
	}
	return w.FileOps.DeletePath(path)
}

// CopyPath copies a file or folder to a new path that must not exist.
func (w *Workspace) CopyPath(oldPath, newPath string) fileops.ResultMsg {
	if w.FileOps == nil {
		w.FileOps = fileops.New(w.RootPath, w.Logger)
	}
	return w.FileOps.CopyPath(oldPath, newPath)
}

// ApplyWorkspaceEdit applies a set of text edits to files on disk.
// This is used for LSP rename/refactor operations that modify multiple files.
// The result is returned directly to the caller.
func (w *Workspace) ApplyWorkspaceEdit(edits []fileops.Edit) fileops.ResultMsg {
	if w.FileOps == nil {
		w.FileOps = fileops.New(w.RootPath, w.Logger)
	}
	return w.FileOps.ApplyWorkspaceEdit(edits)
}

// SwitchProject re-roots this workspace at a new project directory.
// Closes open sessions and recreates every project-bound domain manager.
// Keeps sessionCfg, homeDir, sender, application defaults, and frontend
// connections so the TUI can continue without restarting.
func (w *Workspace) SwitchProject(projectDir string) error {
	if projectDir == "" {
		return fmt.Errorf("switch project: empty project directory")
	}
	abs, err := filepath.Abs(projectDir)
	if err != nil {
		return fmt.Errorf("switch project: resolve %q: %w", projectDir, err)
	}
	if err := validateProjectDirectory(abs); err != nil {
		return fmt.Errorf("switch project: %w", err)
	}
	if abs == w.RootPath {
		return nil
	}
	analysisIdentity, _ := fileio.DirectoryIdentity(abs)
	if w.HistoryService != nil && w.HistoryService.Busy() {
		return fmt.Errorf("switch project: local history capture or restore is active")
	}

	// Prepare all target persistence before touching current project state.
	// WorkspaceDir and OpenWorkspaceDB perform creation/migration, so success
	// here proves the replacement can persist state.
	wsDir, err := projectstore.Dir(abs)
	if err != nil {
		return fmt.Errorf("switch project: prepare workspace directory for %q: %w", abs, err)
	}
	wsDB, err := OpenWorkspaceDB(abs)
	if err != nil {
		if wsDB != nil {
			_ = wsDB.Close()
		}
		return fmt.Errorf("switch project: prepare workspace database for %q: %w", abs, err)
	}
	wsDB.recoverUnclosedSessions(abs, func(operation string, err error) {
		if w.Logger != nil {
			w.Logger.Warn("WORKSPACE", operation, "error", err.Error())
		}
	})
	collaborationStore, err := wsDB.AttachCollaboration(
		projectstore.CanonicalPath(abs), filepath.Join(wsDir, "collaboration-locks"),
	)
	if err != nil {
		_ = wsDB.Close()
		return fmt.Errorf("switch project: prepare collaboration runtime for %q: %w", abs, err)
	}
	location, err := folderkind.Inspect(abs)
	entry := setting.Entry{FolderKind: location.Kind}
	var historyStore *localhistory.Store
	defaults := w.AppDefaults()
	defaults.Entry = entry
	if err == nil && (entry.FolderKind == "" || setting.MergeAppWorkspace(defaults, (&Workspace{WorkspaceDB: wsDB}).LoadWorkspaceOverrides()).LocalHistory.EnabledValue()) {
		historyStore, err = openLocalHistory(abs, wsDir)
	}
	if err != nil {
		_ = collaborationStore.Close()
		_ = wsDB.Close()
		return fmt.Errorf("switch project: prepare local history for %q: %w", abs, err)
	}
	dbTransferred := false
	defer func() {
		if !dbTransferred {
			if historyStore != nil {
				_ = historyStore.Close()
			}
			_ = collaborationStore.Close()
			_ = wsDB.Close()
		}
	}()

	// ProjectSearchService intentionally survives the switch after Cancel:
	// it stores no project root, and retaining its monotonically increasing
	// request IDs prevents a delayed old-project completion from colliding
	// with the first request in the new project.
	w.CancelProjectSearch()

	// Tear down old project state.
	w.capabilityMu.Lock()
	defer w.capabilityMu.Unlock()
	w.CloseAllSessions()
	if w.Capabilities != nil {
		w.Capabilities.Close()
	}
	w.Capabilities = nil
	w.FileOwnership = turnloop.NewFileOwnership()
	w.closeSuggestions()
	if w.LiveDocuments != nil {
		w.LiveDocuments.Close()
	}
	if w.TermMgr != nil {
		w.TermMgr.SetEventSink(nil)
		if w.Terminals != nil {
			w.Terminals.CloseAll()
		} else {
			w.TermMgr.CloseAll()
		}
	}
	if w.LSPMgr != nil {
		w.LSPMgr.Close()
	}
	if w.ProjectContext != nil {
		w.ProjectContext.Close()
	}
	if w.Status != nil {
		w.Status.Close()
		w.Status = nil
	}
	if w.registryCostWriter != nil {
		w.registryCostWriter.Close()
		w.registryCostWriter = nil
	}
	// Sessions must detach while their collaboration database is still open.
	// Release the old service before closing its borrowed SQL handle; never
	// carry it into the replacement project's sessions.
	if w.Collaboration != nil {
		_ = w.Collaboration.Close()
		w.Collaboration = nil
	}
	if w.WorkspaceDB != nil {
		_ = w.WorkspaceDB.Close()
		w.WorkspaceDB = nil
	}
	if w.HistoryService != nil {
		w.HistoryService.Stop()
		w.HistoryService = nil
	}
	if w.LocalHistory != nil {
		_ = w.LocalHistory.Close()
		w.LocalHistory = nil
	}

	// Rebuild around the new project.
	w.RootPath = abs
	w.analysisRootIdentity, w.analysisRootChecked = analysisIdentity, true
	w.WorkspaceDir = wsDir
	w.WorkspaceDB = wsDB
	w.workspaceDBErr = nil
	w.Collaboration = collaborationStore
	w.collaborationErr = nil
	w.LocalHistory = historyStore
	w.entry = entry
	w.deferredAnalysis, w.analysisActive = nil, false
	if historyStore != nil {
		w.HistoryService = historyruntime.New(abs, historyStore, w.Logger)
	}
	w.localHistoryErr = nil
	dbTransferred = true

	w.LSPMgr = langserver.New(w.Logger)
	w.LSPMgr.SetRoute(w.route)
	w.LSPMgr.SetWorkspaceRoot(abs)
	w.AgentMgr = agentstate.NewManager()
	w.agentPrompts = nil
	w.agentRevision++
	w.PaneMgr = subpane.NewPaneManager()
	if w.ProjectSearch == nil {
		w.ProjectSearch = NewProjectSearchService()
	}
	w.FileOps = fileops.New(abs, w.Logger)
	w.Git = gitrepo.New(abs)
	if w.Documents != nil {
		w.Documents.Close()
	}
	w.Documents = docsave.New()
	w.Documents.SetDelivery(documentSaveDelivery(w.eventBus))
	w.LiveDocuments = livedoc.New(abs, w.Documents, w.LSPMgr, workspaceSQLDB(wsDB))
	w.ProjectContext = projectcontext.New(abs, w.LiveDocuments.Insight.Generation())
	w.installSuggestions(abs, wsDB)
	w.Executions = nil
	w.TermMgr = terminalruntime.NewManager(abs)
	w.TermMgr.SetRoute(w.route)
	w.Terminals, _ = terminalruntime.NewService(w.TermMgr)
	if w.Kernels != nil {
		w.Kernels.Close()
	}
	w.Kernels = newKernelService(w.Logger, w.route)
	if w.Terminals != nil && wsDir != "" {
		w.Terminals.SetRevivalPath(filepath.Join(wsDir, "terminal-buffers.json"))
	}
	w.Status = workstatus.New(workspaceSQLDB(wsDB), w.Logger)
	w.registryCostWriter = newRegistryCostWriter(wsDB, w.Logger)
	status := w.Status
	bus := w.eventBus
	if w.stopTempCleanup != nil {
		w.StartTemporaryCleanup()
	}
	go func() {
		if err := status.Hydrate(); err != nil {
			if w.Logger != nil {
				w.Logger.Warn("STATUS", "notification_hydrate_failed", "error", err.Error())
			}
			return
		}
		if bus != nil {
			bus.Send(StatusCenterHydratedMsg{})
		}
	}()
	w.registryErr = nil
	if w.eventBus != nil {
		w.setTerminalEventSink(w.eventBus)
	}
	w.applyEffectiveSettings()

	return nil
}

func workspaceSQLDB(db *DB) *sql.DB {
	if db == nil {
		return nil
	}
	return db.DB
}

func validateProjectDirectory(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("inspect project directory %q: %w", path, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("project target %q is not a directory", path)
	}

	dir, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open project directory %q: %w", path, err)
	}
	_, readErr := dir.Readdirnames(1)
	closeErr := dir.Close()
	if readErr != nil && !errors.Is(readErr, io.EOF) {
		return fmt.Errorf("read project directory %q: %w", path, readErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close project directory %q after validation: %w", path, closeErr)
	}
	return nil
}

// Route is how this workspace reaches the network. Work that starts outside
// the workspace's services carries it in its context.
func (w *Workspace) Route() *network.Route {
	if w == nil {
		return nil
	}
	return w.route
}

// LoadAppSettings returns the effective settings for this workspace:
// application defaults overlaid with workspace overrides.
func (w *Workspace) LoadAppSettings() setting.App {
	return w.EffectiveAppSettings()
}

// SetBackendConfig stores the session config and home directory.
// Called by app.Run() after creating the workspace.
func (w *Workspace) SetBackendConfig(cfg *session.Config, homeDir string) {
	effective := w.EffectiveAppSettings()
	if len(effective.Agents.Categories) > 0 {
		session.ApplyWorkspaceAgentDefaults(cfg, effective.Agents)
	}
	cfg.AccountManager = cfg.AccountManager.Via(w.route)
	cfg.Memory = effective.Memory
	cfg.Voice = setting.CloneVoice(effective.Voice)
	w.sessionCfg = cfg
	w.homeDir = homeDir
}

// SetEventSender stores the EventSender (TUI) for orchestrator creation.
// Called by app.Run() after creating the TUI.
func (w *Workspace) SetEventSender(sender session.EventSender) {
	w.sender = sender
}

// NewAgentSession creates a session and registers its runtime without selecting
// it in any shell. Callers must serialize workspace lifecycle operations.
func (w *Workspace) NewAgentSession() *NewSessionResult {
	return w.openAgentSessionOperation("")
}

// OpenAgentSession opens an exact saved session or returns its existing runtime.
// Opening never selects a client view or starts a provider turn.
func (w *Workspace) OpenAgentSession(sessionID string) *NewSessionResult {
	return w.openAgentSessionOperation(sessionID)
}

// NewAgentSessionAs creates a session whose root is the named built-in role or
// profile (for example "errand"), like NewAgentSession otherwise. The role's own
// connection settings stay in force.
func (w *Workspace) NewAgentSessionAs(mainAgent string) *NewSessionResult {
	op, err := w.PrepareInvocationSession("", InvocationSelection{MainAgent: mainAgent})
	if err != nil {
		return &NewSessionResult{Error: err.Error(), Reason: usertext.Reason(err), NeedsAccount: errors.Is(err, session.ErrAccountRequired), NeedsModel: errors.Is(err, session.ErrModelRequired)}
	}
	return w.ApplyAgentSession(op.Run(context.Background()))
}

// NewAccountSession creates a session on one account, as an agent of the right
// rail does. An account without a known model asks for one.
func (w *Workspace) NewAccountSession(accountID string) *NewSessionResult {
	if _, known := w.accountModel(accountID); !known {
		return &NewSessionResult{Error: session.ErrModelRequired.Error(), NeedsModel: true}
	}
	op, err := w.PrepareInvocationSession("", InvocationSelection{AccountID: accountID})
	if err != nil {
		return &NewSessionResult{Error: err.Error(), Reason: usertext.Reason(err), NeedsAccount: errors.Is(err, session.ErrAccountRequired), NeedsModel: errors.Is(err, session.ErrModelRequired)}
	}
	return w.ApplyAgentSession(op.Run(context.Background()))
}

// ImportAgentSession makes a new session from a session that the agent
// program of accountID keeps in its own history, and opens it like
// OpenAgentSession. An empty model keeps the agent's own model.
func (w *Workspace) ImportAgentSession(accountID, model, agentSession string) *NewSessionResult {
	op, err := w.PrepareInvocationImport(InvocationSelection{AccountID: accountID, Model: model}, agentSession)
	if err != nil {
		return &NewSessionResult{Error: err.Error(), Reason: usertext.Reason(err)}
	}
	return w.ApplyAgentSession(op.Run(context.Background()))
}

func (w *Workspace) openAgentSessionOperation(id string) *NewSessionResult {
	op, err := w.PrepareAgentSession(id)
	if err != nil {
		return &NewSessionResult{Error: err.Error(), Reason: usertext.Reason(err), NeedsAccount: errors.Is(err, session.ErrAccountRequired), NeedsModel: errors.Is(err, session.ErrModelRequired)}
	}
	return w.ApplyAgentSession(op.Run(context.Background()))
}

// Logger is the structured log sink the workspace writes to; the app
// injects it so the workspace never opens log files itself.
type Logger interface {
	Info(tag, msg string, pairs ...any)
	Warn(tag, msg string, pairs ...any)
	Error(tag, msg string, pairs ...any)
	Debug(tag, msg string, pairs ...any)
}

func (w *Workspace) setTerminalEventSink(bus *eventbus.Bus) {
	if bus == nil {
		w.TermMgr.SetEventSink(nil)
		return
	}
	w.TermMgr.SetEventSink(bus)
}
