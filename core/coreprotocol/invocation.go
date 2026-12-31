package coreprotocol

import "crude/workspace"

// InvocationSessionRequest asks for the invocation of an editor selection in a session.
type InvocationSessionRequest struct {
	// AutomaticErrand is the captured policy generation of a preload. Zero is explicit.
	AutomaticErrand uint64                        `json:"automatic_errand,omitempty"`
	SessionID       string                        `json:"session_id,omitempty"`
	Selection       workspace.InvocationSelection `json:"selection"`
	// Incognito asks session.new to create the root with Incognito already
	// on, so no shell ever sees it as saved. Only session.new takes it.
	Incognito bool `json:"incognito,omitempty"`
	// AgentSession asks session.new to import this session from the history
	// of the agent program that Selection.AccountID names. The new session
	// holds the agent session's conversation and continues it.
	AgentSession string `json:"agent_session,omitempty"`
	// History asks session.new to save a previewed session of another agent,
	// read from that agent's own files, as the new session.
	History *workspace.HistoryImportRequest `json:"history,omitempty"`
}
