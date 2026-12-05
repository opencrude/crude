package workspace

import (
	"context"
	"errors"
	"path/filepath"

	"crude/workspace/gitrepo"
)

// PreviewGitDiscard previews the recovery point for a tracked change.
func (w *Workspace) PreviewGitDiscard(ctx context.Context, change gitrepo.Change) (gitrepo.DiscardPreview, error) {
	return w.PreviewGitDiscardFor(ctx, w.Git, change)
}

// PreviewGitDiscardFor previews a change in the selected worktree.
func (w *Workspace) PreviewGitDiscardFor(ctx context.Context, service *gitrepo.Service, change gitrepo.Change) (gitrepo.DiscardPreview, error) {
	return gitrepo.PreviewDiscard(ctx, service, w.LocalHistory, change)
}

// DiscardGitReviewed discards the reviewed change and returns its safety snapshot.
func (w *Workspace) DiscardGitReviewed(ctx context.Context, preview gitrepo.DiscardPreview) (string, error) {
	return w.DiscardGitReviewedFor(ctx, w.Git, preview)
}

// DiscardGitReviewedFor discards a reviewed change in the selected worktree.
func (w *Workspace) DiscardGitReviewedFor(ctx context.Context, service *gitrepo.Service, preview gitrepo.DiscardPreview) (string, error) {
	return gitrepo.DiscardReviewed(ctx, service, w.LocalHistory, w.LiveDocuments.HistoryMutationGuard(), preview)
}

// DiscardGitHunk reverts one hunk and returns its safety snapshot.
func (w *Workspace) DiscardGitHunk(ctx context.Context, comparison gitrepo.Comparison, hunk gitrepo.HunkRange) (string, error) {
	return w.DiscardGitHunkFor(ctx, w.Git, comparison, hunk)
}

// DiscardGitHunkFor reverts a reviewed hunk in the selected worktree.
func (w *Workspace) DiscardGitHunkFor(ctx context.Context, service *gitrepo.Service, comparison gitrepo.Comparison, hunk gitrepo.HunkRange) (string, error) {
	return service.DiscardHunk(ctx, w.LocalHistory, comparison, hunk)
}

// ResolveGitConflict writes the reviewed resolution and returns its safety snapshot.
func (w *Workspace) ResolveGitConflict(ctx context.Context, path, fingerprint string, choices []gitrepo.ConflictChoice) (string, error) {
	return w.ResolveGitConflictFor(ctx, w.Git, path, fingerprint, choices)
}

// ResolveGitConflictFor resolves a conflict in the selected worktree.
func (w *Workspace) ResolveGitConflictFor(ctx context.Context, service *gitrepo.Service, path, fingerprint string, choices []gitrepo.ConflictChoice) (string, error) {
	return service.ResolveConflict(ctx, w.LocalHistory, path, fingerprint, choices)
}

// CreateGitRepository initializes or clones a repository within this workspace.
func (w *Workspace) CreateGitRepository(ctx context.Context, in gitrepo.Setup) (string, error) {
	return w.gitWorktreeScope().CreateRepository(ctx, in)
}

// ReviewGitWorktreeAction checks a linked checkout without changing it.
func (w *Workspace) ReviewGitWorktreeAction(ctx context.Context, service *gitrepo.Service, selection gitrepo.WorktreeSelection) (gitrepo.WorktreeReview, error) {
	return w.gitWorktreeScope().Review(ctx, service, selection)
}

// ApplyGitWorktreeAction applies the exact reviewed linked checkout change.
func (w *Workspace) ApplyGitWorktreeAction(ctx context.Context, service *gitrepo.Service, selection gitrepo.WorktreeSelection, token string) error {
	return w.gitWorktreeScope().Apply(ctx, service, selection, token)
}

func (w *Workspace) gitWorktreeScope() gitrepo.WorktreeScope {
	scope := gitrepo.WorktreeScope{Root: w.RootPath, ManagedDirectory: w.WorkspaceDir}
	if w.LiveDocuments != nil {
		scope.WithClosedFolders = w.LiveDocuments.withClosedFolders
	}
	return scope
}

func (s *DocumentService) withClosedFolders(ctx context.Context, run func(check func(...string) error) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.closed || s.stateErr != nil {
		return errors.New("the editor state is unavailable. Reopen the workspace and try again")
	}
	return run(func(paths ...string) error {
		for _, d := range s.docs {
			path := d.snapshot.Path
			if path == "" || len(d.owners) == 0 && !d.snapshot.Dirty && !d.snapshot.Conflict && d.diskIntent == nil && d.relocation == nil {
				continue
			}
			for _, folder := range paths {
				if folder == "" {
					continue
				}
				if rel, err := filepath.Rel(folder, path); err == nil && filepath.IsLocal(rel) {
					return errors.New("save or resolve changes, then close open files in these folders")
				}
			}
		}
		return nil
	})
}
