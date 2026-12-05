package transcript

import (
	"slices"

	"crude/types/conversation"
	"crude/types/recovery"
)

// RecoveryMessage is the one live/hydrated presentation of a retained incident.
// The runtime owns its lifecycle; this projection never schedules a retry.
func RecoveryMessage(status recovery.Status) conversation.Message {
	copy := status
	timestamp := status.StartedAt
	if status.State == recovery.Failed && !status.UpdatedAt.IsZero() || timestamp.IsZero() {
		// A terminal verdict belongs where it happened, even on cold resume
		// after a previously recoverable interruption in the same turn.
		timestamp = status.UpdatedAt
	}
	return conversation.Message{
		InternalID: status.ID, Role: conversation.RoleStatus, Content: status.Detail,
		Time: timestamp, TurnGeneration: status.Generation,
		LifecycleOperationID: status.ID, LifecyclePhase: "recovery_" + string(status.State),
		LifecycleRetryAttempt: status.Attempt, LifecycleRetryAt: status.RetryAt,
		Recovery: &copy,
	}
}

// UpdateRecovery replaces one stable row, rather than adding a diagnostic for
// each failed attempt. A later incident keeps its own immutable identity.
func (c *Conversation) UpdateRecovery(status recovery.Status) bool {
	if c == nil || status.ID == "" {
		return false
	}
	message := c.byID[status.ID]
	if message == nil {
		c.AppendMessage(RecoveryMessage(status))
		return true
	}
	if message.Recovery != nil && *message.Recovery == status {
		return false
	}
	terminalFailure := status.State == recovery.Failed && (message.Recovery == nil || message.Recovery.State != recovery.Failed)
	*message = RecoveryMessage(status)
	if terminalFailure {
		// Move the same incident into the normal terminal position. Publish
		// order and contents together, without touching accepted work or queued input.
		if index := slices.Index(c.messages, message); index >= 0 && index < len(c.messages)-1 {
			c.messages = slices.Delete(c.messages, index, index+1)
			c.insertMessage(message)
		}
	}
	c.lastRecovery = status
	c.commitChange(message)
	return true
}

// MergeRecoveryRows joins archived incidents by their stable identity.
func MergeRecoveryRows(views []conversation.Message, records []recovery.Status) []conversation.Message {
	byID := make(map[string]int, len(views))
	for index, view := range views {
		byID[view.InternalID] = index
	}
	for _, record := range records {
		message := RecoveryMessage(record)
		if index, exists := byID[record.ID]; exists {
			views[index] = message
		} else {
			byID[record.ID] = len(views)
			views = append(views, message)
		}
	}
	return views
}

// LatestRecovery returns the newest accepted incident projection.
func (c *Conversation) LatestRecovery() recovery.Status {
	if c == nil {
		return recovery.Status{}
	}
	return c.lastRecovery
}
