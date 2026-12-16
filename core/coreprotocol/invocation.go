package coreprotocol

import "crude/workspace"

// InvocationSessionRequest asks for the invocation of an editor selection in a session.
type InvocationSessionRequest struct {
	SessionID string                        `json:"session_id,omitempty"`
	Selection workspace.InvocationSelection `json:"selection"`
	// Incognito asks session.new to create the root with Incognito already
	// on, so no shell ever sees it as saved. Only session.new takes it.
	Incognito bool `json:"incognito,omitempty"`
}
