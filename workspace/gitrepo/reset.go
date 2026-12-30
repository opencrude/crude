package gitrepo

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// ResetMode says what a reset does with the files and the index.
type ResetMode string

const (
	// ResetSoft moves the branch. The files stay, and Git stages the difference.
	ResetSoft ResetMode = "soft"
	// ResetMixed moves the branch and empties the index. The files stay.
	ResetMixed ResetMode = "mixed"
	// ResetKeep moves the branch and its files, and keeps local edits. Git
	// refuses when an edited file differs between the two commits.
	ResetKeep ResetMode = "keep"
	// ResetHard moves the branch and its files. Local edits go to a stash.
	ResetHard ResetMode = "hard"
)

func (mode ResetMode) valid() bool {
	switch mode {
	case ResetSoft, ResetMixed, ResetKeep, ResetHard:
		return true
	}
	return false
}

// previewReset counts what the branch loses and what the files lose. Nothing
// is gone after a reset: commits that no other ref has stay on a recovery
// branch, and local edits that it takes out of the files stay in a stash.
func previewReset(ctx context.Context, root string, in CommitSelection) (CommitActionPreview, error) {
	var none CommitActionPreview
	if !in.Mode.valid() {
		return none, errors.New("select what the reset does with your files")
	}
	head, err := gitLogResolve(ctx, root, "HEAD")
	if err != nil || head != in.Head {
		return none, ErrCommitActionStale
	}
	if commit, err := gitLogResolve(ctx, root, in.Commit); err != nil || commit != in.Commit {
		return none, ErrCommitActionStale
	}
	state, err := gitStdout(ctx, root, nil, "--no-optional-locks", "status", "--porcelain=v2", "-z", "--untracked-files=no", "--ignore-submodules=dirty")
	if err != nil {
		return none, err
	}
	var status Snapshot
	files, err := parseGitStatusZ(state, &status, nil)
	if err != nil {
		return none, err
	}
	conflicts, err := gitStdout(ctx, root, nil, "ls-files", "--unmerged", "-z", "--")
	if err != nil {
		return none, err
	}
	if len(conflicts) != 0 {
		return none, errors.New("resolve all conflicts before you reset the branch")
	}
	removed, err := gitCount(ctx, root, in.Commit+".."+in.Head)
	if err != nil {
		return none, err
	}
	published, err := publishedOn(ctx, root, in.Head)
	if err != nil {
		return none, err
	}
	preview := CommitActionPreview{RepositoryRoot: root, Removed: removed, Edits: len(files), Published: published}
	if removed > 0 {
		if preview.RecoveryBranch, err = resetRecovery(ctx, root, in); err != nil {
			return none, err
		}
	}
	preview.Token = gitCommitActionToken(root, in, append(state, preview.RecoveryBranch...))
	return preview, nil
}

// resetRecovery names the branch that keeps the commits, or nothing when
// another branch or tag has them.
func resetRecovery(ctx context.Context, root string, in CommitSelection) (string, error) {
	out, err := gitStdout(ctx, root, nil, "for-each-ref", "--contains="+in.Head, "--count=2", "--format=%(refname)", "refs/heads/", "refs/remotes/", "refs/tags/")
	if err != nil {
		return "", err
	}
	for name := range strings.FieldsSeq(string(out)) {
		if name != "refs/heads/"+in.Branch {
			return "", nil
		}
	}
	backup := "recovery/reset-" + in.Head[:12]
	taken, err := gitStdout(ctx, root, nil, "for-each-ref", "--format=%(objectname)", "refs/heads/"+backup)
	if err != nil {
		return "", err
	}
	if len(taken) != 0 {
		return "", fmt.Errorf("the recovery branch %s already exists. Rename it before you reset this branch", backup)
	}
	return backup, nil
}

func gitCount(ctx context.Context, root, revisions string) (int, error) {
	out, err := gitStdout(ctx, root, nil, "rev-list", "--count", revisions, "--")
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(string(out)))
}

// reset keeps what it would lose first, and then lets Git move the branch.
func reset(ctx context.Context, root string, in CommitSelection, preview CommitActionPreview) error {
	reason := "Crude: before the reset of " + in.Branch
	if in.Mode == ResetHard && preview.Edits > 0 {
		saved, err := execRemoteAtRoot(ctx, root, nil, "stash", "create", reason)
		if err != nil {
			return err
		}
		if !gitLogHash(saved) {
			return errors.New("could not save your local edits. The branch did not change")
		}
		if _, err := execRemoteAtRoot(ctx, root, nil, "stash", "store", "--message", reason, saved); err != nil {
			return err
		}
	}
	if preview.RecoveryBranch != "" {
		if _, err := gitStdout(ctx, root, nil, "branch", "--no-track", "--", preview.RecoveryBranch, in.Head); err != nil {
			return err
		}
	}
	_, err := execRemoteAtRoot(ctx, root, nil, "reset", "--"+string(in.Mode), "--no-recurse-submodules", in.Commit, "--")
	if err != nil && preview.RecoveryBranch != "" {
		// The branch still has its commits, so the copy has no use.
		_, _ = gitStdout(context.WithoutCancel(ctx), root, nil, "update-ref", "-d", "refs/heads/"+preview.RecoveryBranch, in.Head)
	}
	return err
}
