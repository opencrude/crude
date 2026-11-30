package workspace

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"crude/types/insight"
)

// workingTreeReadTimeout bounds one compaction-time read, including the wait
// for the repository lane, so a checkpoint is not held by a long Git task.
const workingTreeReadTimeout = 3 * time.Second

// workingTreeBrief is the uncommitted state of the checkout an agent works
// in, for its checkpoint. It covers edits by every tool, shell command and
// editor. The workspace's own checkout reads through this service and its
// repository lane; an isolated run reads its own checkout, never this one.
// Paths are relative to workDir when inside it. A directory that is not in a
// repository has no evidence, and a failed read (no Git program, a busy or
// broken repository) is reported as unavailable, never as a clean tree.
func (s *GitService) workingTreeBrief(ctx context.Context, workDir string) *insight.WorkingTreeEvidence {
	if s == nil || workDir == "" {
		return nil
	}
	workDir = filepath.Clean(workDir)
	service := s
	if workDir != filepath.Clean(s.root) {
		service = NewGitService(workDir)
	}
	ctx, cancel := context.WithTimeout(ctx, workingTreeReadTimeout)
	defer cancel()
	snapshot, err := service.Snapshot(ctx)
	if err != nil {
		return &insight.WorkingTreeEvidence{}
	}
	if snapshot.RepositoryRoot == "" {
		return nil
	}
	brief := &insight.WorkingTreeEvidence{Available: true, Branch: snapshot.Branch, Changes: make([]insight.WorkingTreeChange, 0, len(snapshot.Changes))}
	for _, change := range snapshot.Changes {
		state := strings.ToLower(change.Description)
		switch change.Area {
		case GitAreaStaged:
			state = "staged " + state
		case GitAreaConflict:
			state = "conflict"
		case GitAreaUntracked:
			state = "untracked"
		}
		path := filepath.ToSlash(change.AbsolutePath)
		if rel, err := filepath.Rel(workDir, change.AbsolutePath); err == nil && filepath.IsLocal(rel) {
			path = filepath.ToSlash(rel)
		}
		brief.Changes = append(brief.Changes, insight.WorkingTreeChange{Path: path, State: state})
	}
	return brief
}
