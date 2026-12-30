package chatprojection

import (
	"crude/types/command"
	"crude/types/conversation"
)

type commandOrigin struct {
	index   int
	message *conversation.ChatMessage
}

type commandSettlement struct {
	index   int
	message *conversation.ChatMessage
}

func commandStart(message *conversation.ChatMessage) bool {
	switch message.ToolName {
	case "capability_activate", "execute_command", "async_execute_command", "exec_command":
		return message.ToolOutcome.ID != ""
	}
	return false
}

func settlementID(message *conversation.ChatMessage) string {
	if !isCommandOutcome(message) || message.Collaboration.Command == nil {
		return ""
	}
	info := message.Collaboration.Command
	return command.JobID(info.TaskID, info.PID, info.StartedAt)
}

// indexCommandEvidence runs only on a source change. It widens the incremental
// rebuild to an originating row when a later exact settlement changes that row.
// The canonical audit and journal messages are never rewritten or acknowledged.
func (r *Renderer) indexCommandEvidence(canonical []*conversation.ChatMessage, from int, changed, parsed map[string]bool) int {
	if r.commandOrigins == nil || from == 0 {
		r.commandOrigins = make(map[string]commandOrigin)
		r.commandSettlements = make(map[string]commandSettlement)
		r.commandRefs = make(map[string][]string)
	}
	affected := make(map[string]bool)
	for _, prior := range r.activityCanon[min(from, len(r.activityCanon)):] {
		for _, id := range r.commandRefs[prior.InternalID] {
			if origin, ok := r.commandOrigins[id]; ok && origin.index >= from {
				delete(r.commandOrigins, id)
			}
			if settlement, ok := r.commandSettlements[id]; ok && settlement.index >= from {
				delete(r.commandSettlements, id)
			}
			affected[id] = true
		}
		delete(r.commandRefs, prior.InternalID)
	}
	for index := from; index < len(canonical); index++ {
		message := canonical[index]
		leaves := []*conversation.ChatMessage{message}
		if message.ToolName == "multi_tool_use.parallel" {
			batch, ok := r.activityBatches[message.InternalID]
			if !ok || changed[message.InternalID] && !parsed[message.InternalID] {
				batch = parallelMessages(message)
				r.activityBatches[message.InternalID] = batch
			}
			leaves = batch
		}
		for _, leaf := range leaves {
			if commandStart(leaf) {
				id := leaf.ToolOutcome.ID
				// An execution has one originating call, not a later output poll.
				if _, exists := r.commandOrigins[id]; !exists {
					r.commandOrigins[id] = commandOrigin{index: index, message: leaf}
				}
				affected[id] = true
				r.commandRefs[message.InternalID] = append(r.commandRefs[message.InternalID], id)
			}
		}
		if id := settlementID(message); id != "" {
			r.commandSettlements[id] = commandSettlement{index: index, message: message}
			affected[id] = true
			r.commandRefs[message.InternalID] = append(r.commandRefs[message.InternalID], id)
		}
	}
	for id := range affected {
		if origin, exists := r.commandOrigins[id]; exists {
			from = min(from, origin.index)
			changed[origin.message.InternalID] = true
		}
	}
	return from
}

// projectCommandEvidence joins a background command to its outcome. The one row
// for both is where the command started after a success, and where the agent
// learned of it after a failure: above, a person would not see it.
func (r *Renderer) projectCommandEvidence(message *conversation.ChatMessage) *conversation.ChatMessage {
	if commandStart(message) {
		if settlement, ok := r.commandSettlements[message.ToolOutcome.ID]; ok {
			if r.failsLater(settlement.message) {
				return nil
			}
			return settledCommand(message, settlement.message)
		}
	}
	if id := settlementID(message); id != "" {
		if origin, exists := r.commandOrigins[id]; exists {
			if r.failsLater(message) {
				return settledCommand(origin.message, message)
			}
			return nil
		}
	}
	return message
}

// settledCommand is a presentation-only copy. It keeps the originating
// identity, operands, permission decision and initial result for expansion.
func settledCommand(origin, settlement *conversation.ChatMessage) *conversation.ChatMessage {
	projected := *origin
	projected.Role = conversation.RoleUser
	projected.Collaboration = settlement.Collaboration
	return &projected
}

// failsLater reports a failure that shows where the agent learned of it. The
// compact view folds it with the work in any case.
func (r *Renderer) failsLater(settlement *conversation.ChatMessage) bool {
	return !r.brief && !settlement.Collaboration.Command.Uncertain && workOutcomeOf(settlement) == workFailed
}
