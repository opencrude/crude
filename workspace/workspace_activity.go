package workspace

import (
	"cmp"
	"path/filepath"
	"slices"

	"crude/workspace/projectstore"
	"crude/workspace/terminalruntime"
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

// RecentResources resolves the three badges only when requested. Like
// RecentActivity it runs on the workspace owner and never opens a file.
func (w *Workspace) RecentResources() projectstore.Resources {
	var out projectstore.Resources
	_, docs := w.LiveDocuments.VisitUnsaved(func(id, path, name string) {
		if path != "" {
			name = filepath.Base(path)
		}
		out.Documents = append(out.Documents, projectstore.Resource{ID: id, Name: name, Path: path})
	})
	_, terms := w.TermMgr.VisitAlive(func(info terminalruntime.Info) {
		out.Terminals = append(out.Terminals, projectstore.Resource{ID: info.ID, Name: info.DisplayName(), Path: info.CWD})
	})
	out.DocumentsBusy, out.TerminalsBusy = !docs, !terms
	order := func(x, y projectstore.Resource) int {
		return cmp.Or(cmp.Compare(x.Name, y.Name), cmp.Compare(x.Path, y.Path), cmp.Compare(x.ID, y.ID))
	}
	slices.SortFunc(out.Documents, order)
	slices.SortFunc(out.Terminals, order)
	if w.AgentMgr != nil {
		for _, node := range w.AgentMgr.AllNodes() {
			if !node.State.HasCancellableWork() {
				continue
			}
			name := AgentDisplayLabel(node)
			root := w.AgentMgr.OrchestratorFor(node.ID)
			if session := w.SessionsByAgent[root.ID]; session != nil && session.Incognito {
				// Do not advertise a private session's name or identity.
				out.Agents = append(out.Agents, projectstore.Resource{Name: "Incognito agent"})
				continue
			}
			if root == node && SessionIsErrand(w.SessionsByAgent[root.ID]) {
				name = "Errand"
			}
			out.Agents = append(out.Agents, projectstore.Resource{ID: node.ID, Name: cmp.Or(name, "Agent")})
		}
	}
	return out
}
