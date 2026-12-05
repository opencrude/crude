package workspace

import (
	"crude/workspace/projectstore"
)

// RecentActivity samples the retained authorities. Call on the workspace owner
// to serialize access to the agent inventory and service lifetimes. Neither a
// database, process inspection nor a new service is needed for this read.
func (w *Workspace) RecentActivity() projectstore.Activity {
	var out projectstore.Activity
	if w.AgentMgr != nil {
		out.Agents.Observed = true
		for _, node := range w.AgentMgr.byID {
			// Live turns include provider and tool waits and prompts. A parked
			// recovery or a dormant schedule is not a running agent.
			if node.State.HasCancellableWork() {
				out.Agents.Value++
			}
		}
	}
	out.Terminals.Value, out.Terminals.Observed = w.TermMgr.TryAliveCount()
	out.Unsaved = recentUnsavedDocuments(w.LiveDocuments)
	return out
}

func recentUnsavedDocuments(s *DocumentService) projectstore.ActivityCount {
	if s == nil || !s.mu.TryLock() {
		return projectstore.ActivityCount{} // save or recovery can hold this lock across I/O
	}
	defer s.mu.Unlock()
	if s.closed || s.stateErr != nil {
		return projectstore.ActivityCount{}
	}
	out := projectstore.ActivityCount{Observed: true}
	for _, doc := range s.docs {
		if doc.snapshot.Dirty {
			out.Value++
		}
	}
	return out
}
