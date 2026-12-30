package gitrepo

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/go-git/go-git/v5/plumbing"
)

// BranchDeletion is a local branch as it was when the person saw what its
// deletion takes away. It also restores the branch afterwards.
type BranchDeletion struct {
	Name     string `json:"name"`
	Tip      string `json:"tip"`
	Upstream string `json:"upstream,omitempty"` // refs/remotes/… that it follows
	// Lost has the newest commits that no other branch or tag has, and
	// LostCount how many there are.
	Lost      []LogEntry `json:"lost,omitempty"`
	LostCount int        `json:"lost_count,omitempty"`
}

// ErrBranchDeletionStale means that the branch moved after its review.
var ErrBranchDeletionStale = errors.New("the branch changed. Open its menu and try again")

// branchDeletionCommits is how many lost commits a review lists.
const branchDeletionCommits = 8

// PreviewBranchDelete reads what goes when a local branch goes.
func (s *Service) PreviewBranchDelete(ctx context.Context, name string) (BranchDeletion, error) {
	if err := s.lock(ctx); err != nil {
		return BranchDeletion{}, err
	}
	defer s.unlock()
	root, err := s.repositoryRoot()
	if err != nil {
		return BranchDeletion{}, err
	}
	return previewBranchDelete(ctx, root, name)
}

func previewBranchDelete(ctx context.Context, root, name string) (BranchDeletion, error) {
	if !validGitRefActionName("refs/heads/", name) {
		return BranchDeletion{}, errors.New("the branch is not valid. Select a local branch")
	}
	ref := "refs/heads/" + name
	out, err := gitStdout(ctx, root, nil, "for-each-ref", "--format=%(refname)%00%(objectname)%00%(upstream)%00%(HEAD)", ref)
	if err != nil {
		return BranchDeletion{}, err
	}
	fields := strings.Split(strings.TrimSuffix(string(out), "\n"), "\x00")
	if len(fields) != 4 || fields[0] != ref || !gitLogHash(fields[1]) {
		return BranchDeletion{}, errors.New("there is no such local branch. Refresh Git and try again")
	}
	if fields[3] == "*" {
		return BranchDeletion{}, errors.New("this is the current branch. Switch to another branch first")
	}
	v := BranchDeletion{Name: name, Tip: fields[1], Upstream: fields[2]}
	others := []string{v.Tip, "--not", "--exclude=" + name, "--branches", "--remotes", "--tags", "--"}
	count, err := gitStdout(ctx, root, nil, append([]string{"rev-list", "--count"}, others...)...)
	if err != nil {
		return BranchDeletion{}, err
	}
	if strings.TrimSpace(string(count)) == "0" {
		return v, nil
	}
	entries, _, err := gitLogRead(ctx, root, branchDeletionCommits, others...)
	if err != nil {
		return BranchDeletion{}, err
	}
	v.Lost = entries
	v.LostCount, err = strconv.Atoi(strings.TrimSpace(string(count)))
	return v, err
}

// DeleteBranch removes the reviewed branch, also when nothing else has its
// commits: the person saw them, and RestoreBranch brings them back.
func (s *Service) DeleteBranch(ctx context.Context, reviewed BranchDeletion) error {
	if err := s.lockRemote(ctx, "branch"); err != nil {
		return err
	}
	defer s.unlockRemote()
	if err := s.lock(ctx); err != nil {
		return err
	}
	defer s.unlock()
	root, err := s.repositoryRoot()
	if err != nil {
		return err
	}
	now, err := previewBranchDelete(ctx, root, reviewed.Name)
	if err != nil {
		return err
	}
	if now.Tip != reviewed.Tip || now.LostCount != reviewed.LostCount {
		return ErrBranchDeletionStale
	}
	_, err = gitStdout(ctx, root, nil, "branch", "--delete", "--force", "--", reviewed.Name)
	return err
}

// RestoreBranch puts a deleted branch back where it was, with the branch that
// it followed.
func (s *Service) RestoreBranch(ctx context.Context, deleted BranchDeletion) error {
	if !gitLogHash(deleted.Tip) {
		return errors.New("could not find the commit of the deleted branch")
	}
	if err := s.CreateBranch(ctx, deleted.Name, deleted.Tip); err != nil {
		return err
	}
	if deleted.Upstream == "" {
		return nil
	}
	if plumbing.ReferenceName(deleted.Upstream).Validate() != nil || !strings.HasPrefix(deleted.Upstream, "refs/") {
		return errors.New("the branch is back, but Git does not know the branch that it followed")
	}
	return s.runGitRefAction(ctx, "branch", "--set-upstream-to="+deleted.Upstream, "--", deleted.Name)
}
