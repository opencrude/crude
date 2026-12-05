package core

import (
	"context"
	"errors"

	"crude/core/coreprotocol"
	"crude/core/internal/rpccall"
	"crude/types/control"
)

func (r *Runtime) sessionPromptCleanup(project string) func(context.Context, string) error {
	return func(ctx context.Context, id string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if r.history == nil {
			return errors.New("the application prompt history is not available")
		}
		referenceCommandMu.Lock()
		defer referenceCommandMu.Unlock()
		return r.history.DeleteSession(r.historyPath, project, id)
	}
}

func (a *actor) prepareClear(input coreprotocol.SessionClearRequest, apply bool) (func(context.Context) (coreprotocol.SessionClearPlan, error), func(), error) {
	if a.clearingSession || a.lifecycle || a.historyBusy || a.settingsBusy || apply && a.inFlight != 0 {
		return nil, nil, errors.New("another workspace operation is in progress. Try again when it finishes")
	}
	op, err := a.ws.PrepareSessionClear(input.SessionID)
	if err != nil {
		return nil, nil, err
	}
	if !apply {
		return func(ctx context.Context) (coreprotocol.SessionClearPlan, error) {
			label, token, keep, err := op.Preview(ctx)
			return coreprotocol.SessionClearPlan{SessionID: input.SessionID, Label: label, Token: token, Keep: keep}, err
		}, nil, nil
	}
	clean := a.runtime.sessionPromptCleanup(a.ws.RootPath)
	a.clearingSession = true
	return func(ctx context.Context) (coreprotocol.SessionClearPlan, error) {
			return coreprotocol.SessionClearPlan{SessionID: input.SessionID}, op.Run(ctx, input.Token, clean)
		}, func() {
			defer func() { a.clearingSession = false }()
			agents := a.ws.ApplySessionClear(op)
			a.broadcast(coreprotocol.Change{Agents: agents, Sessions: true})
			a.queueState(coreprotocol.TopicRegistry)
			a.queueState(coreprotocol.TopicBoard)
		}, nil
}

func (a *actor) prepareClearService(request coreprotocol.Request) (func(context.Context) coreprotocol.Response, func(), error) {
	var input coreprotocol.SessionClearRequest
	if err := rpccall.DecodeRequest(request, &input); err != nil {
		return nil, nil, err
	}
	run, finish, err := a.prepareClear(input, request.Method == coreprotocol.SessionClearApply)
	if err != nil {
		return nil, nil, err
	}
	return func(ctx context.Context) coreprotocol.Response {
		plan, err := run(ctx)
		if err != nil {
			return rpccall.Fault(request, "session_clear_failed", err.Error())
		}
		if request.Method == coreprotocol.SessionClearApply {
			return rpccall.Respond(request, coreprotocol.Empty{})
		}
		return rpccall.Respond(request, plan)
	}, finish, nil
}

func (a *actor) prepareClearControl(in control.Request) (func(context.Context) control.Result, func(control.Result) control.Result, bool) {
	var input coreprotocol.SessionClearRequest
	if err := controlDecode(in.Input, &input); err != nil {
		return controlFailure(in, control.Invalid, err.Error())
	}
	if in.Target.ResourceID != "" && in.Target.ResourceID != input.SessionID {
		return controlFailure(in, control.Invalid, "The target does not match the session to clear.")
	}
	apply := in.CommandID == "session.clear"
	run, finish, err := a.prepareClear(input, apply)
	if err != nil {
		return controlFailure(in, control.OperationFailed, err.Error())
	}
	return func(ctx context.Context) control.Result {
			out, err := run(ctx)
			if err != nil {
				return failedControl(in, control.OperationFailed, err.Error())
			}
			result := control.Result{RequestID: in.ID, OperationID: in.ID, State: control.Committed, ResourceIDs: []string{input.SessionID}}
			if !apply {
				result.Output = controlJSON(out)
			}
			return result
		}, func(result control.Result) control.Result {
			if finish != nil {
				finish()
			}
			return result
		}, true
}
