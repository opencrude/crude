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
		out.Agents.Value = w.AgentMgr.CancellableCount()
	}
	out.Terminals.Value, out.Terminals.Observed = w.TermMgr.TryAliveCount()
	out.Unsaved.Value, out.Unsaved.Observed = w.LiveDocuments.TryUnsavedCount()
	return out
}
