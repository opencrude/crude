package prompt

import (
	"fmt"
	"html"
)

// MCPServerMention names a server for one input. It conveys no external data
// and does not change the agent's tool authority.
func MCPServerMention(id string) string {
	return fmt.Sprintf("<mcp_server_mention id=%q>\nThe user named this MCP server. Use it if needed through the normal capability controls. This mention does not grant access or approve a connection or call.\n</mcp_server_mention>", html.EscapeString(id))
}

// CapabilityMentionLabel is the public chip caption, not its resolved context.
func CapabilityMentionLabel(label string) string {
	return fmt.Sprintf("<capability_mention label=%q />", html.EscapeString(label))
}
