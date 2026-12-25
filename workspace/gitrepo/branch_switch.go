package gitrepo

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/go-git/go-git/v5/plumbing"

	"crude/workspace/fileio"
)

const gitSwitchCleanupTimeout = 30 * time.Second

// BranchSwitch binds a non-forced local checkout to both reviewed refs
// and the lifetime of the selected worktree. A reversal swaps the endpoints.
type BranchSwitch struct {
	SourceID, From, Head, To, Tip string
	FromDetached, ToDetached      bool
	ChangesToken                  string
}

// Reverse returns the preconditions for returning to the original branch.
func (p BranchSwitch) Reverse() BranchSwitch {
	return BranchSwitch{SourceID: p.SourceID, From: p.To, Head: p.Tip, To: p.From, Tip: p.Head, FromDetached: p.ToDetached, ToDetached: p.FromDetached}
}

// SwitchBlockers returns the files whose uncommitted changes a refused switch
// would have overwritten, or nil when it failed for another reason. Git names
// them on indented lines.
func SwitchBlockers(err error) []string {
	if err == nil || !strings.Contains(err.Error(), "would be overwritten by checkout") {
		return nil
	}
	var files []string
	for line := range strings.SplitSeq(err.Error(), "\n") {
		if name, ok := strings.CutPrefix(line, "\t"); ok {
			files = append(files, strings.TrimSpace(name))
		}
	}
	return files
}

func (s *Service) lockBranchSwitch(ctx context.Context) (func(), error) {
	if err := s.lockRemote(ctx, "switch"); err != nil {
		return nil, err
	}
	unlock, err := fileio.LockMutationContext(ctx)
	if err != nil {
		s.unlockRemote()
		return nil, err
	}
	if err := s.lock(ctx); err != nil {
		unlock()
		s.unlockRemote()
		return nil, err
	}
	return func() { s.unlock(); unlock(); s.unlockRemote() }, nil
}

// ReviewSwitchChanges identifies the exact staged, unstaged and untracked
// preimages that a Smart Checkout would stash. A metadata-only review cannot
// authorize moving file contents.
func (s *Service) ReviewSwitchChanges(ctx context.Context, expected []Change) (string, error) {
	if err := s.lock(ctx); err != nil {
		return "", err
	}
	defer s.unlock()
	if len(expected) == 0 {
		return "", ErrReviewStale
	}
	return s.switchChangesToken(ctx, expected)
}

func (s *Service) switchChangesToken(ctx context.Context, expected []Change) (string, error) {
	state, err := s.readReviewState(ctx)
	if err != nil {
		return "", err
	}
	defer state.close()
	status, err := state.worktreeStatus(ctx)
	if err != nil || len(status) == 0 {
		return "", err
	}
	changes := projectGitChanges(state.root, status)
	if expected != nil && !SameChangeList(changes, expected) {
		return "", ErrReviewStale
	}
	paths := make([]string, 0, len(changes))
	for _, change := range changes {
		paths = append(paths, change.Path)
	}
	state.lfsPaths, err = gitLFSPaths(ctx, state.root, paths)
	if err != nil {
		return "", err
	}
	parts := []string{s.sourceID, state.fingerprint}
	for _, change := range changes {
		comparison, err := state.compare(ctx, change)
		if err != nil {
			return "", err
		}
		if comparison.Fingerprint == "" || comparison.IsGitlink() {
			return "", errors.New("stash large files or changed submodule pointers yourself before switching branches")
		}
		parts = append(parts, comparison.Fingerprint)
	}
	return gitReviewDigest(parts...), nil
}

// SwitchReviewed checks the reviewed tips and file preimages. For a dirty
// switch it returns the exact stash to restore once all worktrees settle.
// The stash remains recoverable even if the shell disconnects.
func (s *Service) SwitchReviewed(ctx context.Context, plan BranchSwitch) (string, error) {
	if s == nil || plan.SourceID != s.sourceID || !gitLogHash(plan.Head) || !gitLogHash(plan.Tip) ||
		!validGitRefActionName("refs/heads/", plan.From) || !validGitRefActionName("refs/heads/", plan.To) {
		return "", ErrReviewStale
	}
	unlock, err := s.lockBranchSwitch(ctx)
	if err != nil {
		return "", err
	}
	defer unlock()
	repo, root, err := s.open()
	if err != nil {
		return "", err
	}
	defer closeGitRepository(repo)
	snapshot := Snapshot{}
	snapshot.readOperation(repo)
	if snapshot.Operation != "" {
		return "", errors.New("finish the current Git operation before switching branches")
	}
	status, err := readGitStatus(ctx, root, &snapshot)
	if err != nil {
		return "", err
	}
	raw, err := repo.Reference(plumbing.HEAD, false)
	if err != nil || (raw.Type() == plumbing.HashReference) != plan.FromDetached || snapshot.Branch != plan.From || snapshot.Head != plan.Head || (len(status) != 0) != (plan.ChangesToken != "") {
		return "", ErrReviewStale
	}
	args := []string{"switch", "--no-guess", "--no-overwrite-ignore", "--no-recurse-submodules"}
	if plan.ToDetached {
		if plan.To != "detached@"+shortGitHash(plan.Tip) {
			return "", ErrReviewStale
		}
		args = append(args, "--detach", "--", plan.Tip)
	} else {
		ref, err := repo.Reference(plumbing.NewBranchReferenceName(plan.To), false)
		if err != nil || ref.Type() != plumbing.HashReference || ref.Hash().String() != plan.Tip {
			return "", ErrReviewStale
		}
		args = append(args, "--", plan.To)
	}
	if plan.To == plan.From && plan.ToDetached == plan.FromDetached {
		return "", nil
	}
	var stash string
	if plan.ChangesToken != "" {
		token, err := s.switchChangesToken(ctx, nil)
		if err != nil {
			return "", err
		}
		if token != plan.ChangesToken {
			return "", ErrReviewStale
		}
		label := "Crude Smart Checkout " + rand.Text()
		if _, err := gitStdout(ctx, root, nil, "stash", "push", "--include-untracked", "--message="+label, "--"); err != nil {
			return "", fmt.Errorf("could not save changes. Check Manage stashes: %w", err)
		}
		list, err := readGitStashes(ctx, root)
		if err != nil || len(list) == 0 || !strings.HasSuffix(list[0].Subject, ": "+label) {
			return "", fmt.Errorf("could not verify the stash. Open Manage stashes and find %s", label)
		}
		stash = list[0].Hash
		remaining, err := ReadStatus(ctx, root)
		if err != nil || len(remaining) != 0 {
			return stash, errors.New("the worktree is not clean after stashing. Open Manage stashes to recover the saved changes")
		}
	}
	_, err = gitStdout(ctx, root, nil, args...)
	if err != nil && stash != "" {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), gitSwitchCleanupTimeout)
		defer cancel()
		if restoreErr := s.restoreSwitchChanges(cleanup, plan.Reverse(), stash); restoreErr != nil {
			return "", fmt.Errorf("%w; changes remain in stash %s. Open Manage stashes: %v", err, stash, restoreErr)
		}
		return "", fmt.Errorf("%w; restored changes on %s. Backup stash: %s", err, plan.From, stash)
	}
	return stash, err
}

// RestoreSwitchChanges applies an exact saved stash at the expected clean
// checkout. It never pops it: on a conflict, the original staged and working
// versions remain accessible through Manage stashes.
func (s *Service) RestoreSwitchChanges(ctx context.Context, plan BranchSwitch, stash string) error {
	if !gitLogHash(stash) || s == nil || plan.SourceID != s.sourceID {
		return ErrReviewStale
	}
	unlock, err := s.lockBranchSwitch(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	return s.restoreSwitchChanges(ctx, plan, stash)
}

func (s *Service) restoreSwitchChanges(ctx context.Context, plan BranchSwitch, stash string) error {
	repo, root, err := s.open()
	if err != nil {
		return err
	}
	defer closeGitRepository(repo)
	snapshot := Snapshot{}
	snapshot.readOperation(repo)
	status, err := readGitStatus(ctx, root, &snapshot)
	if err != nil {
		return err
	}
	raw, err := repo.Reference(plumbing.HEAD, false)
	if err != nil || (raw.Type() == plumbing.HashReference) != plan.ToDetached || snapshot.Branch != plan.To || snapshot.Head != plan.Tip || len(status) != 0 || snapshot.Operation != "" {
		return ErrReviewStale
	}
	list, err := readGitStashes(ctx, root)
	if err != nil {
		return err
	}
	for _, entry := range list {
		if entry.Hash == stash {
			_, err := gitStdout(ctx, root, nil, "stash", "apply", "--index", "--", stash)
			return err
		}
	}
	return ErrStashSelectionStale
}
