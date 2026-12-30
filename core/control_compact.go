package core

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"crude/agent/collaboration"
	"crude/types/control"
)

type compactAnswer struct {
	AgentID      string `json:"agent_id"`
	Status       string `json:"status"`
	Message      string `json:"message"`
	OperationID  string `json:"operation_id,omitempty"`
	ContextUsed  *int64 `json:"context_used_tokens,omitempty"`
	ContextLimit *int64 `json:"context_limit_tokens,omitempty"`
}

func (a *actor) prepareControlCompact(in control.Request) (func(context.Context) control.Result, func(control.Result) control.Result, bool) {
	var args struct {
		AgentIDs []string `json:"agent_ids"`
		Children bool     `json:"children"`
	}
	if in.Caller.Kind != control.AgentCaller || a.ws.Collaboration == nil || a.ws.AgentMgr == nil {
		return controlFailure(in, control.Denied, "Run this command from an agent in this workspace.")
	}
	// A null or misspelled selector is not a request for the caller.
	var fields map[string]json.RawMessage
	if err := controlDecode(in.Input, &fields); err != nil || fields == nil {
		return controlFailure(in, control.Invalid, "Use {} for yourself or specify the agents to compact.")
	}
	for key, raw := range fields {
		if (key != "agent_ids" && key != "children") || string(raw) == "null" || key == "children" && string(raw) != "true" {
			return controlFailure(in, control.Invalid, "Use agent_ids or children: true. Use {} for yourself.")
		}
	}
	if err := controlDecode(in.Input, &args); err != nil {
		return controlFailure(in, control.Invalid, "Specify a list of agent IDs or set children to true.")
	}
	if args.AgentIDs != nil && (args.Children || len(args.AgentIDs) == 0 || len(args.AgentIDs) > 64) {
		return controlFailure(in, control.Invalid, "Specify 1 to 64 agent IDs or set children to true, not both.")
	}
	ids := args.AgentIDs
	if args.Children {
		if parent := a.ws.AgentMgr.Node(in.Caller.AgentID); parent != nil {
			for _, node := range parent.Children {
				if !node.IsCompleted() {
					ids = append(ids, node.ID)
				}
			}
		}
	} else if ids == nil {
		ids = []string{in.Caller.AgentID}
	}
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if id == "" || len(id) > 256 || strings.TrimSpace(id) != id || seen[id] {
			return controlFailure(in, control.Invalid, "Use each exact agent ID once. Find IDs with agent_list.")
		}
		seen[id] = true
	}
	store := a.ws.Collaboration
	// Read the journal off the actor. Only the actor below can admit work in
	// a still-open session. Never resolve a name or open a saved session.
	targets := make([]collaboration.Agent, len(ids))
	run := func(ctx context.Context) control.Result {
		for i, id := range ids {
			target, err := store.Agent(ctx, id)
			if err != nil && !errors.Is(err, collaboration.ErrNotFound) {
				return failedControl(in, control.Unavailable, "Cannot check the agents now. Try again later.")
			}
			targets[i] = target
		}
		return control.Result{RequestID: in.ID, OperationID: in.ID, State: control.Committed}
	}
	apply := func(result control.Result) control.Result {
		if result.Fault != nil {
			return result
		}
		if _, err := a.controlCaller(in.Caller, in.Target); err != nil {
			return failedControl(in, control.Stale, "The calling run ended. Request compaction from the current run.")
		}
		if a.historyBusy || a.clearingSession || a.ctx.Err() != nil {
			return failedControl(in, control.Unavailable, "The workspace is busy. Try again after the current operation.")
		}
		answers := make([]compactAnswer, 0, len(ids))
		for i, id := range ids {
			agent := targets[i]
			if args.Children && (agent.ParentID != in.Caller.AgentID || agent.CurrentRunID == "" || agent.Presence != collaboration.RuntimeAttached) {
				continue
			}
			answers = append(answers, a.compactAgent(in.Caller.AgentID, id, agent))
		}
		out := struct {
			Agents  []compactAnswer `json:"agents"`
			Message string          `json:"message,omitempty"`
		}{Agents: answers}
		if len(answers) == 0 {
			out.Message = "You have no running children. No action is needed."
		}
		result.Output = controlJSON(out)
		return result
	}
	return run, apply, true
}

func (a *actor) compactAgent(caller, id string, agent collaboration.Agent) compactAnswer {
	out := compactAnswer{AgentID: id, Status: "refused"}
	node := a.ws.AgentMgr.Node(id)
	sess := a.ws.SessionForAgent(id)
	switch {
	case agent.ID != id:
		out.Message = "This agent is not in this workspace. Check agent_list."
	case agent.State == collaboration.AgentClosed:
		out.Message = "This agent is closed. Reopen it first."
	case agent.State == collaboration.AgentSuspended:
		out.Message = "This agent is suspended. Resume it first."
	case node == nil || sess == nil || agent.Presence != collaboration.RuntimeAttached:
		out.Message = "This agent is not active here. Open its session first."
	case (node.Parent == nil && (agent.ParentID != "" || agent.SessionID != sess.SessionID)) || (node.Parent != nil && agent.ParentID != node.Parent.ID):
		out.Message = "The agent changed sessions. Check agent_list."
	case sess.Incognito && caller != id:
		out.Message = "Only this Incognito agent can compact its context. Ask it to do so."
	case node.Parent != nil && (node.IsCompleted() || agent.CurrentRunID == ""):
		out.Message = "This child has finished. Start a new assignment if needed."
	default:
		if usage, ok := a.ws.AgentUsage(id); ok {
			u := usageScopeRecord(usage)
			out.ContextUsed, out.ContextLimit = u.ContextUsed, u.ContextLimit
		}
		prepared, result := a.prepareAgentCompaction(id, &agent)
		out.OperationID = result.OperationID
		if prepared.Run != nil {
			out.Status, out.Message, out.OperationID = "started", "Compaction started.", prepared.OperationID
			// The session has already registered and owns this exact worker. It
			// joins the operation on close, independently of the caller's lifetime.
			go func() {
				stop := context.AfterFunc(a.ctx, prepared.Cancel)
				defer stop()
				prepared.Run()
			}()
		} else if result.Error != "" {
			out.Message = result.Error
		} else {
			out.Status, out.Message = prepared.Decision, result.Desc
		}
	}
	return out
}
