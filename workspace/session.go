package workspace

import (
	"database/sql"
	"maps"
	"slices"
	"sync"
	"time"

	"crude/workspace/agentstate"
	"crude/workspace/promptrefs"

	"crude/agent/session"
	"crude/agent/sessiondb"
	captypes "crude/types/capability"
	"crude/types/setting"
	"crude/types/statuscenter"
)

// Session pairs one workspace conversation with its backend execution owner and
// its own session database. Workspace creation/opening registers it independently
// of any shell selection. Children share the root's reference/settings family.
//
// The shell owns the composer editor, focus, dialogs and rendering projections;
// the backend owns provider context, tools, permissions and durable publication.
// This object retains neutral reference, settings, usage and hydration data.
type Session struct {
	// SessionID is the unique identifier for this session's backend
	// (session.Session). Used for SQLite persistence and session resume.
	SessionID    string
	Incognito    bool
	CanIncognito bool // only the creating shell of an unused root

	// AgentID is the orchestrator agent ID for this session. Empty until
	// an orchestrator is started for the session.
	AgentID string

	// SessionDir is the filesystem directory for this session's logs,
	// reports, and cost snapshots. Typically ~/.crude/sessions/<id>/.
	SessionDir string

	// DB is the SQLite handle for this session's persistence. May be nil
	// if persistence is disabled.
	DB *sql.DB

	// RefStore manages @references (pasted text, images, selected files)
	// for this session's chat input. Each session has its own reference
	// store because references are tied to a specific conversation.
	RefStore promptrefs.SessionStore

	// AgentState holds the streaming/thinking state and live conversation data
	// for this session's orchestrator. This is what AgentNode.State points to.
	AgentState *agentstate.State

	// Settings is the domain snapshot for this conversation's provider/model/
	// thinking overrides. The TUI creates a retained presentation projection
	// from this data; workspace never owns the settings form or dialog widgets.
	Settings         *SessionSettingsState
	settingsRevision uint64

	// CreatedAt is when this session was created (for display).
	CreatedAt time.Time

	// HistoryBefore is the exclusive boundary of the initial chat window.
	HistoryBefore *sessiondb.TranscriptCursor

	// usageRecords is the frontend's request-keyed immutable projection. The
	// backend session owns durable writes to the same ledger.
	usageRecords map[string]sessiondb.UsageRecord
	usageMu      sync.RWMutex
	usageVersion uint64
	usageCache   map[usageCacheKey]statuscenter.UsageSummary
	// The latest committed replacement, kept apart from billed requests.
	contextCheckpoints map[string]contextCheckpoint // guarded by usageMu

	// ── Backend session (owned by this frontend session)
	//
	// The backend session (session.Session) is the heavy lifter; it owns
	// the provider connection, tool executor, permission store, and message
	// persistence. Each frontend Session is paired 1:1 with a backend session.

	// backend is the backend session for this frontend session. Created
	// by Workspace.Bootstrap(). Nil until bootstrapped.
	backend *session.Session

	// hydrated fences cold installation into the canonical conversation. Every
	// observer subsequently reads the same retained state, never a one-shot tail.
	hydrated bool
}

// UnusedRoot checks the shared projection of a new, unstarted conversation.
// CanIncognito is issued only to the creator of a fresh root. This is a
// preflight, not authority to close: the backend reserves admission first.
func (s *Session) UnusedRoot(node *agentstate.Node) bool {
	if s == nil || !s.CanIncognito || SessionIsErrand(s) || s.HistoryBefore != nil ||
		node == nil || node.ID != s.AgentID || node.Parent != nil || len(node.Children) != 0 {
		return false
	}
	state := node.State
	return state != nil && state.TurnIdentity.Generation == 0 && state.Messages.Empty() &&
		!state.CanStop() && !state.Cancelling && !state.Completed && state.Goal == nil
}

// NewSession creates a frontend session with the given persistence handles.
// Presentation widgets are created by the TUI projection layer. The reference
// store is created from the session's DB.
//
// Parameters:
// - sessionID, sessionDir, db: persistence handles for this session.
// - lg: the logger (shared, not owned).
func NewSession(sessionID, sessionDir string, db *sql.DB, lg Logger) *Session {
	s := &Session{
		SessionID:    sessionID,
		SessionDir:   sessionDir,
		DB:           db,
		RefStore:     promptrefs.New(sessionID, sessionDir, db),
		CreatedAt:    time.Now(),
		usageRecords: make(map[string]sessiondb.UsageRecord),
		usageCache:   make(map[usageCacheKey]statuscenter.UsageSummary),
	}
	_ = lg // logger is used by AgentState, not Session itself
	return s
}

// NewReplicaSession creates a connected shell's session projection. It has no
// backend, database or session directory: settings and references are replicas
// installed from core snapshots, and every write is a core request.
func NewReplicaSession(sessionID string, refs promptrefs.SessionStore) *Session {
	return &Session{
		SessionID:    sessionID,
		RefStore:     refs,
		usageRecords: make(map[string]sessiondb.UsageRecord),
		usageCache:   make(map[usageCacheKey]statuscenter.UsageSummary),
	}
}

func (s *Session) attachBackend(backend *session.Session) {
	if s == nil {
		return
	}
	s.backend = backend
	if backend == nil {
		return
	}
}

// RetainPrompts reports whether the application history can copy new prompts
// and their attachments out of this conversation.
func (s *Session) RetainPrompts() bool {
	if s == nil || s.Incognito {
		return false
	}
	if s.Settings == nil {
		return true
	}
	enabled := s.Settings.Effective.SessionMemoryEnabled
	return enabled == nil || *enabled
}

// SessionSettingsState is presentation-neutral settings state for one
// conversation. Effective is the result of applying Overrides to Base.
type SessionSettingsState struct {
	Effective setting.Settings
	Base      setting.Settings
	Overrides map[string]setting.Category
}

// NewSessionSettingsState returns copies of the session settings and overrides.
func NewSessionSettingsState(effective, base setting.Settings, overrides map[string]setting.Category) *SessionSettingsState {
	return &SessionSettingsState{
		Effective: cloneSettings(effective),
		Base:      cloneSettings(base),
		Overrides: copyCategoryMap(overrides),
	}
}

func cloneSettings(src setting.Settings) setting.Settings {
	dst := src
	dst.Agents.Categories = copyCategoryMap(src.Agents.Categories)
	dst.Agents.AgentProfiles = setting.CloneAgentProfiles(src.Agents.AgentProfiles)
	dst.SessionOverrides = copyCategoryMap(src.SessionOverrides)
	dst.SessionEdits = slices.Clone(src.SessionEdits)
	dst.Capabilities = captypes.Clone(src.Capabilities)
	dst.Memory.MemoryCategory = cloneCategorySettings(src.Memory.MemoryCategory)
	dst.Safety.CommandRules = slices.Clone(src.Safety.CommandRules)
	dst.LocalHistory.ExtraIgnorePatterns = slices.Clone(src.LocalHistory.ExtraIgnorePatterns)
	dst.LSP = setting.CloneLSP(src.LSP)
	if src.SessionMultiAgent != nil {
		value := *src.SessionMultiAgent
		dst.SessionMultiAgent = &value
	}
	if src.SessionCodeIntelligence != nil {
		value := *src.SessionCodeIntelligence
		dst.SessionCodeIntelligence = &value
	}
	if src.SessionMemoryEnabled != nil {
		value := *src.SessionMemoryEnabled
		dst.SessionMemoryEnabled = &value
	}
	if src.SessionMaxSubAgents != nil {
		value := *src.SessionMaxSubAgents
		dst.SessionMaxSubAgents = &value
	}
	if src.SessionTurnLogs != nil {
		value := *src.SessionTurnLogs
		dst.SessionTurnLogs = &value
	}
	return dst
}

func copyCategoryMap(src map[string]setting.Category) map[string]setting.Category {
	if src == nil {
		return nil
	}
	dst := make(map[string]setting.Category, len(src))
	for key, value := range src {
		dst[key] = cloneCategorySettings(value)
	}
	return dst
}

func cloneCategorySettings(value setting.Category) setting.Category {
	value.AllowedTools = slices.Clone(value.AllowedTools)
	value.DeniedTools = slices.Clone(value.DeniedTools)
	value.SkillModes = maps.Clone(value.SkillModes)
	value.ModelModalities = slices.Clone(value.ModelModalities)
	value.Enabled = cloneSettingPointer(value.Enabled)
	value.ModelTemperature = cloneSettingPointer(value.ModelTemperature)
	value.ModelTopP = cloneSettingPointer(value.ModelTopP)
	value.ContextCompactionPercent = cloneSettingPointer(value.ContextCompactionPercent)
	return value
}

func cloneSettingPointer[T any](source *T) *T {
	if source == nil {
		return nil
	}
	value := *source
	return &value
}
