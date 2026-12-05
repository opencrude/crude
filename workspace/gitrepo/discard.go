package gitrepo

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"crude/workspace/fileio"
	"crude/workspace/localhistory"

	"github.com/go-git/go-git/v5/plumbing/filemode"
)

// DiscardPreview binds a discard to one reviewed working-tree comparison.
type DiscardPreview struct {
	Comparison Comparison
}

// PreviewDiscard captures a reviewed working-tree comparison for discard.
func PreviewDiscard(ctx context.Context, service *Service, store *localhistory.Store, change Change) (DiscardPreview, error) {
	if store == nil || service == nil {
		return DiscardPreview{}, errors.New("discard requires available repository and Local History recovery")
	}
	if change.Area != AreaWorking {
		return DiscardPreview{}, errors.New("discard only applies to reviewed tracked working-tree changes; untracked files are never deleted")
	}
	comparison, err := service.Compare(ctx, change)
	if err != nil {
		return DiscardPreview{}, err
	}
	if comparison.IsGitlink() {
		return DiscardPreview{}, errors.New("open the submodule and check out the commit you want")
	}
	if !comparison.BeforePresent || !comparison.AfterPresent || comparison.OriginalPath != "" || filemode.FileMode(comparison.AfterMode) == filemode.Symlink || filemode.FileMode(comparison.BeforeMode) == filemode.Symlink {
		return DiscardPreview{}, errors.New("discard supports tracked regular files; deleted, renamed and symbolic files require an explicit Local History restore")
	}
	return DiscardPreview{Comparison: comparison}, nil
}

// DiscardReviewed records a safety snapshot and discards the exact reviewed bytes.
func DiscardReviewed(ctx context.Context, service *Service, store *localhistory.Store, guard FileMutation, preview DiscardPreview) (string, error) {
	if store == nil || service == nil || preview.Comparison.Fingerprint == "" {
		return "", errors.New("discard preview or mandatory recovery store is unavailable")
	}
	var safetyID string
	run := func() error {
		var err error
		safetyID, err = discardGitReviewedDisk(ctx, service, store, preview)
		return err
	}
	if guard != nil {
		err := guard(ctx, []string{preview.Comparison.AbsolutePath}, run)
		return safetyID, err
	}
	err := run()
	return safetyID, err
}

func discardGitReviewedDisk(ctx context.Context, service *Service, store *localhistory.Store, preview DiscardPreview) (string, error) {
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
		path, err := fileio.ReviewedPath(service.root, filepath.ToSlash(comparison.Path))
		if err != nil || path != comparison.AbsolutePath {
			return errors.New("discard target path changed or contains a symlink")
		}
		state, err := service.readReviewState(ctx)
		if err != nil {
			return err
		}
		defer state.close()
		current, err := state.compare(ctx, Change{Path: comparison.Path, AbsolutePath: comparison.AbsolutePath, Area: AreaWorking})
		if err != nil {
			return err
		}
		if comparison.Area != AreaWorking || comparison.Historical || current.Fingerprint != comparison.Fingerprint || gitComparisonIdentity(current) != gitComparisonIdentity(comparison) || !current.BeforePresent || !current.AfterPresent || current.OriginalPath != "" {
			return ErrReviewStale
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
	if _, err := fileio.ReviewedPath(store.WorkspaceRoot(), path); err != nil {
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
