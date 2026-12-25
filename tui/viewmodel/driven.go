package viewmodel

import (
	"strings"

	"crude/agent/provider"
)

// drivenAgent reports whether an outside app drives the agent over MCP: the
// agent's model is a client of an MCP client account. Such an agent is an
// ordinary Crude agent; this mark is the one thing that differs.
func (m *App) drivenAgent(id string) bool {
	if id == "" || m.ws == nil || m.ws.AgentMgr() == nil {
		return false
	}
	node := m.ws.AgentMgr().Node(id)
	if node == nil {
		return false
	}
	identity := nextConnection(node, m.ws.AgentModelIdentity(id))
	return strings.EqualFold(m.ws.AccountProtocol(identity.AccountID), provider.DrivenProtocolID)
}
