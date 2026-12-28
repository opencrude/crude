package core

import (
	"context"
	"errors"

	"crude/core/coreprotocol"
	"crude/core/internal/rpccall"
	"crude/types/control"
	"crude/types/usertext"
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

func sessionClearFault(request coreprotocol.Request, err error) coreprotocol.Response {
	if refusal, ok := errors.AsType[usertext.InputError](err); ok {
		return rpccall.FaultOf(request, coreprotocol.FaultSessionClearRefused, usertext.InputError(refusal.UserText()))
	}
	return rpccall.FaultOf(request, "session_clear_failed", err)
}

func (a *actor) prepareClear(input coreprotocol.SessionClearRequest, apply bool, caller coreprotocol.Owner) (func(context.Context) (coreprotocol.SessionClearPlan, error), func(), error) {
	if a.clearingSession || a.lifecycle || a.historyBusy || a.settingsBusy || apply && a.inFlight != a.independentJobs {
		return nil, nil, usertext.InputError("Another workspace operation is in progress. Wait for it to finish.")
	}
	creator := caller.Epoch != 0 && a.creators[input.SessionID].owner == caller
	op, err := a.ws.PrepareSessionClear(input.SessionID, creator)
	if err != nil {
		return nil, nil, err
	}
	if !apply {
		return func(ctx context.Context) (coreprotocol.SessionClearPlan, error) {
			label, token, keep, err := op.Preview(ctx)
			return coreprotocol.SessionClearPlan{SessionID: input.SessionID, Label: label, Token: token, Keep: keep, Incognito: op.Incognito()}, err
		}, nil, nil
	}
	clean := a.runtime.sessionPromptCleanup(a.ws.RootPath)
	a.clearingSession = true
	return func(ctx context.Context) (coreprotocol.SessionClearPlan, error) {
			return coreprotocol.SessionClearPlan{SessionID: input.SessionID}, op.Run(ctx, input.Token, clean)
		}, func() {
			defer func() { a.clearingSession = false }()
			agents := a.ws.ApplySessionClear(op)
			if len(agents) != 0 {
				a.forgetSessionCreator(input.SessionID)
			}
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
	run, finish, err := a.prepareClear(input, request.Method == coreprotocol.SessionClearApply, request.Owner)
	if err != nil {
		return nil, nil, err
	}
	return func(ctx context.Context) coreprotocol.Response {
		plan, err := run(ctx)
		if err != nil {
			return sessionClearFault(request, err)
		}
		if request.Method == coreprotocol.SessionClearApply {
			return rpccall.Respond(request, coreprotocol.Empty{})
		}
		return rpccall.Respond(request, plan)
	}, finish, nil
}

func (a *actor) prepareClearControl(in control.Request, caller coreprotocol.Owner) (func(context.Context) control.Result, func(control.Result) control.Result, bool) {
	var input coreprotocol.SessionClearRequest
	if err := controlDecode(in.Input, &input); err != nil {
		return controlFailure(in, control.Invalid, err.Error())
	}
	if in.Target.ResourceID != "" && in.Target.ResourceID != input.SessionID {
		return controlFailure(in, control.Invalid, "The target does not match the session to clear.")
	}
	apply := in.CommandID == "session.clear"
	run, finish, err := a.prepareClear(input, apply, caller)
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

func (a *actor) forgetSessionCreator(id string) {
	creator, ok := a.creators[id]
	if !ok {
		return
	}
	for c := range a.subscribers {
		if c.Owner == creator.owner {
			c.forgetPrivate(id)
			break
		}
	}
	delete(a.creators, id)
}

func (a *actor) endPrivateSessions(client *Connection) {
	for id, creator := range a.creators {
		if creator.owner == client.Owner {
			client.forgetPrivate(id)
			delete(a.creators, id)
			a.retireIncognito(id)
		}
	}
}

// Cancel immediately, even when a concurrent lifecycle job owns publication.
// Joining the backend and removing its data run off the workspace actor.
func (a *actor) retireIncognito(id string) {
	owner := a.ws.SessionsByID[id]
	if owner == nil || !owner.Incognito {
		return
	}
	a.ws.CancelAgent(owner.AgentID)
	a.privateClosing = append(a.privateClosing, id)
	a.drainIncognito()
}

func (a *actor) drainIncognito() {
	for len(a.privateClosing) > 0 && !a.lifecycle && !a.clearingSession {
		id := a.privateClosing[0]
		a.privateClosing = a.privateClosing[1:]
		owner := a.ws.SessionsByID[id]
		if owner == nil || !owner.Incognito {
			continue
		}
		agent := owner.AgentID
		op := a.ws.PrepareAgentClose(agent)
		if op == nil {
			continue
		}
		a.lifecycle = true
		a.inFlight++
		go func() {
			op.Run()
			a.jobs <- actorJobResult{admitted: true, lifecycle: true, command: actorCommand{result: make(chan coreprotocol.Response, 1)}, apply: func() coreprotocol.Response {
				if a.ws.ApplyAgentClose(op) {
					a.ws.ForgetAgentInventory(agent)
					a.broadcast(coreprotocol.Change{Agents: []string{agent}, Sessions: true})
				}
				return coreprotocol.Response{}
			}}
		}()
	}
}
