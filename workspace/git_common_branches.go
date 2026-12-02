package workspace

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"crude/workspace/fileio"
	"github.com/go-git/go-git/v5/plumbing"
)

// CommonLocalBranches returns the intersection of real local branch names.
// It opens refs, including packed refs in linked worktrees, but never reads
// an index, commit history, working files or a remote to populate the menu.
func (s *GitService) CommonLocalBranches(ctx context.Context, roots []string) ([]string, error) {
	if len(roots) == 0 {
		return nil, nil
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type result struct {
		names map[string]bool
		err   error
	}
	seed, err := s.localBranchNames(ctx, roots[0])
	if err != nil {
		return nil, err
	}
	inside, err := filepath.EvalSymlinks(s.root)
	if err != nil {
		return nil, err
	}
	var wg sync.WaitGroup
	n := min(4, len(roots)-1)
	sets := make([]result, n)
	for worker := range n {
		wg.Go(func() {
			remaining := maps.Clone(seed)
			sets[worker].names = remaining
			for i := 1 + worker; i < len(roots) && ctx.Err() == nil; i += n {
				if len(remaining) > 0 && len(remaining) <= 4 && gitProvesLocalBranches(ctx, inside, roots[i], remaining) {
					continue
				}
				names, err := s.localBranchNames(ctx, roots[i])
				if err != nil {
					sets[worker].err = err
					cancel()
					return
				}
				maps.DeleteFunc(remaining, func(name string, _ bool) bool { return !names[name] })
			}
		})
	}
	wg.Wait()
	for _, r := range sets {
		if r.err != nil && !errors.Is(r.err, context.Canceled) {
			return nil, r.err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	common := seed
	for _, r := range sets {
		maps.DeleteFunc(common, func(name string, _ bool) bool { return !r.names[name] })
	}
	names := make([]string, 0, len(common))
	for name := range common {
		names = append(names, name)
	}
	slices.Sort(names)
	return names, nil
}

// A few loose branch tips prove all candidates without opening the object
// store. A missing, symbolic or packed ref needs the normal repository reader.
func gitProvesLocalBranches(ctx context.Context, workspaceRoot, root string, names map[string]bool) bool {
	if !gitPathContains(workspaceRoot, root) {
		return false
	}
	real, err := filepath.EvalSymlinks(root)
	if err != nil || !gitSamePath(real, root) {
		return false
	}
	_, dir, ok := readGitWorktreeBranch(root)
	if !ok {
		return false
	}
	for _, name := range []string{"commondir", "reftable"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			return false
		}
	}
	for name := range names {
		ref := plumbing.NewBranchReferenceName(name)
		if ref.Validate() != nil {
			return false
		}
		data, err := fileio.ReadRegularNoFollow(ctx, filepath.Join(dir, filepath.FromSlash(string(ref))), 66)
		if err != nil || !gitLogHash(strings.TrimSpace(string(data))) {
			return false
		}
	}
	return true
}

func (s *GitService) localBranchNames(ctx context.Context, root string) (map[string]bool, error) {
	service, err := s.Repository(root)
	if err != nil {
		return nil, err
	}
	if err := service.lock(ctx); err != nil {
		return nil, err
	}
	defer service.unlock()
	repo, _, err := service.open()
	if err != nil {
		return nil, err
	}
	defer closeGitRepository(repo)
	refs, err := repo.Branches()
	if err != nil {
		return nil, err
	}
	defer refs.Close()
	names := make(map[string]bool)
	err = refs.ForEach(func(ref *plumbing.Reference) error {
		if ref.Type() == plumbing.HashReference {
			names[ref.Name().Short()] = true
		}
		return ctx.Err()
	})
	return names, err
}
