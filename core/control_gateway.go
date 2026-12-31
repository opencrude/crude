package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"crude/agent/collaboration"
	"crude/core/coreprotocol"
	"crude/internal/logger"
	"crude/types/control"
	"crude/workspace"
)

type actorControlRuntime struct{ actor *actor }

type actorControlCommand struct {
	accessOnly   string // a protected terminal request, never permission to send the input
	peerSettings bool   // derived by the actor, never supplied by a caller
	caller       control.Caller
	target       control.Target
	request      *control.Request
	result       chan control.Result
	resolve      chan controlResolveResult
	observe      chan controlObserveResult
	ctx          context.Context
}

type controlResolveResult struct {
	descriptor control.Descriptor
	err        error
}
type controlObserveResult struct {
	found  bool
	result control.Result
}

func (a *actor) bindControlSessions() {
	for _, frontend := range a.ws.Sessions {
		if frontend != nil {
			if backend := a.ws.BackendSession(frontend.SessionID); backend != nil {
				backend.SetControlRuntime(&actorControlRuntime{actor: a})
			}
		}
	}
}

func (r *actorControlRuntime) enqueue(ctx context.Context, command *actorControlCommand) error {
	select {
	case r.actor.commands <- actorCommand{control: command}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-r.actor.done:
		return errors.New("control workspace closed")
	}
}

func (r *actorControlRuntime) Describe(ctx context.Context, caller control.Caller, target control.Target, query string) ([]control.Descriptor, error) {
	release, ok := r.actor.beginIndependentRead()
	if !ok {
		return nil, errors.New("control core is closing")
	}
	defer release()
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if target.WorkspaceID == "" {
		target.WorkspaceID = r.actor.id
	}
	// Discovery has no actor-owned state. Authenticate against the existing
	// retained connection/collaboration owners, even if the actor is stalled.
	if _, err := r.actor.controlCallerContext(ctx, caller, target); err != nil {
		return nil, err
	}
	return control.CatalogMatches(query), nil
}

func (r *actorControlRuntime) Resolve(ctx context.Context, request control.Request) (control.Descriptor, error) {
	if request.Target.WorkspaceID == "" {
		request.Target.WorkspaceID = r.actor.id
	}
	request = request.Clone()
	if diagnosticIndependent(request.CommandID) {
		release, ok := r.actor.beginIndependentRead()
		if !ok {
			return control.Descriptor{}, errors.New("control core is closing")
		}
		defer release()
		ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		descriptor, _, err := r.actor.resolveIndependentDiagnostic(ctx, &request)
		return descriptor, err
	}
	ready := make(chan controlResolveResult, 1)
	if err := r.enqueue(ctx, &actorControlCommand{request: &request, caller: request.Caller, target: request.Target, resolve: ready, ctx: ctx}); err != nil {
		return control.Descriptor{}, err
	}
	select {
	case result := <-ready:
		return result.descriptor, result.err
	case <-ctx.Done():
		return control.Descriptor{}, ctx.Err()
	case <-r.actor.done:
		return control.Descriptor{}, errors.New("control workspace closed")
	}
}

func (r *actorControlRuntime) Execute(ctx context.Context, request control.Request) (control.Result, error) {
	if request.Target.WorkspaceID == "" {
		request.Target.WorkspaceID = r.actor.id
	}
	request = request.Clone()
	if diagnosticIndependent(request.CommandID) {
		return r.actor.executeIndependentDiagnostic(ctx, request)
	}
	// Observe an original immutable receipt before resolving a control whose
	// component may have legitimately disappeared after Save/Close. This is not
	// fresh operation admission and does not grant a changed payload authority.
	observed := make(chan controlObserveResult, 1)
	if err := r.enqueue(ctx, &actorControlCommand{request: &request, caller: request.Caller, target: request.Target, observe: observed, ctx: ctx}); err != nil {
		return control.Result{}, err
	}
	select {
	case prior := <-observed:
		if prior.found {
			if prior.result.Fault != nil {
				return prior.result, prior.result.Fault
			}
			return prior.result, nil
		}
	case <-ctx.Done():
		return control.Result{}, ctx.Err()
	case <-r.actor.done:
		return control.Result{}, errors.New("control workspace closed")
	}
	// Resolution may need an exact shell inspection. Never wait for a shell on
	// the actor thread, and authorize its actual effect before admitting mutation.
	descriptor, err := r.Resolve(ctx, request)
	if err != nil {
		return control.Result{}, err
	}
	if descriptor.HumanOnly || descriptor.Effect == control.Authority {
		return control.Result{}, errors.New("control operation requires a human-owned authority path")
	}
	var accessOnly string
	if request.Caller.Kind == control.AgentCaller {
		if id := terminalMutationTarget(request); id != "" {
			if err := r.actor.inspect(ctx, func() {
				if info, ok := r.actor.ws.TermMgr.Get(id); ok && info.Access {
					mgr := r.actor.ws.ShellManager(request.Caller.AgentID)
					if !permitsTerminal(mgr, mgr.Rights().Core, info.Account) {
						accessOnly = id
					}
				}
			}); err != nil {
				return control.Result{}, err
			}
		}
	}
	approval := control.NewApproval(request, descriptor)
	if accessOnly == "" && descriptor.Effect != control.Read && request.Caller.Kind == control.AgentCaller && !requestsShellAccess(request.CommandID) {
		if _, authorized := approval.Authorized(ctx); !authorized {
			if err := r.actor.describeControlGit(ctx, approval); err != nil {
				return control.Result{}, err
			}
			return control.Result{}, approval
		}
	}
	ready := make(chan control.Result, 1)
	if err := r.enqueue(ctx, &actorControlCommand{accessOnly: accessOnly, request: &request, caller: request.Caller, target: request.Target, result: ready, ctx: ctx}); err != nil {
		return control.Result{}, err
	}
	select {
	case result := <-ready:
		if result.Fault != nil {
			return result, result.Fault
		}
		return result, nil
	case <-ctx.Done():
		return uncertainControl(request.ID), ctx.Err()
	case <-r.actor.done:
		return uncertainControl(request.ID), errors.New("control workspace closed during operation")
	}
}

func (a *actor) controlCaller(caller control.Caller, target control.Target) (coreprotocol.Owner, error) {
	return a.controlCallerContext(a.ctx, caller, target)
}

func (a *actor) controlCallerContext(ctx context.Context, caller control.Caller, target control.Target) (coreprotocol.Owner, error) {
	return a.checkControlCaller(ctx, caller, target, nil)
}

func (a *actor) checkControlCaller(ctx context.Context, caller control.Caller, target control.Target, command *actorControlCommand) (coreprotocol.Owner, error) {
	if fault := caller.Validate(); fault != nil {
		return coreprotocol.Owner{}, fault
	}
	if target.WorkspaceID != a.id {
		return coreprotocol.Owner{}, errors.New("foreign logical control workspace")
	}
	if err := ctx.Err(); err != nil {
		return coreprotocol.Owner{}, err
	}
	select {
	case <-a.done:
		return coreprotocol.Owner{}, errors.New("control workspace closed")
	default:
	}
	if caller.Kind == control.AgentCaller {
		store := a.ws.Collaboration
		if store == nil {
			return coreprotocol.Owner{}, errors.New("control caller ownership unavailable")
		}
		participant, err := store.Agent(ctx, caller.AgentID)
		if err != nil || participant.CurrentRunID != caller.RunID || participant.Presence != collaboration.RuntimeAttached {
			return coreprotocol.Owner{}, errors.New("control caller run is no longer current")
		}
		run, err := store.Run(ctx, caller.RunID)
		if err != nil || run.State.Terminal() || run.AgentID != caller.AgentID {
			return coreprotocol.Owner{}, errors.New("control caller run settled or changed")
		}
		// Collaboration owns exact agent ancestry and session identity. Do not
		// read mutable frontend session/agent maps from a diagnostic worker.
		root := participant
		for depth := 0; root.ParentID != ""; depth++ {
			if depth >= 64 {
				return coreprotocol.Owner{}, errors.New("control caller ancestry exceeds bound")
			}
			root, err = store.Agent(ctx, root.ParentID)
			if err != nil {
				return coreprotocol.Owner{}, errors.New("control caller root session unavailable")
			}
		}
		if root.SessionID == "" {
			return coreprotocol.Owner{}, errors.New("control caller root session unavailable")
		}
		if target.SessionID != "" && target.SessionID != root.SessionID {
			// Only actor admission may inspect the workspace's open sessions.
			// Worker-side caller checks and all other commands stay own-session.
			var q settingsRead
			if command == nil || command.request == nil || command.request.CommandID != "settings.get" ||
				controlDecode(command.request.Input, &q) != nil || q.Scope != "session" {
				return coreprotocol.Owner{}, errors.New("use settings.get with scope session for another session's model settings")
			}
			peer := a.ws.SessionsByID[target.SessionID]
			if peer == nil || peer.Incognito || a.ws.BackendSession(target.SessionID) == nil {
				return coreprotocol.Owner{}, errors.New("select an open, non-Incognito session in this workspace")
			}
			command.peerSettings = true
		}
		return coreprotocol.Owner{ClientID: "agent:" + caller.AgentID, Epoch: participant.RuntimeEpoch}, nil
	}
	a.runtime.mu.Lock()
	client := a.runtime.clients[caller.ClientID]
	a.runtime.mu.Unlock()
	if client == nil {
		return coreprotocol.Owner{}, errors.New("external control client detached")
	}
	client.mu.Lock()
	attached, admitted := client.attached[a.id] == a, client.controlExternal[a.id] != nil
	client.mu.Unlock()
	if !attached || !admitted {
		return coreprotocol.Owner{}, errors.New("external control client has no admitted control scope")
	}
	return client.Owner, nil
}

func (a *actor) staticControlDescriptor(request control.Request) (control.Descriptor, error) {
	descriptor, ok := control.Lookup(request.CommandID)
	if !ok {
		return control.Descriptor{}, errors.New("crude command is not offered")
	}
	if request.CommandID == "settings.set" || request.CommandID == "settings.reset" {
		var input controlSettingsInput
		if err := controlDecode(request.Input, &input); err != nil {
			return control.Descriptor{}, err
		}
		if ControlSettingsAuthority(input.Path) && !a.errandOwnsSetting(request.Caller, input.Scope, input.Path) {
			descriptor.Effect, descriptor.HumanOnly = control.Authority, true
		}
	}
	if err := a.decideControlGit(request, &descriptor); err != nil {
		return control.Descriptor{}, err
	}
	return descriptor, nil
}

func (a *actor) resolveControlAsync(command *actorControlCommand, descriptor control.Descriptor) {
	request := command.request.Clone()
	if request.Target.Shell == nil {
		command.resolve <- controlResolveResult{err: errors.New("exact submitting shell is unavailable")}
		return
	}
	var input struct {
		ComponentID    string          `json:"component_id"`
		Operation      json.RawMessage `json:"operation"`
		ExpectedAction string          `json:"expected_action"`
	}
	if err := controlDecode(request.Input, &input); err != nil {
		command.resolve <- controlResolveResult{err: err}
		return
	}
	read, _ := control.Lookup("shell.describe_control")
	// Execute resolves twice (authorization, then effect-time admission). Each
	// contextual read needs its own reply lifetime: the first read's waiter can
	// finish before its shell acknowledgement has released client accounting.
	// Reusing <mutation>-resolve can race that cleanup and disconnect the shell.
	// This never changes the original mutation or its durable receipt identity.
	request.ID = "resolve-" + NewClientID()
	request.CommandID = read.ID
	request.Preconditions = control.Preconditions{}
	request.Target.ResourceID = ""
	request.Input, _ = json.Marshal(map[string]any{"component_id": input.ComponentID, "operation": input.Operation})
	a.controlWorkers.Add(1)
	go func() {
		defer a.controlWorkers.Add(-1)
		result, err := a.runtime.RequestShellControl(command.ctx, a.id, *request.Target.Shell, coreprotocol.ControlEnvelope{Request: request, Descriptor: read})
		if err == nil && result.Fault != nil {
			err = result.Fault
		}
		var resolved struct {
			Descriptor control.Descriptor `json:"descriptor"`
			Node       control.Node       `json:"node"`
		}
		if err == nil {
			err = json.Unmarshal(result.Output, &resolved)
		}
		if err == nil {
			if input.ExpectedAction == "" || resolved.Descriptor.ID != input.ExpectedAction {
				err = errors.New("exact expected_action from control description is required")
			}
			descriptor.Effect, descriptor.HumanOnly, descriptor.Requires = resolved.Descriptor.Effect, resolved.Descriptor.HumanOnly, resolved.Descriptor.Requires
		}
		command.resolve <- controlResolveResult{descriptor: descriptor, err: err}
	}()
}

func (a *actor) admitControl(command *actorControlCommand) {
	owner, err := a.checkControlCaller(a.ctx, command.caller, command.target, command)
	if err != nil {
		switch {
		case command.resolve != nil:
			command.resolve <- controlResolveResult{err: err}
		case command.observe != nil:
			command.observe <- controlObserveResult{found: true, result: failedControl(*command.request, control.Denied, err.Error())}
		default:
			command.result <- failedControl(*command.request, control.Denied, err.Error())
		}
		return
	}
	if command.observe != nil {
		prior, lookupErr := a.receipts.Lookup(command.ctx, owner.ClientID, command.request.ID)
		if lookupErr != nil {
			if errors.Is(lookupErr, sql.ErrNoRows) {
				command.observe <- controlObserveResult{}
			} else {
				command.observe <- controlObserveResult{found: true, result: failedControl(*command.request, control.OperationFailed, "original receipt cannot be inspected")}
			}
			return
		}
		journal := coreprotocol.Request{ID: command.request.ID, Owner: owner, WorkspaceID: a.id, Method: coreprotocol.ControlExecute, Payload: mustPayload(command.request)}
		if _, fresh, beginErr := a.receipts.Begin(command.ctx, journal); beginErr != nil || fresh {
			command.observe <- controlObserveResult{found: true, result: failedControl(*command.request, control.Invalid, "original receipt preimage changed")}
			return
		}
		outcome := uncertainControl(command.request.ID)
		if prior.State == "completed" {
			var completed control.Result
			if coreprotocol.Decode(prior.Response.Payload, &completed) == nil && completed.RequestID == command.request.ID {
				outcome = completed
			}
		}
		command.observe <- controlObserveResult{found: true, result: outcome}
		return
	}
	if command.ctx.Err() != nil {
		if command.resolve != nil {
			command.resolve <- controlResolveResult{err: command.ctx.Err()}
		} else {
			command.result <- failedControl(*command.request, control.Unavailable, "operation cancelled before admission")
		}
		return
	}
	descriptor, err := a.staticControlDescriptor(*command.request)
	if command.resolve != nil {
		if err == nil && command.request.CommandID == "shell.control" {
			a.resolveControlAsync(command, descriptor)
			return
		}
		command.resolve <- controlResolveResult{descriptor: descriptor, err: err}
		return
	}
	request := command.request.Clone()
	// Recovery observes the immutable caller-owned receipt before another UI
	// resolution. A component may have legitimately closed after its effect.
	if prior, lookupErr := a.receipts.Lookup(command.ctx, owner.ClientID, request.ID); lookupErr == nil {
		journal := coreprotocol.Request{ID: request.ID, Owner: owner, WorkspaceID: a.id, Method: coreprotocol.ControlExecute, Payload: mustPayload(&request)}
		if _, fresh, beginErr := a.receipts.Begin(command.ctx, journal); beginErr != nil || fresh {
			command.result <- failedControl(request, control.Invalid, "original receipt preimage changed")
			return
		}
		var outcome control.Result
		if prior.State == "completed" && coreprotocol.Decode(prior.Response.Payload, &outcome) == nil {
			command.result <- outcome
		} else {
			command.result <- uncertainControl(request.ID)
		}
		return
	}
	if err == nil && request.CommandID == "shell.control" {
		// The actual descriptor is part of the exact authorization preimage.
		// Resolve again off-owner, then return through the admitted internal route.
		a.controlWorkers.Add(1)
		go func() {
			defer a.controlWorkers.Add(-1)
			d, e := (&actorControlRuntime{actor: a}).Resolve(command.ctx, request)
			if e != nil {
				command.result <- failedControl(request, control.Denied, e.Error())
				return
			}
			approval := control.NewApproval(request, d)
			if d.HumanOnly || d.Effect == control.Authority {
				command.result <- failedControl(request, control.Denied, "human-only control")
				return
			}
			if request.Caller.Kind == control.AgentCaller && d.Effect != control.Read {
				if _, ok := approval.Authorized(command.ctx); !ok {
					command.result <- failedControl(request, control.Denied, "control effect changed after authorization")
					return
				}
			} else if request.Caller.Kind == control.ExternalCaller {
				a.runtime.mu.Lock()
				client := a.runtime.clients[owner.ClientID]
				a.runtime.mu.Unlock()
				if client == nil {
					command.result <- failedControl(request, control.Denied, "external client disconnected")
					return
				}
				client.mu.Lock()
				allowed := client.controlExternal[a.id][d.Effect]
				client.mu.Unlock()
				if !allowed {
					command.result <- failedControl(request, control.Denied, "resolved effect is outside external grant")
					return
				}
			}
			result := a.executeShellControl(command.ctx, owner, request, d)
			command.result <- result
		}()
		return
	}
	if err == nil {
		if descriptor.Scope == control.Shell && descriptor.Effect == control.Read && request.Caller.Kind == control.AgentCaller {
			request.Target.Shell = a.runtime.readShell(a.id, request.Target.Shell)
		}
		if request.CommandID == "diagnostics.problems" && a.runtime.coreDiagnostic(request) {
			descriptor.Scope = control.Domain
		}
		if fault := request.Validate(descriptor); fault != nil {
			err = fault
		}
	}
	if err != nil {
		command.result <- failedControl(request, control.Invalid, err.Error())
		return
	}
	if descriptor.HumanOnly || descriptor.Effect == control.Authority {
		command.result <- failedControl(request, control.Denied, "human-owned operation is not offered through agent control")
		return
	}
	if command.accessOnly == "" && descriptor.Effect != control.Read && request.Caller.Kind == control.AgentCaller && !requestsShellAccess(request.CommandID) {
		if _, ok := control.NewApproval(request, descriptor).Authorized(command.ctx); !ok {
			command.result <- failedControl(request, control.Denied, "exact control authorization changed before admission")
			return
		}
	}
	if request.Caller.Kind == control.ExternalCaller {
		a.runtime.mu.Lock()
		client := a.runtime.clients[owner.ClientID]
		a.runtime.mu.Unlock()
		client.mu.Lock()
		allowed := client.controlExternal[a.id][descriptor.Effect]
		client.mu.Unlock()
		if !allowed {
			command.result <- failedControl(request, control.Denied, "external control effect is outside the configured grant")
			return
		}
	}
	if descriptor.Scope == control.Shell {
		a.controlWorkers.Add(1)
		go func() {
			defer a.controlWorkers.Add(-1)
			result := a.executeShellControl(command.ctx, owner, request, descriptor)
			command.result <- result
		}()
		return
	}
	if !a.startControlDomainJob(command, owner, descriptor) {
		command.result <- failedControl(request, control.Unavailable, "domain control command unavailable")
	}
}

// A shell epoch owns presentation, while the requesting caller owns the durable
// receipt. These are distinct identities: external/native receipt observation
// must not accidentally look in the target shell's private map.
func (a *actor) executeShellControl(ctx context.Context, owner coreprotocol.Owner, in control.Request, descriptor control.Descriptor) control.Result {
	journal := descriptor.Effect != control.Read
	request := coreprotocol.Request{ID: in.ID, Owner: owner, WorkspaceID: a.id, Method: coreprotocol.ControlExecute, Payload: mustPayload(&in)}
	if journal {
		prior, fresh, err := a.receipts.Begin(ctx, request)
		if err != nil {
			return failedControl(in, control.OperationFailed, err.Error())
		}
		if !fresh {
			var result control.Result
			if prior.State == "completed" && coreprotocol.Decode(prior.Response.Payload, &result) == nil {
				return result
			}
			return uncertainControl(in.ID)
		}
	}
	var result control.Result
	if descriptor.Effect == control.Execute && strings.HasPrefix(in.CommandID, "notebook.") {
		release, fault := a.checkNotebookExecution(ctx, in)
		if fault != nil {
			result = failedControl(in, fault.Code, fault.Message)
		} else {
			defer release()
		}
	}
	if result.Fault == nil {
		var err error
		result, err = a.runtime.RequestShellControl(ctx, a.id, *in.Target.Shell, coreprotocol.ControlEnvelope{Request: in, Descriptor: descriptor})
		if err != nil && result.RequestID == "" {
			result = failedControl(in, control.OperationFailed, err.Error())
		}
	}
	result = coreprotocol.BoundControlResult(in, result, journal)
	if journal {
		if err := a.receipts.Complete(context.WithoutCancel(ctx), request, coreprotocol.Response{ID: in.ID, Payload: mustPayload(&result)}); err != nil {
			return uncertainControl(in.ID)
		}
	}
	return result
}

func failedControl(request control.Request, code control.FaultCode, message string) control.Result {
	return control.Result{RequestID: request.ID, OperationID: request.ID, State: control.Failed, Fault: &control.Fault{Code: code, Message: message}}
}

func (a *actor) startControlDomainJob(command *actorControlCommand, owner coreprotocol.Owner, descriptor control.Descriptor) bool {
	in := command.request.Clone()
	if a.clearingSession && descriptor.Effect != control.Read {
		command.result <- failedControl(in, control.Unavailable, "A session is being cleared. Try again when it finishes.")
		return true
	}
	if a.historyBusy && (in.CommandID == coreprotocol.AgentCompact || in.CommandID == "session.create" || in.CommandID == "session.open" || in.CommandID == "history.apply" || in.CommandID == "git.discard_reviewed" || in.CommandID == "execution.create") {
		command.result <- failedControl(in, control.Denied, "history restore owns admission")
		return true
	}
	pin := in.CommandID == coreprotocol.SessionPin
	if a.lifecycle && (pin || in.CommandID == "session.create" || in.CommandID == "session.open") {
		command.result <- failedControl(in, control.Unavailable, "session creation owns admission")
		return true
	}
	if in.CommandID == "operation.receipt" {
		var input coreprotocol.ReceiptRequest
		if err := controlDecode(in.Input, &input); err != nil || input.RequestID == "" {
			command.result <- failedControl(in, control.Invalid, "exact original request_id required")
			return true
		}
		a.controlWorkers.Add(1)
		go func() {
			defer a.controlWorkers.Add(-1)
			receipt, err := a.receipts.Lookup(command.ctx, owner.ClientID, input.RequestID)
			if err != nil || receipt.WorkspaceID != a.id {
				command.result <- failedControl(in, control.Unavailable, "receipt unavailable for this exact caller/workspace")
				return
			}
			result := control.Result{RequestID: in.ID, OperationID: in.ID, State: control.Committed, Output: controlJSON(receipt.View())}
			command.result <- coreprotocol.BoundControlResult(in, result, false)
		}()
		return true
	}
	// Routing edits and the Accounts page commit the same application entity.
	// Read and validate the revision only when the settings lane is free.
	// Inspection captures a detached revision. A slow directory GET must
	// not hold the settings writer while the user saves another change.
	settings := strings.HasPrefix(in.CommandID, "settings.") || strings.HasPrefix(in.CommandID, "openrouter.") && descriptor.Effect != control.Read
	if settings && a.settingsBusy {
		if len(a.controlQueue) >= 16 {
			command.result <- failedControl(in, control.Unavailable, "control settings queue is full")
		} else {
			a.controlQueue = append(a.controlQueue, command)
		}
		return true
	}
	if a.inFlight >= 16 {
		command.result <- failedControl(in, control.Unavailable, "control capacity occupied")
		return true
	}
	request := coreprotocol.Request{ID: in.ID, Owner: owner, WorkspaceID: a.id, Method: coreprotocol.ControlExecute, Payload: mustPayload(&in)}
	journal := descriptor.Effect != control.Read
	if journal {
		prior, fresh, err := a.receipts.Begin(a.ctx, request)
		if err != nil {
			command.result <- failedControl(in, control.OperationFailed, err.Error())
			return true
		}
		if !fresh {
			var result control.Result
			if prior.State == "completed" && coreprotocol.Decode(prior.Response.Payload, &result) == nil {
				command.result <- result
			} else {
				command.result <- uncertainControl(in.ID)
			}
			return true
		}
	}
	run, apply, finish, handled := a.prepareControlHistory(in, owner)
	if command.accessOnly != "" {
		// This route can only enqueue a decision. If the owner changed between
		// inspection and admission, do not fall through to the original input.
		root, err := a.controlDomainRoot(context.Background(), in)
		if err == nil && terminalMutationTarget(in) == command.accessOnly {
			run, apply, handled = a.prepareAccessControl(in, root, command.accessOnly)
		}
		if err != nil || !handled {
			run, apply, handled = controlFailure(in, control.Stale, "Terminal access changed. Check the terminal before you try again.")
		}
	} else if command.peerSettings {
		run, apply, handled = a.prepareSettingsRead(in, true)
	} else if !handled {
		run, apply, handled = a.prepareControlDomain(in, owner)
	}
	var lifecycle *workspace.SessionLifecycleOperation
	if in.CommandID == "session.create" || in.CommandID == "session.open" {
		var input struct {
			SessionID string `json:"session_id"`
		}
		if err := controlDecode(in.Input, &input); err != nil {
			run, apply, handled = controlFailure(in, control.Invalid, err.Error())
		} else {
			var err error
			lifecycle, err = a.ws.PrepareAgentSession(input.SessionID)
			if err != nil {
				run, apply, handled = controlFailure(in, control.OperationFailed, err.Error())
			} else {
				handled = true
			}
		}
	}
	if !handled {
		result := failedControl(in, control.Unavailable, "domain control command unavailable")
		if journal {
			_ = a.receipts.Complete(a.ctx, request, coreprotocol.Response{ID: in.ID, Payload: mustPayload(&result)})
		}
		command.result <- result
		return true
	}
	a.inFlight++
	if lifecycle != nil || pin {
		a.lifecycle = true
	}
	if in.CommandID == "session.clear" && a.clearingSession {
		finish = func() { a.clearingSession = false }
	}
	historyMutation := in.CommandID == "history.apply" || in.CommandID == "git.discard_reviewed"
	if historyMutation {
		a.historyBusy = true
		release := finish
		finish = func() {
			if release != nil {
				release()
			}
			a.historyBusy = false
		}
	}
	if settings {
		a.holdSettings(in.CommandID)
	}
	work := func() {
		var result control.Result
		var lifecycleResult workspace.SessionLifecycleResult
		panicked := false
		func() {
			defer func() {
				if recovered := recover(); recovered != nil {
					logger.RecoveredPanic("control operation", recovered)
					panicked = true
					result = uncertainControl(in.ID)
					result.Fault.Message = fmt.Sprintf("operation panicked: %v; inspect original receipt before retrying", recovered)
				}
			}()
			if lifecycle != nil {
				lifecycleResult = lifecycle.Run(command.ctx)
				result = control.Result{RequestID: in.ID, OperationID: in.ID, State: control.Committed}
			} else {
				result = run(command.ctx)
				if len(result.Output) > control.MaxValueBytes {
					result = control.PageOutput(command.ctx, &a.runtime.inspections, control.OutputOwner(in, control.ShellOwner(owner)), control.DomainOutput, in, result)
				}
			}
		}()
		completion := make(chan coreprotocol.Response, 1)
		a.jobs <- actorJobResult{command: actorCommand{result: completion}, admitted: true, lifecycle: lifecycle != nil || pin, settings: settings, finish: finish, apply: func() coreprotocol.Response {
			defer func() {
				if recovered := recover(); recovered != nil {
					logger.RecoveredPanic("control publication", recovered)
					result = uncertainControl(in.ID)
					result.Fault.Message = fmt.Sprintf("publication panicked: %v; inspect original receipt before retrying", recovered)
				}
				result = coreprotocol.BoundControlResult(in, result, journal)
				if journal {
					if err := a.receipts.Complete(context.Background(), request, coreprotocol.Response{ID: in.ID, Payload: mustPayload(&result)}); err != nil {
						result = uncertainControl(in.ID)
					}
				}
				command.result <- result
			}()
			if apply != nil && !panicked {
				result = apply(result)
			}
			if lifecycle != nil && !panicked {
				out := a.ws.ApplyAgentSession(lifecycleResult)
				if out.Error != "" {
					result = failedControl(in, control.OperationFailed, out.Error)
				} else {
					result.ResourceIDs = []string{out.SessionID, out.OrchID}
					result.Output = controlJSON(out)
					a.publishOpenedFamily(out.OrchID)
				}
			}
			if result.Fault == nil && descriptor.Effect != control.Read {
				a.changed(nil)
				if settings {
					a.broadcast(coreprotocol.Change{Settings: true, Sessions: true})
				}
			}
			return coreprotocol.Response{}
		}}
	}
	if strings.HasPrefix(in.CommandID, "terminal.") && in.CommandID != "terminal.wait" {
		if !a.terminalLane.Submit(func(context.Context) { work() }) {
			command.result <- failedControl(in, control.Unavailable, "terminal owner closing")
			a.inFlight--
			if settings {
				a.settingsBusy = false
			}
		}
	} else if strings.HasPrefix(in.CommandID, "document.") || strings.HasPrefix(in.CommandID, "notebook.") && in.CommandID != "notebook.events" || strings.HasPrefix(in.CommandID, "files.") {
		if !a.resourceLane.Submit(func(context.Context) { work() }) {
			command.result <- failedControl(in, control.Unavailable, "resource owner closing")
			a.inFlight--
			if settings {
				a.settingsBusy = false
			}
		}
	} else {
		go work()
	}
	return true
}

// controlJSON renders a semantic control output document.
func controlJSON(value any) json.RawMessage { raw, _ := json.Marshal(value); return raw }

// mustPayload encodes a control value for its receipt; control values always
// have generated codecs.
func mustPayload(value coreprotocol.Value) []byte { raw, _ := coreprotocol.Marshal(value); return raw }

var _ control.Runtime = (*actorControlRuntime)(nil)
