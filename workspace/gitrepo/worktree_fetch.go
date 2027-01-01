package gitrepo

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/go-git/go-git/v5/plumbing"
)

// WorktreeUpstream is one distinct remote branch, with its configured local
// remote-tracking ref. Ref and Tracking are fully qualified.
type WorktreeUpstream struct{ Remote, Ref, Tracking string }

// WorktreeFetchPage bounds a background round; Next is zero at the end.
type WorktreeFetchPage struct {
	Targets []WorktreeUpstream
	Next    int
}

// ErrWorktreeFetch describes an invalid page or an ambiguous tracking ref.
var ErrWorktreeFetch = errors.New("invalid worktree fetch selection")

// WorktreeFetchTargets includes the current checkout and all non-prunable
// attached linked worktrees. It never needs a process per linked checkout.
func (s *Service) WorktreeFetchTargets(ctx context.Context, offset, limit int) (WorktreeFetchPage, error) {
	var p WorktreeFetchPage
	if offset < 0 || limit < 1 || limit > 64 {
		return p, ErrWorktreeFetch
	}
	root, err := s.gitNativeRoot(ctx)
	if err != nil {
		return p, err
	}
	trees, err := listGitWorktrees(ctx, root)
	if err != nil {
		return p, err
	}
	active := map[string]bool{}
	for _, w := range trees {
		if !w.Bare && !w.Detached && !w.Prunable && w.Branch != "" {
			active["refs/heads/"+w.Branch] = true
		}
	}
	out, err := gitNative(ctx, root, nil, nil, "for-each-ref", "--format=%(refname)%00%(upstream:remotename)%00%(upstream:remoteref)%00%(upstream)", "refs/heads/")
	if err != nil {
		return p, err
	}
	unique := map[[2]string]WorktreeUpstream{}
	owners := map[string][2]string{}
	for line := range strings.SplitSeq(string(out), "\n") {
		f := strings.Split(line, "\x00")
		if !active[f[0]] {
			continue
		}
		if len(f) != 4 {
			return p, ErrWorktreeFetch
		}
		item := WorktreeUpstream{f[1], f[2], f[3]}
		if item.Remote == "" || item.Remote == "." || !validGitRemoteName(item.Remote) || !strings.HasPrefix(item.Ref, "refs/heads/") || !strings.HasPrefix(item.Tracking, "refs/remotes/"+item.Remote+"/") || plumbing.ReferenceName(item.Ref).Validate() != nil || plumbing.ReferenceName(item.Tracking).Validate() != nil || strings.HasSuffix(item.Tracking, "/HEAD") {
			continue
		}
		key := [2]string{item.Remote, item.Ref}
		// Do not guess which remote branch owns an ambiguous tracking ref.
		if other, ok := owners[item.Tracking]; ok && other != key {
			delete(unique, other)
			owners[item.Tracking] = [2]string{}
			continue
		}
		if _, ok := unique[key]; ok {
			continue
		}
		owners[item.Tracking] = key
		unique[key] = item
	}
	targets := make([]WorktreeUpstream, 0, len(unique))
	for _, item := range unique {
		targets = append(targets, item)
	}
	slices.SortFunc(targets, func(a, b WorktreeUpstream) int {
		if a.Remote != b.Remote {
			return strings.Compare(a.Remote, b.Remote)
		}
		return strings.Compare(a.Ref, b.Ref)
	})
	if offset >= len(targets) {
		return p, nil
	}
	end := min(offset+limit, len(targets))
	p.Targets = slices.Clone(targets[offset:end])
	if end < len(targets) {
		p.Next = end
	}
	return p, nil
}

// autoFetchRound retains the primary remote's configured refspecs and pruning.
// Fetch only the tracked branches of other remotes used by linked worktrees.
func (s *Service) autoFetchRound(ctx context.Context, offset *int) error {
	if s.autoFetchPaused.Load() {
		return nil
	}
	select {
	case s.remote <- struct{}{}:
	default:
		return nil
	}
	defer s.unlockRemote()
	ctx, cancel := context.WithTimeout(ctx, gitAutoFetchTimeout)
	defer cancel()
	primary, _ := s.upstreamRemote()
	var primaryErr error
	if primary != "" {
		_, primaryErr = s.execRemote(ctx, gitAutoFetchEnv, "fetch", "--prune", primary)
		if errors.Is(primaryErr, ErrAuthentication) {
			s.autoFetchPaused.Store(true)
			return primaryErr
		}
	}
	return errors.Join(primaryErr, s.fetchWorktreePage(ctx, offset, primary))
}

func (s *Service) fetchWorktreePage(ctx context.Context, offset *int, alreadyFetched string) error {
	page, err := s.WorktreeFetchTargets(ctx, *offset, 32)
	if err != nil {
		return err
	}
	*offset = page.Next
	var errs []error
	for i := 0; i < len(page.Targets); {
		remote := page.Targets[i].Remote
		args := []string{"fetch", "--no-tags", "--no-recurse-submodules", "--no-write-fetch-head", "--refmap=", "--", remote}
		for i < len(page.Targets) && page.Targets[i].Remote == remote {
			v := page.Targets[i]
			args = append(args, "+"+v.Ref+":"+v.Tracking)
			i++
		}
		if remote == alreadyFetched {
			continue
		}
		root, err := s.selectedGitRemoteRoot(ctx, remote)
		if err == nil {
			_, err = execRemoteAtRoot(ctx, root, gitAutoFetchEnv, args...)
		}
		if err != nil {
			errs = append(errs, err)
			if errors.Is(err, ErrAuthentication) {
				s.autoFetchPaused.Store(true)
				break
			}
			if ctx.Err() != nil {
				break
			}
		}
	}
	return errors.Join(errs...)
}
