package viewmodel

import (
	"crude/agent/sessiondb"
	"crude/workspace"
)

// askFeature holds Ask Crude requests that wait for their chat or file.
type askFeature struct {
	// arrivals are Ask Crude requests whose new chat has not reached this
	// shell; chips wait for their session's draft to finish loading.
	arrivals map[string]*askRequest
	chips    map[*workspace.Session][]sessiondb.Reference
	// sends are prepared Ask Crude prompts waiting for their file's save.
	sends []askPendingSend
}
