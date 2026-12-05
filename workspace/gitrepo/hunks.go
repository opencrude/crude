package gitrepo

import (
	"context"
	"errors"
	"os"
	"strings"

	"crude/workspace/localhistory"

	"crude/text/textdiff"
	"crude/text/textencoding"
	"crude/workspace/fileio"

	"github.com/go-git/go-git/v5/plumbing/filemode"
)

// HunkRange is one displayed hunk of a comparison: zero-based, end-exclusive
// line ranges on the Before and After sides. Unchanged context inside the range
// is identical on both sides, so either side's lines can replace the other's.
type HunkRange struct {
	OldStart, OldEnd int
	NewStart, NewEnd int
}

// applyGitHunk returns Before with this hunk's After lines in place.
func applyGitHunk(comparison Comparison, hunk HunkRange) (string, error) {
	old, next, encoding, targetEncoding, err := comparison.TextVersions()
	if err != nil {
		return "", err
	}
	if !comparison.BeforePresent {
		encoding = targetEncoding
	}
	before, after := textdiff.Lines(old), textdiff.Lines(next)
	if err := hunk.validate(len(before), len(after)); err != nil {
		return "", err
	}
	text := strings.Join(before[:hunk.OldStart], "") + strings.Join(after[hunk.NewStart:hunk.NewEnd], "") + strings.Join(before[hunk.OldEnd:], "")
	encoded, err := textencoding.EncodeText([]byte(text), encoding)
	return string(encoded), err
}

// revertGitHunk returns After with this hunk's Before lines restored.
func revertGitHunk(comparison Comparison, hunk HunkRange) (string, error) {
	old, next, sourceEncoding, encoding, err := comparison.TextVersions()
	if err != nil {
		return "", err
	}
	if !comparison.AfterPresent {
		encoding = sourceEncoding
	}
	before, after := textdiff.Lines(old), textdiff.Lines(next)
	if err := hunk.validate(len(before), len(after)); err != nil {
		return "", err
	}
	text := strings.Join(after[:hunk.NewStart], "") + strings.Join(before[hunk.OldStart:hunk.OldEnd], "") + strings.Join(after[hunk.NewEnd:], "")
	encoded, err := textencoding.EncodeText([]byte(text), encoding)
	return string(encoded), err
}

func (hunk HunkRange) validate(beforeN, afterN int) error {
	if hunk.OldStart < 0 || hunk.OldStart > hunk.OldEnd || hunk.OldEnd > beforeN ||
		hunk.NewStart < 0 || hunk.NewStart > hunk.NewEnd || hunk.NewEnd > afterN {
		return errors.New("hunk no longer matches the compared versions; refresh the review")
	}
	return nil
}

func gitHunkCapable(comparison Comparison) error {
	if comparison.Binary || comparison.MetadataOnly {
		return errors.New("binary files are staged as a whole")
	}
	return nil
}

// StageHunk records one hunk of a working-tree comparison in the index; the
// rest of the file keeps its index bytes. Fails closed on any newer change.
func (s *Service) StageHunk(ctx context.Context, comparison Comparison, hunk HunkRange) error {
	if err := gitHunkCapable(comparison); err != nil {
		return err
	}
	return s.mutateReviewed(ctx, comparison, true, func() (string, filemode.FileMode, bool, error) {
		text, err := applyGitHunk(comparison, hunk)
		if err != nil {
			return "", 0, false, err
		}
		if text == string(comparison.After) {
			return string(comparison.After), filemode.FileMode(comparison.AfterMode), comparison.AfterPresent, nil
		}
		mode := filemode.FileMode(comparison.BeforeMode)
		if !comparison.BeforePresent {
			mode = filemode.FileMode(comparison.AfterMode)
		}
		return text, mode, true, nil
	})
}

// UnstageHunk restores one hunk of a staged comparison to its HEAD bytes in
// the index; the working tree is untouched.
func (s *Service) UnstageHunk(ctx context.Context, comparison Comparison, hunk HunkRange) error {
	if err := gitHunkCapable(comparison); err != nil {
		return err
	}
	return s.mutateReviewed(ctx, comparison, false, func() (string, filemode.FileMode, bool, error) {
		text, err := revertGitHunk(comparison, hunk)
		if err != nil {
			return "", 0, false, err
		}
		if text == string(comparison.Before) {
			return string(comparison.Before), filemode.FileMode(comparison.BeforeMode), comparison.BeforePresent, nil
		}
		mode := filemode.FileMode(comparison.AfterMode)
		if !comparison.AfterPresent {
			mode = filemode.FileMode(comparison.BeforeMode)
		}
		return text, mode, true, nil
	})
}

// DiscardHunk reverts a reviewed hunk after recording a safety snapshot.
func (s *Service) DiscardHunk(ctx context.Context, store *localhistory.Store, comparison Comparison, hunk HunkRange) (string, error) {
	if store == nil || s == nil || comparison.Fingerprint == "" {
		return "", errors.New("discard requires the repository and the Local History recovery store")
	}
	if comparison.Area != AreaWorking || comparison.Historical || !comparison.BeforePresent || !comparison.AfterPresent || comparison.OriginalPath != "" || comparison.Binary {
		return "", errors.New("hunk discard supports changed tracked text files only")
	}
	text, err := revertGitHunk(comparison, hunk)
	if err != nil {
		return "", err
	}
	unlock, err := fileio.LockMutationContext(ctx)
	if err != nil {
		return "", err
	}
	defer unlock()
	if err := s.lock(ctx); err != nil {
		return "", err
	}
	defer s.unlock()
	verify := func() error {
		state, err := s.readReviewState(ctx)
		if err != nil {
			return err
		}
		defer state.close()
		current, err := state.compare(ctx, Change{Path: comparison.Path, AbsolutePath: comparison.AbsolutePath, Area: AreaWorking})
		if err != nil {
			return err
		}
		if current.Fingerprint != comparison.Fingerprint || gitComparisonIdentity(current) != gitComparisonIdentity(comparison) {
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
	safety, err := captureGitRecovery(ctx, store, comparison.AbsolutePath, "Before Git hunk discard: "+comparison.Path)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(comparison.AbsolutePath)
	if err != nil {
		return safety.ID, err
	}
	return safety.ID, fileio.WriteAtomicChecked(comparison.AbsolutePath, []byte(text), info.Mode().Perm(), verify)
}
