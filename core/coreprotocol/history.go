package coreprotocol

import (
	"crude/agent/sessionimport"
	"crude/workspace"
)

// The calls that read the sessions of other agents for import. They read the
// agents' files on the core's computer and start no agent.
const (
	HistoryPage = "settings.history.page"
	HistoryRead = "settings.history.read"
)

// HistoryPageRequest asks for one page of the sessions that other agents
// keep.
type HistoryPageRequest struct {
	Query sessionimport.Query `json:"query"`
}

// HistoryPageResult is one page, newest first.
type HistoryPageResult struct {
	Page sessionimport.Page `json:"page"`
}

// HistoryReadRequest reads one listed session whole, for its preview.
type HistoryReadRequest struct {
	Entry sessionimport.Entry `json:"entry"`
}

// HistoryReadResult is a session's preview.
type HistoryReadResult struct {
	Preview workspace.HistoryPreview `json:"preview"`
}
