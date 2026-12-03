package workspace

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"crude/workspace/fileio"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/storage/filesystem"
)

// GitCommitAction identifies a native Git action on an exact commit.
type GitCommitAction string

const (
	// GitCommitCherryPick copies a commit's changes onto the current branch.
	GitCommitCherryPick GitCommitAction = "cherry-pick"
	// GitCommitRevert creates a commit that reverses the selected commit.
	GitCommitRevert GitCommitAction = "revert"
	// GitCommitAmend replaces the current branch's latest commit.
	GitCommitAmend GitCommitAction = "amend"
	// GitCommitUndo returns the local branch to the first parent and preserves the exact index.
	GitCommitUndo GitCommitAction = "undo"
)

// GitCommitSelection identifies the source commit and destination observed in the shell.
type GitCommitSelection struct {
	Action GitCommitAction `json:"action"`
	Commit string          `json:"commit"`
	Head   string          `json:"head"`
	Branch string          `json:"branch"`
}

// GitCommitActionPreview describes the exact reviewed worktree and index preimage.
type GitCommitActionPreview struct {
	RepositoryRoot string `json:"repository_root"`
	Token          string `json:"token"`
	Message        string `json:"message"`
	Staged         int    `json:"staged"`
	Parent         string `json:"parent,omitempty"`
	RecoveryBranch string `json:"recovery_branch,omitempty"`
}

// ErrGitCommitActionStale means the commit, destination or reviewed index changed.
var ErrGitCommitActionStale = errors.New("the commit or staged changes changed. Open History and review the action again")

// PreviewCommitAction checks whether a selected Git action can start and captures
// its preimage without altering commits, the worktree or the index.
func (s *GitService) PreviewCommitAction(ctx context.Context, selection GitCommitSelection) (GitCommitActionPreview, error) {
	if err := s.lock(ctx); err != nil {
		return GitCommitActionPreview{}, err
	}
	defer s.unlock()
	return s.previewCommitAction(ctx, selection)
}

func (s *GitService) previewCommitAction(ctx context.Context, selection GitCommitSelection) (GitCommitActionPreview, error) {
	switch selection.Action {
	case GitCommitCherryPick, GitCommitRevert, GitCommitAmend, GitCommitUndo:
	default:
		return GitCommitActionPreview{}, errors.New("Select a commit action")
	}
	if !gitLogHash(selection.Commit) || !gitLogHash(selection.Head) || !validGitRefActionName("refs/heads/", selection.Branch) {
		return GitCommitActionPreview{}, errors.New("Select a local branch and a commit in History")
	}
	repo, root, err := s.open()
	if err != nil {
		return GitCommitActionPreview{}, err
	}
	defer closeGitRepository(repo)
	if err := checkCommitOperation(repo); err != nil {
		return GitCommitActionPreview{}, err
	}
	if selection.Action == GitCommitUndo {
		return s.previewUndo(ctx, root, selection)
	}
	// Porcelain uses a display sentinel for a detached HEAD; a real branch may
	// have that same name. Require the exact symbolic branch.
	branch, err := gitStdout(ctx, root, nil, "symbolic-ref", "--quiet", "HEAD")
	if err != nil || strings.TrimSpace(string(branch)) != "refs/heads/"+selection.Branch {
		return GitCommitActionPreview{}, ErrGitCommitActionStale
	}
	if selection.Action == GitCommitAmend {
		head, err := gitLogResolve(ctx, root, "HEAD")
		if err != nil || head != selection.Head {
			return GitCommitActionPreview{}, ErrGitCommitActionStale
		}
		return previewGitAmend(ctx, root, selection)
	}
	var status GitSnapshot
	out, err := gitStdout(ctx, root, nil, "--no-optional-locks", "status", "--porcelain=v2", "-z", "--branch", "--no-ahead-behind", "--untracked-files=all", "--ignore-submodules=none")
	if err != nil {
		return GitCommitActionPreview{}, err
	}
	files, err := parseGitStatusZ(out, &status)
	if err != nil {
		return GitCommitActionPreview{}, err
	}
	if status.Head != selection.Head || status.Branch != selection.Branch {
		return GitCommitActionPreview{}, ErrGitCommitActionStale
	}
	commit, err := gitLogResolve(ctx, root, selection.Commit)
	if err != nil || commit != selection.Commit {
		return GitCommitActionPreview{}, ErrGitCommitActionStale
	}
	if len(files) != 0 {
		return GitCommitActionPreview{}, errors.New("this action needs clean working files and no staged changes. Commit or stash your changes, then try again")
	}
	parents, err := gitStdout(ctx, root, nil, "show", "--no-patch", "--no-notes", "--no-show-signature", "--format=%P", commit, "--")
	if err != nil {
		return GitCommitActionPreview{}, err
	}
	if len(strings.Fields(string(parents))) > 1 {
		return GitCommitActionPreview{}, errors.New("this action needs a mainline parent for a merge commit. Use Git in the terminal to select it")
	}
	return GitCommitActionPreview{RepositoryRoot: root, Token: gitCommitActionToken(root, selection, nil)}, nil
}

func checkCommitOperation(repo *git.Repository) error {
	store, ok := repo.Storer.(*filesystem.Storage)
	if !ok {
		return errors.New("could not check for a Git operation. Refresh Git and try again")
	}
	// Use the worktree's own Git directory, not the shared common directory.
	for _, marker := range []string{"rebase-merge", "rebase-apply", "MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "sequencer", "BISECT_START"} {
		_, err := os.Lstat(filepath.Join(store.Filesystem().Root(), marker))
		if err == nil {
			return errors.New("a Git operation is in progress. Finish or abort it first")
		}
		if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("could not check for a Git operation: %w", err)
		}
	}
	return nil
}

func previewGitAmend(ctx context.Context, root string, selection GitCommitSelection) (GitCommitActionPreview, error) {
	if selection.Commit != selection.Head {
		return GitCommitActionPreview{}, errors.New("Select the latest commit on this branch to amend it")
	}
	// Amend commits the index, not the worktree. Check index conflicts without
	// scanning unrelated files or opening every submodule's working tree.
	conflicts, err := gitStdout(ctx, root, nil, "ls-files", "--unmerged", "-z", "--")
	if err != nil {
		return GitCommitActionPreview{}, err
	}
	if len(conflicts) != 0 {
		return GitCommitActionPreview{}, errors.New("resolve all conflicts before you amend a commit")
	}
	// An intent-to-add entry can have the same object ID as a genuinely staged
	// empty file. Capture the effective committed delta, not raw index entries.
	index, err := gitStdout(ctx, root, nil, "diff", "--cached", "--raw", "--no-renames", "--abbrev=64", "--no-ext-diff", "--ignore-submodules=none", "--ita-invisible-in-index", "-z", selection.Head, "--")
	if err != nil {
		return GitCommitActionPreview{}, err
	}
	message, err := gitStdout(ctx, root, nil, "show", "--no-patch", "--no-notes", "--no-show-signature", "--encoding=UTF-8", "--format=%B", selection.Commit, "--")
	if err != nil {
		return GitCommitActionPreview{}, err
	}
	if len(message) > gitAmendMessageLimit {
		return GitCommitActionPreview{}, errors.New("the commit message is too long to edit here. Use Git in the terminal")
	}
	// --raw -z with --no-renames has one header and one path per file.
	staged := bytes.Count(index, []byte{0}) / 2
	return GitCommitActionPreview{RepositoryRoot: root, Token: gitCommitActionToken(root, selection, index),
		Message: strings.TrimSuffix(string(message), "\n"), Staged: staged}, nil
}

const gitAmendMessageLimit = 8 << 10

func gitCommitActionToken(root string, selection GitCommitSelection, index []byte) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%s\x00%s\x00%s\x00%s\x00%s\x00", root, selection.Action, selection.Commit, selection.Head, selection.Branch)
	_, _ = h.Write(index)
	return fmt.Sprintf("%x", h.Sum(nil))
}

// ApplyCommitAction rechecks the exact preview before starting native Git. Git
// retains a stopped cherry-pick or revert for the normal Continue/Abort actions.
// The leases serialize Crude writers; external Git processes do not take them.
func (s *GitService) ApplyCommitAction(ctx context.Context, selection GitCommitSelection, token, message string) (GitSyncResult, error) {
	if token == "" {
		return GitSyncResult{}, ErrGitCommitActionStale
	}
	message = strings.TrimSpace(message)
	if selection.Action == GitCommitAmend {
		if message == "" || len(message) > gitAmendMessageLimit || strings.ContainsRune(message, 0) {
			return GitSyncResult{}, errors.New("enter a valid commit message of at most 8 KiB")
		}
	} else if message != "" {
		return GitSyncResult{}, errors.New("the Git writes the message for this commit action")
	}
	if err := s.lockRemote(ctx, string(selection.Action)); err != nil {
		return GitSyncResult{}, err
	}
	defer s.unlockRemote()
	unlock, err := fileio.LockMutationContext(ctx)
	if err != nil {
		return GitSyncResult{}, err
	}
	defer unlock()
	if err := s.lock(ctx); err != nil {
		return GitSyncResult{}, err
	}
	defer s.unlock()
	preview, err := s.previewCommitAction(ctx, selection)
	if err != nil {
		return GitSyncResult{}, err
	}
	if preview.Token != token {
		return GitSyncResult{}, ErrGitCommitActionStale
	}
	if selection.Action == GitCommitUndo {
		// Both ref updates commit together or neither does. Never run reset or touch the index/worktree.
		transaction := "create refs/heads/" + preview.RecoveryBranch + "\x00" + selection.Head + "\x00update refs/heads/" + selection.Branch + "\x00" + preview.Parent + "\x00" + selection.Head + "\x00"
		_, err := gitStdout(ctx, preview.RepositoryRoot, []byte(transaction), "update-ref", "--no-deref", "-m", "Crude: undo last commit", "--stdin", "-z")
		return GitSyncResult{}, err
	}
	if selection.Action == GitCommitAmend {
		_, err := execRemoteAtRoot(ctx, preview.RepositoryRoot, nil, "commit", "--amend", "--cleanup=verbatim", "--message="+message, "--")
		return GitSyncResult{}, err
	}
	_, err = execRemoteAtRoot(ctx, preview.RepositoryRoot, nil, string(selection.Action), "--no-edit", "--", selection.Commit)
	if err == nil || ctx.Err() != nil {
		return GitSyncResult{}, err
	}
	// An unsuccessful Git exit is not necessarily a conflict. Only expose
	// Continue/Abort as conflict recovery when this exact action is in progress.
	if operation, readErr := s.operation(ctx); readErr == nil && operation == string(selection.Action) {
		if conflicts, readErr := s.conflictedPaths(ctx); readErr == nil && len(conflicts) != 0 {
			return GitSyncResult{Conflicts: conflicts}, nil
		}
	}
	return GitSyncResult{}, err
}

func (s *GitService) previewUndo(ctx context.Context, root string, in GitCommitSelection) (GitCommitActionPreview, error) {
	var v GitCommitActionPreview
	if in.Commit != in.Head {
		return v, ErrGitCommitActionStale
	}
	state, err := s.readReviewState(ctx)
	if err != nil {
		return v, err
	}
	defer state.close()
	if state.head == nil || state.head.Hash().String() != in.Head || !state.head.Name().IsBranch() || state.head.Name().Short() != in.Branch {
		return v, ErrGitCommitActionStale
	}
	for _, entry := range state.idx.Entries {
		if entry.Stage != 0 {
			return v, errors.New("resolve index conflicts before undoing a commit")
		}
	}
	known, err := gitStdout(ctx, root, nil, "for-each-ref", "--count=1", "--contains="+in.Head, "--format=%(refname)", "refs/remotes/")
	if err != nil {
		return v, err
	}
	if len(known) != 0 {
		return v, errors.New("a remote branch contains this commit. Use Revert instead")
	}
	parent, err := gitLogResolve(ctx, root, in.Head+"^1")
	if err != nil {
		return v, fmt.Errorf("cannot undo without the first parent: %w", err)
	}
	backup := "recovery/undo-" + in.Head[:12]
	exists, err := gitStdout(ctx, root, nil, "for-each-ref", "--format=%(objectname)", "refs/heads/"+backup)
	if err != nil {
		return v, err
	}
	if len(exists) != 0 {
		return v, fmt.Errorf("the recovery branch %s already exists. Rename it before undoing this commit", backup)
	}
	v = GitCommitActionPreview{RepositoryRoot: root, Parent: parent, RecoveryBranch: backup, Token: gitCommitActionToken(root, in, []byte(gitReviewDigest(state.fingerprint, parent, backup)))}
	return v, nil
}
