package gitrepo

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"crude/workspace/fileio"
)

// ChangesLimit bounds how many files one batched comparison prepares. A
// larger change set still lists every path; only the first files get text.
const ChangesLimit = 400

// ChangeComparison pairs one requested change with its comparison or the
// reason that file has none (an unresolved conflict, an unreadable path). One
// failing file never hides the rest of the change set.
type ChangeComparison struct {
	Change     Change
	Comparison Comparison
	Err        error
}

// CompareChanges reads repository state once and compares every requested
// change against it, so a multi-file review is one consistent snapshot rather
// than N independently timed reads.
func (s *Service) CompareChanges(ctx context.Context, changes []Change) ([]ChangeComparison, error) {
	if s == nil {
		return nil, errors.New("git service is unavailable")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := s.lock(ctx); err != nil {
		return nil, err
	}
	defer s.unlock()
	state, err := s.readReviewState(ctx)
	if err != nil {
		return nil, err
	}
	defer state.close()
	paths := make([]string, 0, min(len(changes), ChangesLimit))
	for _, change := range changes[:min(len(changes), ChangesLimit)] {
		rel, err := gitReviewPath(state.root, change.Path, change.AbsolutePath)
		if err != nil {
			// Invalid operands are reported on their own rows below. Never
			// send them to Git or hide the other files in this review.
			continue
		}
		paths = append(paths, rel)
	}
	state.lfsPaths, err = gitLFSPaths(ctx, state.root, paths)
	if err != nil {
		return nil, err
	}
	out := make([]ChangeComparison, 0, len(changes))
	var total int64
	for index, change := range changes {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		item := ChangeComparison{Change: change}
		if index >= ChangesLimit {
			item.Err = errors.New("review file limit reached; content not loaded")
		} else if total >= gitComparisonLimit {
			item.Err = errors.New("review size limit reached; content not loaded")
		} else {
			item.Comparison, item.Err = state.compare(ctx, change)
			size := int64(len(item.Comparison.Before) + len(item.Comparison.After))
			if total+size > gitComparisonLimit {
				item.Comparison = Comparison{}
				item.Err = errors.New("review size limit reached; content not loaded")
			} else {
				total += size
			}
		}
		out = append(out, item)
	}
	return out, ctx.Err()
}

// StagedPaths is the exact set of repository paths a commit would record,
// sorted. It is what the Git panel displays and what CommitStaged verifies.
func (s Snapshot) StagedPaths() []string {
	var paths []string
	for _, change := range s.Changes {
		if change.Area == AreaStaged {
			paths = append(paths, change.Path)
		}
	}
	slices.Sort(paths)
	return slices.Compact(paths)
}

// CommitStaged commits the index with Git itself, so hooks, signing and
// commit templates behave exactly as they do in a terminal. It fails closed
// with ErrReviewStale when the staged path set differs from expected, the
// set the user was shown; nothing is committed in that case.
func (s *Service) CommitStaged(ctx context.Context, expected []string, message string) error {
	return s.commitStaged(ctx, expected, message, "", CommitOptions{SignOff: s.Preferences().SignOff})
}

// CommitReviewed records only the previously reviewed Git index and HEAD.
func (s *Service) CommitReviewed(ctx context.Context, expected []string, message, fingerprint string, options CommitOptions) error {
	if fingerprint == "" {
		return ErrReviewStale
	}
	return s.commitStaged(ctx, expected, message, fingerprint, options)
}

func (s *Service) commitStaged(ctx context.Context, expected []string, message, fingerprint string, options CommitOptions) error {
	if s == nil {
		return errors.New("git service is unavailable")
	}
	message = strings.TrimSpace(message)
	if message == "" {
		return errors.New("commit message is empty")
	}
	if len(expected) == 0 {
		return errors.New("nothing is staged; stage changes before committing")
	}
	unlock, err := fileio.LockMutationContext(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	if err := s.lock(ctx); err != nil {
		return err
	}
	defer s.unlock()
	if fingerprint != "" {
		state, err := s.readReviewState(ctx)
		if err != nil {
			return err
		}
		state.close()
		if state.fingerprint != fingerprint {
			return ErrReviewStale
		}
	}
	repo, root, err := s.open()
	if err != nil {
		return err
	}
	closeGitRepository(repo)
	status, err := ReadStatus(ctx, root)
	if err != nil {
		return err
	}
	// The same projection the panel showed, so the two cannot disagree.
	actual := Snapshot{Changes: projectGitChanges(root, status)}.StagedPaths()
	want := slices.Clone(expected)
	slices.Sort(want)
	// The panel lists a moved file twice before Git stages it: the old name as
	// deleted and the new name as untracked. Afterwards it is one renamed file.
	for _, old := range renameSources(status, want) {
		if !slices.Contains(actual, old) {
			want = slices.DeleteFunc(want, func(path string) bool { return path == old })
		}
	}
	if !slices.Equal(actual, slices.Compact(want)) {
		return fmt.Errorf("%w (staged %d files, expected %d)", ErrReviewStale, len(actual), len(want))
	}
	args, err := options.arguments(message)
	if err != nil {
		return err
	}
	return s.run(ctx, args...)
}
