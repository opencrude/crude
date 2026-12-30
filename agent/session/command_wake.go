package session

import (
	"context"
	"time"

	"crude/agent/collaboration"
	"crude/agent/tools"
)

// humanInputGrace is how long a command runs before a waiting human message can
// move it to the background. Most commands end sooner. Their result then
// arrives whole, and the model does not have to look for it under a handle.
var humanInputGrace = 2 * time.Second

// humanInputWake closes when a human message addressed to agentID is waiting
// for the agent to read it, including one sent just before the command
// started, or when the human asked to compact that agent's context. A blocking
// command then returns early as a background handle, so a shell sleep or slow
// build never keeps the user's message or /compact from the agent. It does not
// close before humanInputGrace. The command itself keeps running. Call it when
// the command starts. Cancel ctx to stop observing.
func (s *Session) humanInputWake(ctx context.Context, agentID string) <-chan struct{} {
	store := s.CollaborationStore()
	if store == nil || agentID == "" {
		return nil
	}
	identity, _ := ctx.Value(tools.ExecutionIdentityKey{}).(tools.ExecutionIdentity)
	compaction := s.compactionWake(agentID)
	wake := make(chan struct{})
	grace := time.NewTimer(humanInputGrace)
	notifications, unsubscribe := store.Subscribe()
	end := func() {
		select {
		case <-grace.C:
			close(wake)
		case <-ctx.Done():
		}
	}
	go func() {
		defer unsubscribe()
		defer grace.Stop()
		for {
			// Subscribing before the first read closes the read/subscribe gap.
			page, err := store.Page(ctx, collaboration.PageQuery{
				RecipientID: agentID, SteeringRunID: identity.RunID, Unadmitted: true, Kind: collaboration.EventHumanSteering, Limit: 1,
			})
			if err == nil && len(page.Events) > 0 {
				end()
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-compaction:
				end()
				return
			case _, open := <-notifications:
				if !open {
					return
				}
			}
		}
	}()
	return wake
}

// compactionWake is closed while the agent's running turn holds a human
// compaction request. Waits end on it so the next step boundary compacts
// immediately instead of after the wait's own timeout.
func (s *Session) compactionWake(agentID string) <-chan struct{} {
	if s == nil || agentID == "" {
		return nil
	}
	s.orchMu.Lock()
	orchestrator := s.orchestrators[agentID]
	s.orchMu.Unlock()
	if orchestrator == nil {
		if state := s.childCompactionState(agentID); state != nil {
			return state.pendingChildCompaction()
		}
	}
	return orchestrator.compactionPending()
}
