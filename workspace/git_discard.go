package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"crude/workspace/fileio"
	"crude/workspace/localhistory"

	"github.com/go-git/go-git/v5/plumbing/filemode"
)

type GitDiscardPreview struct {
	Comparison GitComparison
}

// PreviewGitDiscard previews the recovery point for one tracked working-tree change.
func (w *Workspace) PreviewGitDiscard(ctx context.Context, change GitChange) (GitDiscardPreview, error) {
	return w.PreviewGitDiscardFor(ctx, w.Git, change)
}

// PreviewGitDiscardFor previews a change in the selected worktree.
func (w *Workspace) PreviewGitDiscardFor(ctx context.Context, git *GitService, change GitChange) (GitDiscardPreview, error) {
	return PreviewGitDiscardAt(ctx, git, w.LocalHistory, change)
}

func PreviewGitDiscardAt(ctx context.Context, git *GitService, store *localhistory.Store, change GitChange) (GitDiscardPreview, error) {
	if store == nil || git == nil {
		return GitDiscardPreview{}, errors.New("discard requires available repository and Local History recovery")
	}
	if change.Area != GitAreaWorking {
		return GitDiscardPreview{}, errors.New("discard only applies to reviewed tracked working-tree changes; untracked files are never deleted")
	}
	comparison, err := git.Compare(ctx, change)
	if err != nil {
		return GitDiscardPreview{}, err
	}
	if comparison.IsGitlink() {
		return GitDiscardPreview{}, errors.New("open the submodule and check out the commit you want")
	}
	if !comparison.BeforePresent || !comparison.AfterPresent || comparison.OriginalPath != "" || filemode.FileMode(comparison.AfterMode) == filemode.Symlink || filemode.FileMode(comparison.BeforeMode) == filemode.Symlink {
		return GitDiscardPreview{}, errors.New("discard supports tracked regular files; deleted, renamed and symbolic files require an explicit Local History restore")
	}
	return GitDiscardPreview{Comparison: comparison}, nil
}

// DiscardGitReviewed discards a reviewed change and returns its safety snapshot id.
func (w *Workspace) DiscardGitReviewed(ctx context.Context, preview GitDiscardPreview) (string, error) {
	return w.DiscardGitReviewedFor(ctx, w.Git, preview)
}

// DiscardGitReviewedFor applies a reviewed discard in the selected worktree.
func (w *Workspace) DiscardGitReviewedFor(ctx context.Context, git *GitService, preview GitDiscardPreview) (string, error) {
	return DiscardGitReviewedAt(ctx, git, w.LocalHistory, w.LiveDocuments, preview)
}

func DiscardGitReviewedAt(ctx context.Context, git *GitService, store *localhistory.Store, documents *DocumentService, preview GitDiscardPreview) (string, error) {
	if store == nil || git == nil || preview.Comparison.Fingerprint == "" {
		return "", errors.New("discard preview or mandatory recovery store is unavailable")
	}
	var safetyID string
	run := func() error {
		var err error
		safetyID, err = discardGitReviewedDisk(ctx, git, store, preview)
		return err
	}
	if documents != nil {
		err := documents.WithHistoryMutation(ctx, []string{preview.Comparison.AbsolutePath}, run)
		return safetyID, err
	}
	err := run()
	return safetyID, err
}

func discardGitReviewedDisk(ctx context.Context, service *GitService, store *localhistory.Store, preview GitDiscardPreview) (string, error) {
	unlock, err := fileio.LockMutationContext(ctx)
	if err != nil {
		return "", err
	}
	defer unlock()
	if err := service.lock(ctx); err != nil {
		return "", err
	}
	defer service.unlock()
	comparison := preview.Comparison
	verify := func() error {
		if comparison.RepositoryRoot != service.root {
			return errors.New("discard preview belongs to another repository")
		}
		path, err := integrationPath(service.root, filepath.ToSlash(comparison.Path))
		if err != nil || path != comparison.AbsolutePath {
			return errors.New("discard target path changed or contains a symlink")
		}
		state, err := service.readReviewState(ctx)
		if err != nil {
			return err
		}
		defer state.close()
		current, err := state.compare(ctx, GitChange{Path: comparison.Path, AbsolutePath: comparison.AbsolutePath, Area: GitAreaWorking})
		if err != nil {
			return err
		}
		if comparison.Area != GitAreaWorking || comparison.Historical || current.Fingerprint != comparison.Fingerprint || gitComparisonIdentity(current) != gitComparisonIdentity(comparison) || !current.BeforePresent || !current.AfterPresent || current.OriginalPath != "" {
			return ErrGitReviewStale
		}
		info, err := os.Lstat(comparison.AbsolutePath)
		if err != nil || !info.Mode().IsRegular() {
			return errors.New("discard target is no longer a regular file")
		}
		return nil
	}
	if err := verify(); err != nil {
		return "", err
	}
	safety, err := captureGitRecovery(ctx, store, comparison.AbsolutePath, "Before Git discard: "+comparison.Path)
	if err != nil {
		return "", err
	}
	mode := os.FileMode(0644)
	if filemode.FileMode(comparison.BeforeMode) == filemode.Executable {
		mode = 0755
	}
	if err := fileio.WriteAtomicChecked(comparison.AbsolutePath, comparison.Before, mode, verify); err != nil {
		return safety.ID, err
	}
	return safety.ID, nil
}

func captureGitRecovery(ctx context.Context, store *localhistory.Store, absolutePath, label string) (localhistory.Manifest, error) {
	rel, err := filepath.Rel(store.WorkspaceRoot(), absolutePath)
	if err != nil {
		return localhistory.Manifest{}, err
	}
	path := filepath.ToSlash(rel)
	if _, err := integrationPath(store.WorkspaceRoot(), path); err != nil {
		return localhistory.Manifest{}, err
	}
	safety, err := store.Snapshot(ctx, localhistory.SnapshotOptions{Kind: "safety", Label: label, IncludePaths: []string{path}, DisableGitIgnore: true, MaxFileSize: gitComparisonLimit})
	if err != nil {
		return localhistory.Manifest{}, err
	}
	if entry, exists := safety.Entries[path]; !exists || entry.Type != localhistory.EntryFile {
		return localhistory.Manifest{}, errors.New("mandatory recovery did not capture the reviewed file")
	}
	return safety, nil
}
