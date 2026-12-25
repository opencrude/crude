package workspace

import "slices"

// ActiveWork counts work that a core lifetime decision must not abandon.
type ActiveWork struct {
	Turns         int `json:"turns"`
	Children      int `json:"children"`
	AsyncCommands int `json:"async_commands"`
	Compaction    int `json:"compaction"`
	MemoryJobs    int `json:"memory_jobs"`
	Goals         int `json:"goals"`
	Loops         int `json:"loops"`
}

// Any reports whether any counted work is active.
func (a ActiveWork) Any() bool {
	return a.Turns+a.Children+a.AsyncCommands+a.Compaction+a.MemoryJobs+a.Goals+a.Loops > 0
}

// ActiveWork inspects every open session. Callers serialize it with workspace
// lifecycle changes (the core actor does).
func (w *Workspace) ActiveWork() ActiveWork {
	var out ActiveWork
	if w == nil {
		return out
	}
	for _, frontend := range w.Sessions {
		if frontend == nil || frontend.backend == nil {
			continue
		}
		a := frontend.backend.Activity()
		out.Turns += a.Turns
		out.Children += a.Children
		out.AsyncCommands += a.AsyncCommands
		out.Compaction += a.Compaction
		out.MemoryJobs += a.MemoryJobs
		goals, loops := frontend.backend.AutonomousWork()
		out.Goals += goals
		out.Loops += loops
	}
	if w.AgentMgr != nil && out.Turns == 0 && w.AgentMgr.AnyActive() {
		out.Turns = 1
	}
	return out
}

// BusyAgent is one open conversation and its work, which a core stop would
// interrupt. AgentID is its root agent; it is empty for an Incognito agent,
// whose identity is never advertised.
type BusyAgent struct {
	AgentID string
	Name    string
	Work    ActiveWork
}

// BusyAgents names the conversations that ActiveWork counts, in session
// order. Callers serialize it like ActiveWork.
func (w *Workspace) BusyAgents() []BusyAgent {
	return slices.DeleteFunc(w.OpenAgents(), func(agent BusyAgent) bool { return !agent.Work.Any() })
}

// OpenAgents names every open conversation with its work, in session order.
// Errand is always there, so it counts only while it works.
func (w *Workspace) OpenAgents() []BusyAgent {
	if w == nil {
		return nil
	}
	var out []BusyAgent
	for _, frontend := range w.Sessions {
		if frontend == nil || frontend.backend == nil {
			continue
		}
		a := frontend.backend.Activity()
		goals, loops := frontend.backend.AutonomousWork()
		work := ActiveWork{Turns: a.Turns, Children: a.Children, AsyncCommands: a.AsyncCommands,
			Compaction: a.Compaction, MemoryJobs: a.MemoryJobs, Goals: goals, Loops: loops}
		if work.Any() || !SessionIsErrand(frontend) && frontend.AgentID != "" {
			out = append(out, w.busyAgent(frontend, frontend.AgentID, work))
		}
	}
	busy := slices.ContainsFunc(out, func(agent BusyAgent) bool { return agent.Work.Any() })
	if busy || w.AgentMgr == nil || !w.AgentMgr.AnyActive() {
		return out
	}
	// ActiveWork's fallback: a streaming agent whose session counters lag.
	for _, root := range w.AgentMgr.Orchestrators() {
		for _, node := range w.AgentMgr.AllNodes() {
			if node.IsActive() && w.AgentMgr.OrchestratorFor(node.ID) == root {
				working := w.busyAgent(w.SessionsByAgent[root.ID], root.ID, ActiveWork{Turns: 1})
				if at := slices.IndexFunc(out, func(agent BusyAgent) bool { return agent.AgentID == working.AgentID && agent.Name == working.Name }); at >= 0 {
					out[at] = working
				} else {
					out = append(out, working)
				}
				break
			}
		}
	}
	return out
}

func (w *Workspace) busyAgent(frontend *Session, agentID string, work ActiveWork) BusyAgent {
	if frontend != nil && frontend.Incognito {
		return BusyAgent{Name: "Incognito agent", Work: work}
	}
	name := ""
	if w.AgentMgr != nil {
		name = AgentDisplayLabel(w.AgentMgr.Node(agentID))
	}
	if SessionIsErrand(frontend) {
		name = "Errand"
	}
	if name == "" {
		name = "Agent"
	}
	return BusyAgent{AgentID: agentID, Name: name, Work: work}
}
