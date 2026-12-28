package core

import (
	"context"
	"errors"

	"crude/core/coreprotocol"
	"crude/core/internal/rpccall"
	"crude/types/setting"
	"crude/workspace"
)

// Capture on actor, persist on worker, publish only back on actor. A save must
// not mutate session/LSP/config projections concurrently with agent ingress.
func (a *actor) prepareWorkspacePreferences(request coreprotocol.Request) (func(context.Context) coreprotocol.Response, func(coreprotocol.Response), bool) {
	if request.Method != coreprotocol.WorkspaceOverridesSet {
		return nil, nil, false
	}
	var input coreprotocol.WorkspacePreferencesRequest
	if err := rpccall.DecodeRequest(request, &input); err != nil {
		return func(context.Context) coreprotocol.Response {
			return rpccall.FaultOf(request, "invalid_request", err)
		}, nil, true
	}
	if err := setting.ValidateEdits(setting.App{}, input.Edits); err != nil {
		return func(context.Context) coreprotocol.Response {
			return rpccall.FaultOf(request, "invalid_request", err)
		}, nil, true
	}
	if err := setting.ValidateAnalysisEdits(setting.ScopeWorkspace, input.Edits); err != nil {
		return func(context.Context) coreprotocol.Response {
			return rpccall.FaultOf(request, "invalid_request", err)
		}, nil, true
	}
	if err := setting.ValidatePredictionEdits(setting.ScopeWorkspace, input.Edits); err != nil {
		return func(context.Context) coreprotocol.Response {
			return rpccall.FaultOf(request, "invalid_request", err)
		}, nil, true
	}
	for _, edit := range input.Edits {
		if len(edit.Path) == 0 || edit.Path[0] == "onboarding" || edit.Path[0] == "accounts" || edit.Path[0] == "voice" || edit.Path[0] == "capabilities" && (len(edit.Path) < 2 || edit.Path[1] != "acquisition") {
			return func(context.Context) coreprotocol.Response {
				return rpccall.Fault(request, "invalid_request", "field is not a workspace preference")
			}, nil, true
		}
	}
	if err := setting.ValidateWorkspaceNetworkEdits(input.Edits); err != nil {
		return func(context.Context) coreprotocol.Response {
			return rpccall.FaultOf(request, "invalid_request", err)
		}, nil, true
	}
	edits, err := setting.RestoreProxyEdit(input.Edits, setting.StoredWorkspaceProxy(a.ws.LoadWorkspaceOverrides()).URL)
	if err != nil {
		return func(context.Context) coreprotocol.Response {
			return rpccall.FaultOf(request, "invalid_request", err)
		}, nil, true
	}
	run := a.ws.PreparePreferencesSave(setting.ScopeWorkspace, edits)
	var retained workspace.PreferencesSaveResult
	work := func(ctx context.Context) coreprotocol.Response {
		if err := ctx.Err(); err != nil {
			return rpccall.FaultOf(request, "cancelled", err)
		}
		retained = run()
		if retained.Err != nil {
			if errors.Is(retained.Err, workspace.ErrFolderIdentity) {
				return rpccall.FaultOf(request, coreprotocol.FaultFolderIdentity, retained.Err)
			}
			return rpccall.FaultOf(request, "save_failed", retained.Err)
		}
		return rpccall.Respond(request, coreprotocol.WorkspacePreferencesResult{Effective: publicApp(retained.Effective), Overrides: publicWorkspaceOverrides(retained.Overrides)})
	}
	apply := func(result coreprotocol.Response) {
		if result.Error == nil {
			a.ws.ApplyPreferencesSave(retained)
		}
	}
	return work, apply, true
}
