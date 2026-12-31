package shellport

import (
	"context"
	"crude/agent/session"
	"crude/agent/sessiondb"
	"crude/core/coreprotocol"
	"crude/types/setting"
	"crude/workspace"
)

// IncognitoSessions enrolls an unused root for removal on connection loss.
type IncognitoSessions interface {
	SetIncognito(context.Context, string, bool) error
}

// SessionOwner is the in-process counterpart of the core's session actor.
// Only service initialization and the captured operation's Run run off-owner.
type SessionOwner interface {
	EnsureSessionResources(context.Context) error
	PrepareInvocationSession(string, workspace.InvocationSelection) (*workspace.InvocationLifecycleOperation, error)
	PrepareSelectedSession(workspace.InvocationSelection, bool) (*workspace.InvocationLifecycleOperation, error)
	PrepareInvocationFork(string) (*workspace.InvocationLifecycleOperation, error)
	PrepareErrandSession() (*workspace.InvocationLifecycleOperation, error)
	PrepareAutomaticErrandSession(generation uint64) (*workspace.InvocationLifecycleOperation, error)
	ApplyAgentSession(workspace.SessionLifecycleResult) *workspace.NewSessionResult
	DiscardAgentSession(workspace.SessionLifecycleResult)
}

// LocalSessionOwner returns the in-process owner, or nil when the core
// already serializes session operations behind the port.
func LocalSessionOwner(w Workspace) SessionOwner {
	if l, ok := w.(*local); ok {
		return l.ws
	}
	return nil
}

// Sessions is the session registry, lifecycle and per-session settings surface.
type Sessions interface {
	// Sessions is the canonical list of frontend sessions.
	Sessions() []*workspace.Session
	// SessionsByID indexes sessions by session ID.
	SessionsByID() map[string]*workspace.Session
	// SessionsByAgent maps each live orchestrator to its session.
	SessionsByAgent() map[string]*workspace.Session
	// SessionForAgent returns the session that owns the exact agent or its root.
	SessionForAgent(agentID string) *workspace.Session
	// ListSessions returns session metadata for this workspace only.
	ListSessions() []sessiondb.SessionMeta
	// NewAgentSession creates a session and registers its runtime without
	// selecting it in any shell. Callers must serialize workspace lifecycle
	// operations.
	NewAgentSession() *workspace.NewSessionResult
	// NewSelectedSession accepts independent agent, account and model choices.
	NewSelectedSession(selection workspace.InvocationSelection, incognito bool) *workspace.NewSessionResult
	// EnsureErrandSession returns the workspace's one Errand session, reopening
	// the remembered saved session or creating it on first use. It never
	// starts a turn and never selects the session in a shell.
	EnsureErrandSession() *workspace.NewSessionResult
	// EnsureAutomaticErrandSession rejects delayed preload after a policy change.
	EnsureAutomaticErrandSession(generation uint64) *workspace.NewSessionResult
	// OpenAgentSession opens an exact saved session or returns its existing
	// runtime. Opening never selects a client view or starts a provider turn.
	OpenAgentSession(sessionID string) *workspace.NewSessionResult
	// ForkAgentSession copies an open session into a new saved session and
	// registers it like OpenAgentSession; the source keeps running unchanged.
	ForkAgentSession(sessionID string) *workspace.NewSessionResult
	// ImportAgentSession makes a new saved session from a session that the
	// agent program of accountID keeps, and registers it like
	// OpenAgentSession. The next turn continues the agent session.
	ImportAgentSession(accountID, model, agentSession string) *workspace.NewSessionResult
	// BackendSession returns the underlying backend for the specified session.
	BackendSession(sessionID string) *session.Session
	// SessionConnectionIssue leaves a resumed transcript readable while the UI
	// offers explicit repair of a missing or removed connection.
	SessionConnectionIssue(sessionID string) error
	PrepareMultiAgentToggle(sessionID string) (*workspace.SessionSettingsOperation, error)
	// PrepareSessionCapabilityToggle turns one installed skill/MCP server on or
	// off for the session and every agent it runs.
	PrepareSessionCapabilityToggle(sessionID, id string, enabled bool) (*workspace.SessionSettingsOperation, error)
	PrepareSessionSettingsSave(sessionID string, settings setting.Settings) (*workspace.SessionSettingsOperation, error)
	PrepareSessionSettingsReset(sessionID string) (*workspace.SessionSettingsOperation, error)
	// ApplySessionSettingsResult runs only on the workspace owner, after its
	// caller checks the attachment generation. Replacement owners and old
	// revisions are rejected; the background operation never writes this
	// projection.
	ApplySessionSettingsResult(result workspace.SessionSettingsResult) bool
}

// ChatHistory is the connected shell's read-only, on-demand archive source.
type ChatHistory interface {
	ReadEarlierChat(context.Context, coreprotocol.ChatHistoryRequest) (coreprotocol.ChatHistoryPage, error)
}

// SessionPinner sets the pin of a saved workspace conversation.
type SessionPinner interface {
	PinSession(ctx context.Context, sessionID string, pinned bool) error
}

// AgentRenamer changes a live or saved agent's durable name.
type AgentRenamer interface {
	RenameAgent(context.Context, coreprotocol.AgentRenameRequest) error
}

// SessionCleaner exposes the core's reviewed session removal operation.
type SessionCleaner interface {
	PreviewSessionClear(context.Context, string) (coreprotocol.SessionClearPlan, error)
	ClearSession(context.Context, coreprotocol.SessionClearRequest) error
}
