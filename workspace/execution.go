package workspace

import (
	"errors"
	"path/filepath"

	"crude/agent/session"
	"crude/agent/worktree"
	"crude/workspace/livedoc"
)

// The managed execution service satisfies the session contract for isolated
// checkouts.
var _ session.ExecutionService = (*livedoc.ExecutionService)(nil)

func (w *Workspace) ensureExecutions() error {
	if w.Executions != nil {
		return nil
	}
	service, err := worktree.Open(w.RootPath, filepath.Join(w.WorkspaceDir, "executions"), worktree.Options{})
	if w.entry.DeferProjectScan() && errors.Is(err, worktree.ErrOverlappingStore) {
		// A home or volume can contain its own profile. Ordinary editing and
		// sessions need no isolated checkout. Never create one inside its source.
		return nil
	}
	if err != nil {
		return err
	}
	w.Executions = livedoc.NewExecutionService(service, w.LiveDocuments, w.LocalHistory)
	return nil
}
