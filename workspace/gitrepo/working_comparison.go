package gitrepo

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
)

// CompareWorkingTree returns paths only. A blank TargetHash denotes disk;
// open a row with RevisionFile.WorkingTree and its exact BranchChange.
func (s *Service) CompareWorkingTree(ctx context.Context, commit string) (BranchComparison, error) {
	var out BranchComparison
	if !gitLogHash(commit) {
		return out, errors.New("select a complete commit ID to compare with the working tree")
	}
	if err := s.lock(ctx); err != nil {
		return out, err
	}
	defer s.unlock()
	root, err := s.gitNativeRoot(ctx)
	if err != nil {
		return out, err
	}
	checked, err := gitNative(ctx, root, nil, nil, "rev-parse", "--verify", "--end-of-options", commit+"^{commit}")
	if err != nil || strings.TrimSpace(string(checked)) != commit {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		return out, errors.New("choose a commit that exists in this repository")
	}
	filters, err := gitNativeFilters(ctx, root)
	if err != nil {
		return out, err
	}
	// Do not load file bodies or launch a configured external diff. Bound
	// rename search and both NUL streams before allocating per-path records.
	raw, err := gitNative(ctx, root, nil, disableGitNativeFilters(filters), "diff", "--name-status", "-z", "--find-renames", "-l200", "--no-color", "--no-ext-diff", "--no-textconv", "--no-relative", "--ignore-submodules=dirty", commit, "--")
	if err != nil {
		return out, err
	}
	extra, err := gitNative(ctx, root, nil, nil, "ls-files", "--others", "--exclude-standard", "-z", "--")
	if err != nil {
		return out, err
	}
	if len(raw)+len(extra) > gitPatchMaxBytes || bytes.Count(raw, []byte{0})/2+bytes.Count(extra, []byte{0}) > 100000 {
		return out, errors.New("compare individual files because this change list is too large")
	}
	changes, err := gitLogChanges(raw)
	if err != nil {
		return out, err
	}
	positions := make(map[string]int, len(changes))
	for i, ch := range changes {
		positions[ch.Path] = i
	}
	for len(extra) > 0 {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		name, rest, ok := bytes.Cut(extra, []byte{0})
		if !ok {
			return out, errors.New("refresh Changes because Git returned an incomplete path")
		}
		extra = rest
		path := string(name)
		if i, exists := positions[path]; exists {
			if changes[i].Code == "D" {
				changes[i].Code = "M"
			}
			continue
		}
		changes = append(changes, BranchChange{Code: "A", Path: path})
	}
	slices.SortFunc(changes, func(a, b BranchChange) int { return strings.Compare(a.Path, b.Path) })
	return BranchComparison{RepositoryRoot: root, Base: commit, BaseHash: commit, Target: "Working tree", Changes: changes}, ctx.Err()
}
