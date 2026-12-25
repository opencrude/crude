package core

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"crude/agent/collaboration"
	"crude/agent/session"
	"crude/types/usertext"
	"crude/workspace"
)

var errIncognitoChat = usertext.InputError("This chat is Incognito. Only its own agent can read it.")

// incognitoChats knows which chats other agents cannot read. It is a copy, so a
// worker can use it.
type incognitoChats struct {
	open   map[string]bool // sessions that are open now
	caller string
}

func (a *actor) incognitoSessions() incognitoChats {
	chats := incognitoChats{open: make(map[string]bool)}
	for id, s := range a.ws.SessionsByID {
		if s.Incognito {
			chats.open[id] = true
		}
	}
	return chats
}

func (c incognitoChats) forCaller(agentID string) incognitoChats {
	c.caller = agentID
	return c
}

func (c incognitoChats) hidesFile(ctx context.Context, path string) bool {
	id, hidden := workspace.IncognitoSession(ctx, path)
	return hidden || c.open[id]
}

func (c incognitoChats) hides(ctx context.Context, journal *collaboration.Store, directory string, agent collaboration.Agent) bool {
	if agent.ID == c.caller {
		return false
	}
	path, err := session.AgentTranscriptPath(ctx, journal, directory, agent)
	return err == nil && c.hidesFile(ctx, path)
}

// agentByIDOrName accepts the name of an agent when exactly one agent has it: a
// user speaks of agents by name, and so do the agents.
func agentByIDOrName(ctx context.Context, journal *collaboration.Store, name string) (collaboration.Agent, error) {
	agent, err := journal.Agent(ctx, name)
	if err == nil || !errors.Is(err, collaboration.ErrNotFound) {
		return agent, err
	}
	found, listErr := journal.ListAgents(ctx, collaboration.AgentQuery{Query: name, IncludeClosed: true})
	if listErr != nil {
		return agent, listErr
	}
	var ids []string
	for _, candidate := range found {
		if strings.EqualFold(candidate.Name, name) {
			agent, ids = candidate, append(ids, candidate.ID)
		}
	}
	switch len(ids) {
	case 0:
		return collaboration.Agent{}, usertext.InputError(fmt.Sprintf("No agent has the ID or name %q. Find it with agent_list.", name))
	case 1:
		return agent, nil
	}
	return collaboration.Agent{}, usertext.InputError(fmt.Sprintf("%d agents have the name %q. Use one of these IDs: %s.", len(ids), name, strings.Join(ids, ", ")))
}
