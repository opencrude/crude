package workspace

import (
	"context"
	"fmt"
	"sync"

	"crude/agent/session"
	"crude/types/setting"
)

// SessionSettingsOperation captures an exact backend while the workspace owner
// is serialized. Run performs I/O without reading workspace maps or mutating
// frontend state. A repeated Run returns the same result, never a second toggle.
type SessionSettingsOperation struct {
	continueHistory func(context.Context) (session.SettingsSnapshotSet, error)
	owner           *Session
	backend         *session.Session
	form            *setting.Settings
	reset           bool
	// capability turns one skill/MCP server on or off for the session.
	capability *sessionCapabilityChange
	// remote performs the operation in a core when the owner is a replica.
	remote func() (session.SettingsSnapshotSet, error)
	once   sync.Once
	result SessionSettingsResult
}

type SessionSettingsResult struct {
	Snapshot session.SettingsSnapshotSet
	Err      error
	owner    *Session
}

// PrepareSessionSettingsSave prepares a session settings save for review.
func (w *Workspace) PrepareSessionSettingsSave(sessionID string, settings setting.Settings) (*SessionSettingsOperation, error) {
	operation, err := w.prepareSessionSettings(sessionID)
	if err != nil {
		return nil, err
	}
	copy := cloneSettings(settings)
	operation.form = &copy
	return operation, nil
}

func (w *Workspace) PrepareMultiAgentToggle(sessionID string) (*SessionSettingsOperation, error) {
	return w.prepareSessionSettings(sessionID)
}

type sessionCapabilityChange struct {
	id      string
	enabled bool
}

// PrepareSessionCapabilityToggle turns one installed skill or MCP server on or
// off for the session and all its agents. It is an idempotent set, not a flip,
// so it needs no revision fence.
func (w *Workspace) PrepareSessionCapabilityToggle(sessionID, id string, enabled bool) (*SessionSettingsOperation, error) {
	op, err := w.prepareSessionSettings(sessionID)
	if err == nil {
		op.capability = &sessionCapabilityChange{id: id, enabled: enabled}
	}
	return op, err
}

func (w *Workspace) PrepareSessionSettingsReset(sessionID string) (*SessionSettingsOperation, error) {
	op, err := w.prepareSessionSettings(sessionID)
	if err == nil {
		op.reset = true
	}
	return op, err
}

func (w *Workspace) prepareSessionSettings(sessionID string) (*SessionSettingsOperation, error) {
	if w == nil || sessionID == "" {
		return nil, fmt.Errorf("session settings owner is unavailable")
	}
	owner := w.SessionsByID[sessionID]
	if owner == nil || owner.backend == nil {
		return nil, fmt.Errorf("session %q is not open", sessionID)
	}
	return &SessionSettingsOperation{owner: owner, backend: owner.backend}, nil
}

func (operation *SessionSettingsOperation) Run() SessionSettingsResult {
	return operation.RunContext(context.Background())
}

// RunContext carries request cancellation through a history route change.
func (operation *SessionSettingsOperation) RunContext(ctx context.Context) SessionSettingsResult {
	if operation == nil {
		return SessionSettingsResult{Err: fmt.Errorf("session settings operation is unavailable")}
	}
	operation.once.Do(func() {
		operation.result.owner = operation.owner
		if operation.continueHistory != nil {
			operation.result.Snapshot, operation.result.Err = operation.continueHistory(ctx)
		} else if operation.remote != nil {
			operation.result.Snapshot, operation.result.Err = operation.remote()
		} else if operation.capability != nil {
			operation.result.Snapshot, operation.result.Err = operation.backend.SetCapabilityEnabled(operation.capability.id, operation.capability.enabled)
		} else if operation.reset {
			operation.result.Snapshot, operation.result.Err = operation.backend.ResetSettingsSnapshot()
		} else if operation.form == nil {
			operation.result.Snapshot, operation.result.Err = operation.backend.ToggleMultiAgent()
		} else {
			operation.result.Snapshot, operation.result.Err = operation.backend.SaveSettingsSnapshot(*operation.form)
		}
	})
	result := operation.result
	result.Snapshot.Effective = cloneSettings(result.Snapshot.Effective)
	result.Snapshot.Base = cloneSettings(result.Snapshot.Base)
	result.Snapshot.Overrides = copyCategoryMap(result.Snapshot.Overrides)
	return result
}

// ApplySessionSettingsResult runs only on the workspace owner, after its caller
// checks the attachment generation. Replacement owners and old revisions are
// rejected; the background operation never writes this projection.
func (w *Workspace) ApplySessionSettingsResult(result SessionSettingsResult) bool {
	if w == nil || result.Err != nil || result.owner == nil ||
		w.SessionsByID[result.owner.SessionID] != result.owner {
		return false
	}
	if !result.owner.installSettings(result.Snapshot) {
		return false
	}
	if w.AgentMgr != nil {
		for _, node := range w.AgentMgr.Orchestrators() {
			if w.SessionForAgent(node.ID) == result.owner {
				node.Model = result.Snapshot.Effective.Model
			}
		}
	}
	w.agentRevision++
	return true
}

func (s *Session) installSettings(snapshot session.SettingsSnapshotSet) bool {
	if s == nil || snapshot.Revision < s.settingsRevision {
		return false
	}
	s.Settings = NewSessionSettingsState(snapshot.Effective, snapshot.Base, snapshot.Overrides)
	s.settingsRevision = snapshot.Revision
	return true
}

// NewReplicaSessionSettingsOperation wraps a core request for a connected
// shell's replica session. Its result is applied with ApplyReplicaSettings.
func NewReplicaSessionSettingsOperation(owner *Session, run func() (session.SettingsSnapshotSet, error)) *SessionSettingsOperation {
	return &SessionSettingsOperation{owner: owner, remote: run}
}

// ResultOwner is the replica session an operation result belongs to.
func (result SessionSettingsResult) ResultOwner() *Session { return result.owner }

// InstallSettingsSnapshot installs a newer redacted settings set on a replica
// session; older revisions are rejected.
func (s *Session) InstallSettingsSnapshot(snapshot session.SettingsSnapshotSet) bool {
	return s.installSettings(snapshot)
}

// SettingsRevision is an observation generation for replica publication.
func (s *Session) SettingsRevision() uint64 {
	if s == nil {
		return 0
	}
	return s.settingsRevision
}

// ResetReplicaRevision admits a fully validated snapshot from a new core
// revision domain without discarding the retained session or private UI state.
func (s *Session) ResetReplicaRevision() {
	if s != nil {
		s.settingsRevision = 0
	}
}
