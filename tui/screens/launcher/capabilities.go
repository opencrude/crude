package launcher

import (
	"fmt"

	"crude/tui/ui"
	captypes "crude/types/capability"
)

func (h *homePage) resetCapabilities() {
	h.skills.SetLabel("Skills")
	h.mcp.SetLabel("MCP servers")
}

// SetCapabilities says in one line how many skills and servers agents can use
// here, and which of them wait for the person. Each part opens its manager. The
// viewmodel strips bindings belonging to inactive agents before delivery.
func (s *Screen) SetCapabilities(snapshot captypes.Snapshot) {
	skills, ready, attention := 0, 0, 0
	for _, entry := range snapshot.Entries {
		switch entry.Kind {
		case captypes.KindSkill:
			if entry.State == "available" && entry.Mode != "disabled" && !snapshot.Settings.Skills[entry.ID].Disabled {
				skills++
			}
		case captypes.KindMCP:
			if entry.State == "disabled" || snapshot.Settings.Connections[entry.ID].Disabled {
				continue
			}
			switch connectionState(snapshot, entry) {
			case "connected", "ready":
				ready++
			case "failed", "needs sign-in", "unavailable", "setup required", "approval required":
				attention++
			}
		}
	}
	count := func(n int, one, many string) string {
		if n == 1 {
			return "1 " + one
		}
		return fmt.Sprintf("%d %s", n, many)
	}
	skillText, serverText := "Add skills", "Add MCP servers"
	if skills > 0 {
		skillText = count(skills, "skill", "skills")
	}
	if ready > 0 {
		serverText = count(ready, "MCP server", "MCP servers")
	}
	if snapshot.Error != "" && skills == 0 && ready+attention == 0 {
		skillText, serverText = "Skills are not available", "MCP servers are not available"
	}
	s.home.mcp.SetVariant(ui.VariantSecondary)
	if attention > 0 {
		serverText = count(attention, "MCP server needs you", "MCP servers need you")
		s.home.mcp.SetVariant(ui.VariantDanger)
	}
	s.home.skills.SetLabel(ui.ActionIcon{Nerd: "\uf0d0"}.Prefix(s.nerd, skillText))
	s.home.mcp.SetLabel(ui.ActionIcon{Nerd: "\uf1e6"}.Prefix(s.nerd, serverText))
}

// connectionState prefers the live state of a server to the configured one.
func connectionState(snapshot captypes.Snapshot, entry captypes.Entry) string {
	state := entry.State
	for _, connection := range snapshot.Connections {
		if connection.ID != entry.ConnectionID && connection.ID != entry.ID {
			continue
		}
		// Invalid configuration is already authoritative attention evidence; an
		// idle transport must not hide it as not started.
		if entry.State == "not started" {
			state = connection.State
		}
		if connection.Cached && state == "connected" {
			state = "not started"
		}
		break
	}
	if state == "not started" && snapshot.Settings.Connections[entry.ID].IsBuiltin() {
		return "ready" // Crude's own servers start on an agent's first request
	}
	return state
}
