package transcript

import (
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
