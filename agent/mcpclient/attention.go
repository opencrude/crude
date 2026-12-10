package mcpclient

import captypes "crude/types/capability"

// SetAttentionSink observes a failure of an exact registered server. The sink
// must not call the manager or perform I/O.
func (manager *Manager) SetAttentionSink(sink func(captypes.Entry)) {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	manager.attention = sink
}

func (manager *Manager) reportAttention(entry *connection) {
	if manager.attention == nil || entry.config.Disabled {
		return
	}
	switch entry.state.State {
	case "failed", "needs sign-in":
		manager.attention(captypes.Entry{
			Kind: captypes.KindMCP, ID: entry.config.ID, Origin: entry.config.Scope,
			Name: entry.config.Name, State: entry.state.State, MentionRevision: entry.serverRevision,
		})
	}
}
