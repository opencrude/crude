package workspace

import (
	"context"
	"errors"

	"github.com/go-git/go-git/v5/plumbing"
)

// GitRevisionFile identifies one row of a comparison between two committed trees.
type GitRevisionFile struct {
	Base, Target string
	Change       GitBranchChange
}

// CompareRevisionFile reads only the selected blobs, never the worktree or index.
// Both commits and both names of a rename come from the original branch review.
func (s *GitService) CompareRevisionFile(ctx context.Context, in GitRevisionFile) (GitComparison, error) {
	if !gitLogHash(in.Base) || !gitLogHash(in.Target) || len(in.Base) != 2*len(plumbing.ZeroHash) || len(in.Target) != 2*len(plumbing.ZeroHash) {
		return GitComparison{}, errors.New("select two complete commit IDs")
	}
	if err := s.lock(ctx); err != nil {
		return GitComparison{}, err
	}
	defer s.unlock()
	repo, root, err := s.open()
	if err != nil {
		return GitComparison{}, err
	}
	defer closeGitRepository(repo)
	state := gitReviewState{repo: repo, root: root}
	name, err := gitReviewPath(root, in.Change.Path, "")
	if err != nil {
		return GitComparison{}, err
	}
	old := name
	if in.Change.OriginalPath != "" {
		old, err = gitReviewPath(root, in.Change.OriginalPath, "")
		if err != nil {
			return GitComparison{}, err
		}
	}
	read := func(hash, path string) (gitReviewFile, error) {
		commit, err := repo.CommitObject(plumbing.NewHash(hash))
		if err != nil {
			return gitReviewFile{}, err
		}
		tree, err := commit.Tree()
		if err != nil {
			return gitReviewFile{}, err
		}
		file, err := state.treeFile(ctx, tree, path)
		if err == nil && !file.present {
			err = errors.New("the path does not exist in the selected commit")
		}
		return file, err
	}
	var before, after gitReviewFile
	switch in.Change.Code {
	case "M", "R", "C", "T", "A", "D":
	default:
		return GitComparison{}, errors.New("select a changed file")
	}
	if in.Change.Code != "A" {
		before, err = read(in.Base, old)
	}
	if err == nil && in.Change.Code != "D" {
		after, err = read(in.Target, name)
	}
	if err != nil {
		return GitComparison{}, err
	}
	if int64(len(before.text)+len(after.text)) > gitComparisonLimit {
		return GitComparison{}, errors.New("file comparison exceeds the 64 MiB review limit")
	}
	comp := gitReviewComparison(root, name, GitAreaStaged, before, after, shortGitHash(in.Base), shortGitHash(in.Target))
	comp.OriginalPath = in.Change.OriginalPath
	comp.Historical = true
	comp.Fingerprint = gitReviewDigest(in.Base, in.Target, gitComparisonIdentity(comp))
	return comp, ctx.Err()
}
