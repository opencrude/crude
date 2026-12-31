package remote

import (
	"context"
	"crude/agent/sessionimport"
	"crude/types/usertext"
	"errors"
	"slices"

	"crude/agent/session"
	"crude/agent/sessiondb"
	"crude/core/coreclient"
	"crude/core/coreprotocol"
	"crude/types/setting"
	"crude/workspace"
)

// SetIncognito requests a privacy change for a new conversation. Only a core
// snapshot changes the visible state.
func (w *Workspace) SetIncognito(ctx context.Context, id string, enabled bool) error {
	return w.call(ctx, coreprotocol.SessionIncognito, &coreprotocol.IncognitoRequest{SessionID: id, Enabled: enabled}, &coreprotocol.Empty{})
}

func (w *Workspace) Sessions() []*workspace.Session { return w.view.Sessions }
func (w *Workspace) SessionsByID() map[string]*workspace.Session {
	return w.view.SessionsByID
}
func (w *Workspace) SessionsByAgent() map[string]*workspace.Session {
	return w.view.SessionsByAgent
}
func (w *Workspace) SessionForAgent(agentID string) *workspace.Session {
	if owner := w.view.SessionForAgent(agentID); owner != nil {
		return owner
	}
	if root := w.view.AgentMgr.OrchestratorFor(agentID); root != nil {
		return w.view.SessionForAgent(root.ID)
	}
	return nil
}

func (w *Workspace) ListSessions() []sessiondb.SessionMeta {
	w.registryMu.RLock()
	defer w.registryMu.RUnlock()
	return slices.Clone(w.registry)
}

// lifecycle creates or opens a session in the core. The new root reaches this
// shell's replica through the ordered pump; the shell activates it then.
func (w *Workspace) lifecycle(method string, payload coreprotocol.Value) *workspace.NewSessionResult {
	ctx, cancel := context.WithTimeout(context.Background(), 2*callTimeout)
	defer cancel()
	var result workspace.NewSessionResult
	if err := w.call(ctx, method, payload, &result); err != nil {
		if fault, ok := errors.AsType[*coreprotocol.Fault](err); ok {
			result.Error, result.Reason = fault.Message, fault.UserText()
			result.Missing = fault.Code == "session_missing"
			result.Damaged = fault.Code == coreprotocol.FaultSessionDamaged
			result.NeedsAccount = fault.Code == "account_required"
			result.NeedsModel = fault.Code == "model_required"
			result.Busy = fault.Code == "busy" || fault.Code == "restore_busy"
		} else {
			result.Error, result.Reason = err.Error(), usertext.Reason(err)
		}
		return &result
	}
	return &result
}

func (w *Workspace) NewAgentSession() *workspace.NewSessionResult {
	return w.NewSelectedSession(workspace.InvocationSelection{}, false)
}

// NewSelectedSession uses the shell launch selection only when the caller
// supplied no selectors at all. A role alone preserves its own connection.
func (w *Workspace) NewSelectedSession(selection workspace.InvocationSelection, incognito bool) *workspace.NewSessionResult {
	if selection.Empty() {
		selection = w.invocation
	}
	return w.lifecycle(coreprotocol.NewSession, &coreprotocol.InvocationSessionRequest{Selection: selection, Incognito: incognito})
}

// EnsureErrandSession asks the core for the workspace's one Errand. The core
// decides whether to reuse, resume or create it; the shell never keeps a
// second identity for the same agent.
func (w *Workspace) EnsureErrandSession() *workspace.NewSessionResult {
	return w.lifecycle(coreprotocol.EnsureSession, &coreprotocol.InvocationSessionRequest{Selection: workspace.InvocationSelection{MainAgent: session.CategoryErrand}})
}

func (w *Workspace) OpenAgentSession(sessionID string) *workspace.NewSessionResult {
	return w.lifecycle(coreprotocol.OpenSession, &coreprotocol.InvocationSessionRequest{SessionID: sessionID, Selection: w.invocation})
}

// ReadEarlierChat reads an exact earlier page without extending the live
// subscription or mutating another shell's scrollback.
func (w *Workspace) ReadEarlierChat(ctx context.Context, request coreprotocol.ChatHistoryRequest) (coreprotocol.ChatHistoryPage, error) {
	var page coreprotocol.ChatHistoryPage
	err := w.call(ctx, coreprotocol.ReadChatHistory, &request, &page)
	return page, err
}

func (w *Workspace) ForkAgentSession(sessionID string) *workspace.NewSessionResult {
	return w.lifecycle(coreprotocol.ForkSession, &coreprotocol.InvocationSessionRequest{SessionID: sessionID})
}

// ImportAgentSession asks the core to make a session from a session that an
// agent program keeps. Only the account and model go: no other selection of
// this shell applies to the agent.
func (w *Workspace) ImportAgentSession(accountID, model, agentSession string) *workspace.NewSessionResult {
	selection := workspace.InvocationSelection{AccountID: accountID, Model: model}
	return w.lifecycle(coreprotocol.NewSession, &coreprotocol.InvocationSessionRequest{Selection: selection, AgentSession: agentSession})
}

// BackendSession is never available to a connected shell; the core owns it.
func (w *Workspace) BackendSession(string) *session.Session { return nil }

func (w *Workspace) SessionConnectionIssue(sessionID string) error {
	if issue := w.view.SessionConnectionIssue(sessionID); issue != "" {
		return usertext.InputError(issue)
	}
	return nil
}

func (w *Workspace) settingsOperation(sessionID string, run func(ctx context.Context, rpc *coreclient.WorkspaceView) (coreprotocol.SessionSettingsResult, error)) (*workspace.SessionSettingsOperation, error) {
	owner := w.view.SessionsByID[sessionID]
	if owner == nil {
		return nil, errors.New("session is not open")
	}
	rpc := w.rpc()
	return workspace.NewReplicaSessionSettingsOperation(owner, func() (session.SettingsSnapshotSet, error) {
		ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
		defer cancel()
		result, err := run(ctx, rpc)
		if err != nil {
			return session.SettingsSnapshotSet{}, err
		}
		return coreclient.SettingsSnapshot(result), nil
	}), nil
}

func (w *Workspace) PrepareMultiAgentToggle(sessionID string) (*workspace.SessionSettingsOperation, error) {
	return w.settingsOperation(sessionID, func(ctx context.Context, rpc *coreclient.WorkspaceView) (coreprotocol.SessionSettingsResult, error) {
		return rpc.ToggleSessionMultiAgent(ctx, coreprotocol.SessionSettingsMutationRequest{SessionID: sessionID})
	})
}

func (w *Workspace) PrepareSessionCapabilityToggle(sessionID, id string, enabled bool) (*workspace.SessionSettingsOperation, error) {
	return w.settingsOperation(sessionID, func(ctx context.Context, rpc *coreclient.WorkspaceView) (coreprotocol.SessionSettingsResult, error) {
		return rpc.ToggleSessionCapability(ctx, coreprotocol.SessionSettingsMutationRequest{SessionID: sessionID, Capability: &coreprotocol.SessionCapabilityChange{ID: id, Enabled: enabled}})
	})
}

// PrepareSessionSettingsSave prepares a session settings change for review.
func (w *Workspace) PrepareSessionSettingsSave(sessionID string, settings setting.Settings) (*workspace.SessionSettingsOperation, error) {
	return w.settingsOperation(sessionID, func(ctx context.Context, rpc *coreclient.WorkspaceView) (coreprotocol.SessionSettingsResult, error) {
		return rpc.SaveSessionSettings(ctx, coreprotocol.SessionSettingsMutationRequest{SessionID: sessionID, Edits: settings.SessionEdits})
	})
}

func (w *Workspace) PrepareSessionSettingsReset(sessionID string) (*workspace.SessionSettingsOperation, error) {
	return w.settingsOperation(sessionID, func(ctx context.Context, rpc *coreclient.WorkspaceView) (coreprotocol.SessionSettingsResult, error) {
		return rpc.ResetSessionSettings(ctx, coreprotocol.SessionSettingsMutationRequest{SessionID: sessionID})
	})
}

func (w *Workspace) ApplySessionSettingsResult(result workspace.SessionSettingsResult) bool {
	owner := result.ResultOwner()
	if result.Err != nil || owner == nil || w.view.SessionsByID[owner.SessionID] != owner {
		return false
	}
	if !owner.InstallSettingsSnapshot(result.Snapshot) {
		return false
	}
	for _, node := range w.view.AgentMgr.Orchestrators() {
		if w.view.SessionForAgent(node.ID) == owner {
			node.Model = result.Snapshot.Effective.Model
		}
	}
	return true
}

// RenameAgent publishes the new name through the normal agent and registry topics.
func (w *Workspace) RenameAgent(ctx context.Context, request coreprotocol.AgentRenameRequest) error {
	return w.call(ctx, coreprotocol.AgentRename, &request, &coreprotocol.Empty{})
}

// PreviewSessionClear returns the exact session and choices to review.
func (w *Workspace) PreviewSessionClear(ctx context.Context, id string) (coreprotocol.SessionClearPlan, error) {
	var out coreprotocol.SessionClearPlan
	err := w.call(ctx, coreprotocol.SessionClearPreview, &coreprotocol.SessionClearRequest{SessionID: id}, &out)
	return out, err
}

// ClearSession commits the reviewed removal on the attached core.
func (w *Workspace) ClearSession(ctx context.Context, request coreprotocol.SessionClearRequest) error {
	return w.call(ctx, coreprotocol.SessionClearApply, &request, &coreprotocol.Empty{})
}

// HistoryPage lists, in the core, the sessions that other agents keep.
func (w *Workspace) HistoryPage(ctx context.Context, q sessionimport.Query) (sessionimport.Page, error) {
	result, err := w.rpc().HistoryPage(ctx, coreprotocol.HistoryPageRequest{Query: q})
	return result.Page, err
}

// HistoryRead reads, in the core, one session of another agent.
func (w *Workspace) HistoryRead(ctx context.Context, entry sessionimport.Entry) (workspace.HistoryPreview, error) {
	result, err := w.rpc().HistoryRead(ctx, coreprotocol.HistoryReadRequest{Entry: entry})
	return result.Preview, err
}

// ImportHistory asks the core to save a previewed session of another agent
// as a new session.
func (w *Workspace) ImportHistory(request workspace.HistoryImportRequest) *workspace.NewSessionResult {
	return w.lifecycle(coreprotocol.NewSession, &coreprotocol.InvocationSessionRequest{History: &request})
}

// HistoryBrowse operates on history kept on the core's computer.
func (w *Workspace) HistoryBrowse(ctx context.Context, q sessionimport.Query) (sessionimport.IndexPage, error) {
	out, err := w.rpc().HistoryBrowse(ctx, coreprotocol.HistoryPageRequest{Query: q})
	return out.Result, err
}

// HistoryFolders operates on history kept on the core's computer.
func (w *Workspace) HistoryFolders(ctx context.Context, q sessionimport.Query) (sessionimport.FolderPage, error) {
	out, err := w.rpc().HistoryFolders(ctx, coreprotocol.HistoryPageRequest{Query: q})
	return out.Result, err
}

// HistoryRefresh operates on history kept on the core's computer.
func (w *Workspace) HistoryRefresh(ctx context.Context) (sessionimport.RefreshResult, error) {
	out, err := w.rpc().HistoryRefresh(ctx, coreprotocol.Empty{})
	return out.Result, err
}

// HistoryLatest opens a read-only source revision on the core.
func (w *Workspace) HistoryLatest(ctx context.Context, e sessionimport.Entry) (workspace.HistoryOpening, error) {
	out, err := w.rpc().HistoryLatest(ctx, coreprotocol.HistoryReadRequest{Entry: e})
	return out.Opening, err
}

// HistorySave saves the verified record and returns its ID without opening it.
func (w *Workspace) HistorySave(ctx context.Context, in workspace.HistorySaveRequest) (workspace.HistorySaved, error) {
	out, err := w.rpc().HistorySave(ctx, coreprotocol.HistorySaveRequest{Selection: in})
	return out.Saved, err
}

// SetHistoryContinuation changes the selected route of the same saved chat.
func (w *Workspace) SetHistoryContinuation(ctx context.Context, in workspace.HistoryContinuationRequest) (workspace.HistoryContinuationResult, error) {
	out, err := w.rpc().SetHistoryContinuation(ctx, coreprotocol.HistoryContinuationRequest{Choice: in})
	return out.Result, err
}

// EnsureAutomaticErrandSession sends the captured generation, never a request
// for a user-initiated session when a stale preload loses its authority.
func (w *Workspace) EnsureAutomaticErrandSession(generation uint64) *workspace.NewSessionResult {
	if policy := w.ErrandPolicy(); generation == 0 || generation != policy.Generation || policy.Quiet {
		return &workspace.NewSessionResult{Error: context.Canceled.Error()}
	}
	return w.lifecycle(coreprotocol.EnsureSession, &coreprotocol.InvocationSessionRequest{Selection: workspace.InvocationSelection{MainAgent: session.CategoryErrand}, AutomaticErrand: generation})
}
