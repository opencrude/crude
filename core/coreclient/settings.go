package coreclient

import (
	"context"
	"crude/agent/provider"
	"crude/core/coreprotocol"
)

func (v *WorkspaceView) FetchSettings(ctx context.Context) (coreprotocol.SettingsFetchResult, error) {
	var out coreprotocol.SettingsFetchResult
	err := v.Client.Call(ctx, v.ID, coreprotocol.SettingsFetch, &coreprotocol.Empty{}, &out)
	return out, err
}
func (v *WorkspaceView) ReadSessionSettings(ctx context.Context, id string) (coreprotocol.SessionSettingsResult, error) {
	var out coreprotocol.SessionSettingsResult
	err := v.Client.Call(ctx, v.ID, coreprotocol.SessionSettingsRead, coreprotocol.SessionSettingsRequest{SessionID: id}, &out)
	return out, err
}
func (v *WorkspaceView) SaveSessionSettings(ctx context.Context, input coreprotocol.SessionSettingsMutationRequest) (coreprotocol.SessionSettingsResult, error) {
	var out coreprotocol.SessionSettingsResult
	err := v.Client.Call(ctx, v.ID, coreprotocol.SessionSettingsSave, &input, &out)
	return out, err
}
func (v *WorkspaceView) ResetSessionSettings(ctx context.Context, input coreprotocol.SessionSettingsMutationRequest) (coreprotocol.SessionSettingsResult, error) {
	var out coreprotocol.SessionSettingsResult
	err := v.Client.Call(ctx, v.ID, coreprotocol.SessionSettingsReset, &input, &out)
	return out, err
}
func (v *WorkspaceView) ToggleSessionMultiAgent(ctx context.Context, input coreprotocol.SessionSettingsMutationRequest) (coreprotocol.SessionSettingsResult, error) {
	var out coreprotocol.SessionSettingsResult
	err := v.Client.Call(ctx, v.ID, coreprotocol.SessionMultiAgentToggle, &input, &out)
	return out, err
}
func (v *WorkspaceView) ToggleSessionCapability(ctx context.Context, input coreprotocol.SessionSettingsMutationRequest) (coreprotocol.SessionSettingsResult, error) {
	var out coreprotocol.SessionSettingsResult
	err := v.Client.Call(ctx, v.ID, coreprotocol.SessionCapabilityToggle, &input, &out)
	return out, err
}
func (v *WorkspaceView) ChangeAccount(ctx context.Context, input coreprotocol.AccountChangeRequest) (coreprotocol.AccountView, error) {
	var out coreprotocol.AccountView
	err := v.Client.Call(ctx, v.ID, coreprotocol.AccountChange, &input, &out)
	return out, err
}
func (v *WorkspaceView) QueryAccountModels(ctx context.Context, input coreprotocol.AccountModelsRequest) (coreprotocol.AccountModelsResult, error) {
	var out coreprotocol.AccountModelsResult
	err := v.Client.Call(ctx, v.ID, coreprotocol.AccountModels, &input, &out)
	return out, err
}

// QueryAgentSessions lists the sessions that the agent program of an ACP
// account keeps for the workspace folder.
func (v *WorkspaceView) QueryAgentSessions(ctx context.Context, input coreprotocol.AccountAgentSessionsRequest) (coreprotocol.AccountAgentSessionsResult, error) {
	var out coreprotocol.AccountAgentSessionsResult
	err := v.Client.Call(ctx, v.ID, coreprotocol.AccountAgentSessions, &input, &out)
	return out, err
}

// RedeemChatGPTCode finishes a browser sign-in in the core.
func (v *WorkspaceView) RedeemChatGPTCode(ctx context.Context, code provider.ChatGPTCode) (*provider.OAuthCredentials, error) {
	var out coreprotocol.AccountSignInResult
	if err := v.Client.Call(ctx, v.ID, coreprotocol.AccountRedeemSignIn, &coreprotocol.AccountSignInRequest{Code: code.Code, RedirectURI: code.RedirectURI, Verifier: code.Verifier}, &out); err != nil {
		return nil, err
	}
	return &out.OAuth, nil
}

// QueryProxyCheck tries a proxy choice in the core.
func (v *WorkspaceView) QueryProxyCheck(ctx context.Context, input coreprotocol.ProxyCheckRequest) (coreprotocol.ProxyCheckResult, error) {
	var out coreprotocol.ProxyCheckResult
	err := v.Client.Call(ctx, v.ID, coreprotocol.ProxyCheck, &input, &out)
	return out, err
}

// QueryAccountPlanUsage reads the plan usage for a saved subscription account.
func (v *WorkspaceView) QueryAccountPlanUsage(ctx context.Context, input coreprotocol.AccountPlanUsageRequest) (coreprotocol.AccountPlanUsageResult, error) {
	var out coreprotocol.AccountPlanUsageResult
	err := v.Client.Call(ctx, v.ID, coreprotocol.AccountPlanUsage, &input, &out)
	return out, err
}

// RedeemAccountPlanReset requests one usage reset for a saved subscription account.
func (v *WorkspaceView) RedeemAccountPlanReset(ctx context.Context, input coreprotocol.AccountPlanResetRequest) (coreprotocol.AccountPlanResetResult, error) {
	var out coreprotocol.AccountPlanResetResult
	err := v.Client.Call(ctx, v.ID, coreprotocol.AccountPlanReset, &input, &out)
	return out, err
}

// CapabilityRuntimeSnapshot observes the live capabilities. An observation
// with the known digest comes back Unchanged and empty.
func (v *WorkspaceView) CapabilityRuntimeSnapshot(ctx context.Context, known string) (coreprotocol.CapabilityResult, error) {
	var out coreprotocol.CapabilityResult
	err := v.Client.Call(ctx, v.ID, coreprotocol.CapabilityRuntime, &coreprotocol.CapabilityRuntimeRequest{Known: known}, &out)
	return out, err
}
func (v *WorkspaceView) CapabilitySnapshot(ctx context.Context) (coreprotocol.CapabilityResult, error) {
	var out coreprotocol.CapabilityResult
	err := v.Client.Call(ctx, v.ID, coreprotocol.CapabilitySnapshot, &coreprotocol.CapabilityActionRequest{}, &out)
	return out, err
}
func (v *WorkspaceView) CapabilityAction(ctx context.Context, input coreprotocol.CapabilityActionRequest) (coreprotocol.CapabilityResult, error) {
	var out coreprotocol.CapabilityResult
	err := v.Client.Call(ctx, v.ID, coreprotocol.CapabilityAction, &input, &out)
	return out, err
}
func (v *WorkspaceView) PreviewCapabilityAcquisition(ctx context.Context, input coreprotocol.CapabilityActionRequest) (coreprotocol.CapabilityPreviewResult, error) {
	var out coreprotocol.CapabilityPreviewResult
	err := v.Client.Call(ctx, v.ID, coreprotocol.CapabilityAcquisitionPreview, &input, &out)
	return out, err
}
func (v *WorkspaceView) PrepareSkillInput(ctx context.Context, input coreprotocol.SkillInputRequest) (coreprotocol.SkillInputResult, error) {
	var out coreprotocol.SkillInputResult
	err := v.Client.Call(ctx, v.ID, coreprotocol.SkillInput, input, &out)
	return out, err
}

// HistoryPage lists, in the core, the sessions that other agents keep.
func (v *WorkspaceView) HistoryPage(ctx context.Context, input coreprotocol.HistoryPageRequest) (coreprotocol.HistoryPageResult, error) {
	var out coreprotocol.HistoryPageResult
	err := v.Client.Call(ctx, v.ID, coreprotocol.HistoryPage, &input, &out)
	return out, err
}

// HistoryRead reads, in the core, one session of another agent for its
// preview.
func (v *WorkspaceView) HistoryRead(ctx context.Context, input coreprotocol.HistoryReadRequest) (coreprotocol.HistoryReadResult, error) {
	var out coreprotocol.HistoryReadResult
	err := v.Client.Call(ctx, v.ID, coreprotocol.HistoryRead, &input, &out)
	return out, err
}

// HistoryBrowse runs an on-demand history request on the attached core.
func (v *WorkspaceView) HistoryBrowse(ctx context.Context, input coreprotocol.HistoryPageRequest) (coreprotocol.HistoryBrowseResult, error) {
	var out coreprotocol.HistoryBrowseResult
	err := v.Client.CallCancellable(ctx, v.ID, coreprotocol.HistoryBrowse, &input, &out)
	return out, err
}

// HistoryFolders runs an on-demand history request on the attached core.
func (v *WorkspaceView) HistoryFolders(ctx context.Context, input coreprotocol.HistoryPageRequest) (coreprotocol.HistoryFoldersResult, error) {
	var out coreprotocol.HistoryFoldersResult
	err := v.Client.CallCancellable(ctx, v.ID, coreprotocol.HistoryFolders, &input, &out)
	return out, err
}

// HistoryRefresh runs an on-demand history request on the attached core.
func (v *WorkspaceView) HistoryRefresh(ctx context.Context, input coreprotocol.Empty) (coreprotocol.HistoryRefreshResult, error) {
	var out coreprotocol.HistoryRefreshResult
	err := v.Client.CallCancellable(ctx, v.ID, coreprotocol.HistoryRefresh, &input, &out)
	return out, err
}

// HistoryLatest opens recent messages without starting a session.
func (v *WorkspaceView) HistoryLatest(ctx context.Context, input coreprotocol.HistoryReadRequest) (coreprotocol.HistoryLatestResult, error) {
	var out coreprotocol.HistoryLatestResult
	err := v.Client.CallCancellable(ctx, v.ID, coreprotocol.HistoryLatest, &input, &out)
	return out, err
}

// HistorySave retains the exact outcome when cancellation races completion.
func (v *WorkspaceView) HistorySave(ctx context.Context, input coreprotocol.HistorySaveRequest) (coreprotocol.HistorySaveResult, error) {
	var out coreprotocol.HistorySaveResult
	err := v.Client.CallMutationWithProgress(ctx, v.ID, coreprotocol.HistorySave, &input, &out, nil)
	return out, err
}

// SetHistoryContinuation waits for the exact route mutation receipt.
func (v *WorkspaceView) SetHistoryContinuation(ctx context.Context, in coreprotocol.HistoryContinuationRequest) (coreprotocol.HistoryContinuationResult, error) {
	var out coreprotocol.HistoryContinuationResult
	err := v.Client.CallMutationWithProgress(ctx, v.ID, coreprotocol.HistoryContinuation, &in, &out, nil)
	return out, err
}
