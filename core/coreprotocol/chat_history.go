package coreprotocol

import (
	"crude/agent/sessiondb"
	"crude/types/conversation"
)

// ReadChatHistory reads earlier committed rows of an attached root.
const ReadChatHistory = "session.history_page"

// ChatHistoryRequest identifies the attached root and its exclusive seek key.
type ChatHistoryRequest struct {
	AgentID string                      `json:"agent_id"`
	Before  *sessiondb.TranscriptCursor `json:"before,omitempty"`
	Limit   int                         `json:"limit"`
}

// ChatHistoryPage contains archived presentation rows, not a live delta.
type ChatHistoryPage struct {
	Messages []conversation.Message      `json:"messages"`
	Before   *sessiondb.TranscriptCursor `json:"before,omitempty"`
}
