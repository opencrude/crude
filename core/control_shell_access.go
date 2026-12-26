package core

import (
	"context"
	"encoding/json"

	"crude/core/coreprotocol"
	"crude/core/shellaccess"
	"crude/types/control"
	"crude/workspace/commandrun"
)

// These commands enqueue requests only. Their human-only decision belongs
// to the retained access job, not a blocking preflight on the agent turn.
// This does not exempt any terminal input or ordinary command from review.
func requestsShellAccess(id string) bool {
	return id == "agent.elevate" || id == "terminal.elevate" || id == "terminal.run_as"
}

// A terminal mutation is bound to the typed lease or resource, never an
// unrelated id in an unknown field. No input survives an access request.
func terminalMutationTarget(in control.Request) string {
	var id string
	switch in.CommandID {
	case coreprotocol.TerminalControl, coreprotocol.TerminalClose:
		var r coreprotocol.TerminalIDRequest
		if controlDecode(in.Input, &r) != nil {
			return ""
		}
		id = r.ID
	case coreprotocol.TerminalInput:
		var r coreprotocol.TerminalInputRequest
		if controlDecode(in.Input, &r) != nil {
			return ""
		}
		id = r.Lease.TerminalID
	case coreprotocol.TerminalProcess:
		var r coreprotocol.TerminalProcessRequest
		if controlDecode(in.Input, &r) != nil {
			return ""
		}
		id = r.Lease.TerminalID
	}
	if in.Target.ResourceID != "" && in.Target.ResourceID != id {
		return ""
	}
	return id
}

// A control call may ask. Only the separate shell RPC can answer. Held
// terminal leases are not elevation grants: check again on every mutation.
func (a *actor) prepareAccessControl(in control.Request, root, terminal string) (func(context.Context) control.Result, func(control.Result) control.Result, bool) {
	id := in.Caller.AgentID
	if in.Caller.Kind != control.AgentCaller || id == "" {
		return controlFailure(in, control.Denied, "Only a live agent can request shell access. Use a Crude window.")
	}
	m := a.ws.ShellManager(id)
	v := m.Rights()
	if v.Lost {
		return controlFailure(in, control.Unavailable, "The authorized shell disconnected. Ask the user to clear access and request it again.")
	}
	if v.Owner == "" {
		return controlFailure(in, control.Unavailable, "The agent is no longer available.")
	}
	if terminal != "" {
		info, ok := a.ws.TermMgr.Get(terminal)
		if !ok || !info.Access || permitsTerminal(m, v.Core, info.Account) {
			return nil, nil, false
		}
		v.Account = info.Account
		v.Purpose, v.Terminal = "use", terminal
	} else {
		v.Purpose, v.Account, v.Terminal = "terminal", "", ""
		switch in.CommandID {
		case "agent.elevate":
			v.Purpose = "shell"
		case "terminal.run_as":
			var args struct {
				Account string `json:"account"`
			}
			if err := controlDecode(in.Input, &args); err != nil {
				return controlFailure(in, control.Invalid, err.Error())
			}
			if err := shellaccess.ValidateAccount(args.Account); err != nil {
				return controlFailure(in, control.Invalid, err.Error())
			}
			v.Account = args.Account
		}
	}
	if v.Windows && (v.Account != "" || !v.Core && !v.Shell) && in.Target.Shell != nil && v.Purpose != "use" {
		shell := in.Target.Shell
		a.runtime.mu.Lock()
		c := a.runtime.clients[shell.ClientID]
		a.runtime.mu.Unlock()
		if c == nil || c.Owner.Epoch != shell.Epoch || !a.validClient(c) {
			return controlFailure(in, control.Stale, "Reconnect the original Crude window.")
		}
		c.mu.Lock()
		local := c.localHost
		c.mu.Unlock()
		if !local {
			return controlFailure(in, control.Denied, commandrun.RemoteUAC)
		}
	}
	terminals := a.ws.Terminals
	return func(ctx context.Context) control.Result {
		job, err := a.startAccessTask(ctx, id, root, m, terminals, v)
		if err != nil {
			return failedControl(in, control.Unavailable, err.Error())
		}
		output, _ := json.Marshal(map[string]string{"handle": job.Handle, "task_id": job.TaskID, "status": "The access request is a background job. Continue working. Wait for its outcome before using access. No input was sent."})
		return control.Result{RequestID: in.ID, OperationID: in.ID, State: control.Committed, Output: output}
	}, nil, true
}
