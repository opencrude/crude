package transcript

import (
	"slices"
	"strings"
	"time"

	"crude/types/conversation"
)

// replyPrefix starts the identity of a message that a reply call shows. A
// reopened session gives the message the same identity.
const replyPrefix = "reply:"

// ShowReply shows the text of a reply call as an assistant message. The text
// grows while the call arrives and keeps the place where it first appeared.
func (c *Conversation) ShowReply(callID, text string) {
	if c == nil || callID == "" || strings.TrimSpace(text) == "" {
		return
	}
	message := c.byID[replyPrefix+callID]
	if message == nil {
		c.ClearTurnStatus()
		created := conversation.Message{InternalID: replyPrefix + callID, Role: conversation.RoleAssistant, Content: text, Time: time.Now()}
		c.attributeTurn(&created)
		c.AppendMessage(created)
		return
	}
	if added, grows := strings.CutPrefix(text, message.Content); grows {
		if added != "" {
			offset := len(message.Content)
			c.appendText(message, added)
			c.commitText(message, offset)
		}
		return
	}
	c.textMessage = nil
	message.Content = text
	c.commitChange(message)
}

// ShowsReply reports whether the user sees the text of a reply call.
func (c *Conversation) ShowsReply(callID string) bool {
	return c != nil && c.byID[replyPrefix+callID] != nil
}

// CompleteReply marks the text of a reply call as whole. The agent can work on
// for a long time after it, so a reader must not wait for the next message.
func (c *Conversation) CompleteReply(callID string) {
	if c == nil {
		return
	}
	if message := c.byID[replyPrefix+callID]; message != nil && !message.TextComplete {
		message.TextComplete = true
		c.commitChange(message)
	}
}

// InterruptReply marks a reply whose text was cut off, for example when the
// network dropped. A reply that arrived whole stays an ordinary message.
func (c *Conversation) InterruptReply(callID string) {
	if c == nil {
		return
	}
	if message := c.byID[replyPrefix+callID]; message != nil && !message.TextComplete && !message.Incomplete {
		message.Incomplete, message.IncompleteReason = true, "interrupted"
		c.commitChange(message)
	}
}

// TextComplete reports whether the text of a message cannot grow while its
// turn runs: its reply call closed, or other content follows it.
func (c *Conversation) TextComplete(id string) bool {
	if c == nil || c.byID[id] == nil {
		return false
	}
	if c.byID[id].TextComplete {
		return true
	}
	for _, message := range slices.Backward(c.messages) {
		if message.WaitingAtTail() || message.Role == conversation.RoleStatus && message.LifecycleOperationID == "" {
			continue // queued steering and transient turn status are not content
		}
		return message.InternalID != id
	}
	return false
}
