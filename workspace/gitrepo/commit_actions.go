package gitrepo

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"crude/workspace/fileio"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/storage/filesystem"
)

// CommitAction identifies a native Git action on an exact commit.
type CommitAction string

const (
	// CommitCherryPick copies a commit's changes onto the current branch.
	CommitCherryPick CommitAction = "cherry-pick"
	// CommitRevert creates a commit that reverses the selected commit.
	CommitRevert CommitAction = "revert"
	// CommitAmend replaces the current branch's latest commit.
	CommitAmend CommitAction = "amend"
	// CommitReword replaces the message of any commit on the current branch.
	CommitReword CommitAction = "reword"
	// CommitUndo returns the local branch to the first parent and preserves the exact index.
	CommitUndo CommitAction = "undo"
	// CommitReset moves the current branch to the selected commit (ResetMode).
	CommitReset CommitAction = "reset"
)

// CommitSelection identifies the source commit and destination observed in the shell.
type CommitSelection struct {
	Action CommitAction `json:"action"`
	Commit string       `json:"commit"`
	// Commits replaces Commit for a cherry-pick or revert of several full IDs.
	Commits []string  `json:"commits,omitempty"`
	Head    string    `json:"head"`
	Branch  string    `json:"branch"`
	Mode    ResetMode `json:"mode,omitempty"` // for CommitReset only
}

// CommitActionPreview describes the exact reviewed worktree and index preimage.
type CommitActionPreview struct {
	// Commits is the normalized execution order of a multi-commit action.
	Commits        []string `json:"commits,omitempty"`
	RepositoryRoot string   `json:"repository_root"`
	Token          string   `json:"token"`
	Message        string   `json:"message"`
	Staged         int      `json:"staged"`
	Parent         string   `json:"parent,omitempty"`
	RecoveryBranch string   `json:"recovery_branch,omitempty"`
	// Rewrites counts the commits that get a new ID, and Signed those of them
	// that lose a signature. Published is a remote branch that has them.
	Rewrites  int    `json:"rewrites,omitempty"`
	Signed    int    `json:"signed,omitempty"`
	Published string `json:"published,omitempty"`
	// Removed counts the commits that leave the branch in a reset, and Edits
	// the tracked files with local changes.
	Removed int `json:"removed,omitempty"`
	Edits   int `json:"edits,omitempty"`
}

// ErrCommitActionStale means the commit, destination or reviewed index changed.
var ErrCommitActionStale = errors.New("the commit or staged changes changed. Open History and review the action again")

// PreviewCommitAction checks whether a selected Git action can start and captures
// its preimage without altering commits, the worktree or the index.
func (s *Service) PreviewCommitAction(ctx context.Context, selection CommitSelection) (CommitActionPreview, error) {
	if err := s.lock(ctx); err != nil {
		return CommitActionPreview{}, err
	}
	defer s.unlock()
	return s.previewCommitAction(ctx, selection)
}

func (s *Service) previewCommitAction(ctx context.Context, selection CommitSelection) (CommitActionPreview, error) {
	switch selection.Action {
	case CommitCherryPick, CommitRevert, CommitAmend, CommitUndo, CommitReword, CommitReset:
	default:
		return CommitActionPreview{}, errors.New("no commit action selected")
	}
	if len(selection.Commits) > 0 {
		if selection.Commit != "" || selection.Mode != "" || selection.Action != CommitCherryPick && selection.Action != CommitRevert {
			return CommitActionPreview{}, ErrCommitActionStale
		}
	} else if !gitLogHash(selection.Commit) {
		return CommitActionPreview{}, ErrCommitActionStale
	}
	if !gitLogHash(selection.Head) || !validGitRefActionName("refs/heads/", selection.Branch) {
		return CommitActionPreview{}, errors.New("no local branch or commit selected. Select a local branch and a commit in History")
	}
	repo, root, err := s.open()
	if err != nil {
		return CommitActionPreview{}, err
	}
	defer closeGitRepository(repo)
	if err := checkCommitOperation(repo); err != nil {
		return CommitActionPreview{}, err
	}
	if selection.Action == CommitUndo {
		return s.previewUndo(ctx, root, selection)
	}
	// Porcelain uses a display sentinel for a detached HEAD; a real branch may
	// have that same name. Require the exact symbolic branch.
	branch, err := gitStdout(ctx, root, nil, "symbolic-ref", "--quiet", "HEAD")
	if err != nil || strings.TrimSpace(string(branch)) != "refs/heads/"+selection.Branch {
		return CommitActionPreview{}, ErrCommitActionStale
	}
	if selection.Action == CommitReword {
		return s.previewReword(ctx, repo, root, selection)
	}
	if selection.Action == CommitReset {
		return previewReset(ctx, root, selection)
	}
	if selection.Action == CommitAmend {
		head, err := gitLogResolve(ctx, root, "HEAD")
		if err != nil || head != selection.Head {
			return CommitActionPreview{}, ErrCommitActionStale
		}
		return previewGitAmend(ctx, root, selection)
	}
	var status Snapshot
	out, err := gitStdout(ctx, root, nil, "--no-optional-locks", "status", "--porcelain=v2", "-z", "--branch", "--no-ahead-behind", "--untracked-files=all", "--ignore-submodules=none")
	if err != nil {
		return CommitActionPreview{}, err
	}
	files, err := parseGitStatusZ(out, &status, nil)
	if err != nil {
		return CommitActionPreview{}, err
	}
	if status.Head != selection.Head || status.Branch != selection.Branch {
		return CommitActionPreview{}, ErrCommitActionStale
	}
	if len(files) != 0 {
		return CommitActionPreview{}, errors.New("this action needs clean working files and no staged changes. Commit or stash your changes, then try again")
	}
	if len(selection.Commits) > 0 {
		ordered, err := orderedCommits(ctx, root, selection)
		if err != nil {
			return CommitActionPreview{}, err
		}
		return CommitActionPreview{RepositoryRoot: root, Commits: ordered, Token: gitCommitActionToken(root, selection, commitInput(ordered))}, nil
	}
	commit, err := gitLogResolve(ctx, root, selection.Commit)
	if err != nil || commit != selection.Commit {
		return CommitActionPreview{}, ErrCommitActionStale
	}
	parents, err := gitStdout(ctx, root, nil, "show", "--no-patch", "--no-notes", "--no-show-signature", "--format=%P", commit, "--")
	if err != nil {
		return CommitActionPreview{}, err
	}
	if len(strings.Fields(string(parents))) > 1 {
		return CommitActionPreview{}, errCommitMainline
	}
	return CommitActionPreview{RepositoryRoot: root, Token: gitCommitActionToken(root, selection, nil)}, nil
}

var errCommitMainline = errors.New("this action needs a mainline parent for a merge commit. Use Git in the terminal to select it")

func commitInput(commits []string) []byte { return []byte(strings.Join(commits, "\n") + "\n") }

// orderedCommits lets Git resolve ancestry even through unselected commits
// and clock skew. Sorting the tips first makes equal-date ties independent of
// click order. Stop the streamed walk once the last selected ID is accounted for.
func orderedCommits(ctx context.Context, root string, selection CommitSelection) ([]string, error) {
	tips := slices.Clone(selection.Commits)
	pending := make(map[string]bool, len(tips))
	for _, id := range tips {
		if !gitLogHash(id) || len(id) != len(selection.Head) || pending[id] {
			return nil, ErrCommitActionStale
		}
		pending[id] = true
	}
	slices.Sort(tips)
	ordered := make([]string, 0, len(tips))
	err := walkLog(ctx, root, []string{"rev-list", "--date-order", "--parents", "--stdin"}, commitInput(tips), func(scan *bufio.Scanner) (bool, error) {
		for scan.Scan() {
			line := scan.Text()
			id, parents, _ := strings.Cut(line, " ")
			if !pending[id] {
				continue
			}
			if strings.Contains(parents, " ") {
				return false, errCommitMainline
			}
			delete(pending, id)
			ordered = append(ordered, id)
			if len(pending) == 0 {
				return true, nil
			}
		}
		return false, scan.Err()
	})
	if err != nil {
		return nil, err
	}
	if len(pending) != 0 {
		return nil, ErrCommitActionStale
	}
	if selection.Action == CommitCherryPick {
		slices.Reverse(ordered)
	}
	return ordered, nil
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

func previewGitAmend(ctx context.Context, root string, selection CommitSelection) (CommitActionPreview, error) {
	if selection.Commit != selection.Head {
		return CommitActionPreview{}, errors.New("the selected commit is not the latest on this branch. Select the latest commit to amend it")
	}
	// Amend commits the index, not the worktree. Check index conflicts without
	// scanning unrelated files or opening every submodule's working tree.
	conflicts, err := gitStdout(ctx, root, nil, "ls-files", "--unmerged", "-z", "--")
	if err != nil {
		return CommitActionPreview{}, err
	}
	if len(conflicts) != 0 {
		return CommitActionPreview{}, errors.New("resolve all conflicts before you amend a commit")
	}
	// An intent-to-add entry can have the same object ID as a genuinely staged
	// empty file. Capture the effective committed delta, not raw index entries.
	index, err := gitStdout(ctx, root, nil, "diff", "--cached", "--raw", "--no-renames", "--abbrev=64", "--no-ext-diff", "--ignore-submodules=none", "--ita-invisible-in-index", "-z", selection.Head, "--")
	if err != nil {
		return CommitActionPreview{}, err
	}
	message, err := readCommitMessage(ctx, root, selection.Commit)
	if err != nil {
		return CommitActionPreview{}, err
	}
	published, err := publishedOn(ctx, root, selection.Commit)
	if err != nil {
		return CommitActionPreview{}, err
	}
	// --raw -z with --no-renames has one header and one path per file.
	staged := bytes.Count(index, []byte{0}) / 2
	return CommitActionPreview{RepositoryRoot: root, Token: gitCommitActionToken(root, selection, index),
		Message: message, Staged: staged, Published: published}, nil
}

func readCommitMessage(ctx context.Context, root, commit string) (string, error) {
	message, err := gitStdout(ctx, root, nil, "show", "--no-patch", "--no-notes", "--no-show-signature", "--encoding=UTF-8", "--format=%B", commit, "--")
	if err != nil {
		return "", err
	}
	if len(message) > gitAmendMessageLimit {
		return "", errors.New("the commit message is too long to edit here. Use Git in the terminal")
	}
	return strings.TrimSuffix(string(message), "\n"), nil
}

const gitAmendMessageLimit = 8 << 10

func gitCommitActionToken(root string, selection CommitSelection, index []byte) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%s\x00%s\x00%s\x00%s\x00%s\x00%s\x00", root, selection.Action, selection.Mode, selection.Commit, selection.Head, selection.Branch)
	_, _ = h.Write(index)
	return fmt.Sprintf("%x", h.Sum(nil))
}

// ApplyCommitAction rechecks the exact preview before starting native Git. Git
// retains a stopped cherry-pick or revert for the normal Continue/Abort actions.
// The leases serialize Crude writers; external Git processes do not take them.
func (s *Service) ApplyCommitAction(ctx context.Context, selection CommitSelection, token, message string) (SyncResult, error) {
	if token == "" {
		return SyncResult{}, ErrCommitActionStale
	}
	message = strings.TrimSpace(message)
	if selection.Action == CommitAmend || selection.Action == CommitReword {
		if message == "" || len(message) > gitAmendMessageLimit || strings.ContainsRune(message, 0) {
			return SyncResult{}, errors.New("enter a valid commit message of at most 8 KiB")
		}
	} else if message != "" {
		return SyncResult{}, errors.New("the Git writes the message for this commit action")
	}
	if err := s.lockRemote(ctx, string(selection.Action)); err != nil {
		return SyncResult{}, err
	}
	defer s.unlockRemote()
	unlock, err := fileio.LockMutationContext(ctx)
	if err != nil {
		return SyncResult{}, err
	}
	defer unlock()
	if err := s.lock(ctx); err != nil {
		return SyncResult{}, err
	}
	defer s.unlock()
	preview, err := s.previewCommitAction(ctx, selection)
	if err != nil {
		return SyncResult{}, err
	}
	if preview.Token != token {
		return SyncResult{}, ErrCommitActionStale
	}
	if selection.Action == CommitUndo {
		// Both ref updates commit together or neither does. Never run reset or touch the index/worktree.
		transaction := "create refs/heads/" + preview.RecoveryBranch + "\x00" + selection.Head + "\x00update refs/heads/" + selection.Branch + "\x00" + preview.Parent + "\x00" + selection.Head + "\x00"
		_, err := gitStdout(ctx, preview.RepositoryRoot, []byte(transaction), "update-ref", "--no-deref", "-m", "Crude: undo last commit", "--stdin", "-z")
		return SyncResult{}, err
	}
	if selection.Action == CommitReword {
		return SyncResult{}, s.reword(ctx, preview.RepositoryRoot, selection, message)
	}
	if selection.Action == CommitReset {
		return SyncResult{}, reset(ctx, preview.RepositoryRoot, selection, preview)
	}
	if selection.Action == CommitAmend {
		_, err := execRemoteAtRoot(ctx, preview.RepositoryRoot, nil, "commit", "--amend", "--cleanup=verbatim", "--message="+message, "--")
		return SyncResult{}, err
	}
	if len(preview.Commits) > 0 {
		// One invocation gives Git one sequencer, including one abort target.
		_, err = execRemoteInput(ctx, preview.RepositoryRoot, nil, commitInput(preview.Commits), string(selection.Action), "--no-edit", "--stdin")
	} else {
		_, err = execRemoteAtRoot(ctx, preview.RepositoryRoot, nil, string(selection.Action), "--no-edit", "--", selection.Commit)
	}
	if err == nil || ctx.Err() != nil {
		return SyncResult{}, err
	}
	// An unsuccessful Git exit is not necessarily a conflict. Only expose
	// Continue/Abort as conflict recovery when this exact action is in progress.
	if operation, readErr := s.operation(ctx); readErr == nil && operation == string(selection.Action) {
		if conflicts, readErr := s.conflictedPaths(ctx); readErr == nil && len(conflicts) != 0 {
			return SyncResult{Conflicts: conflicts}, nil
		}
	}
	return SyncResult{}, err
}

func (s *Service) previewUndo(ctx context.Context, root string, in CommitSelection) (CommitActionPreview, error) {
	var v CommitActionPreview
	if in.Commit != in.Head {
		return v, ErrCommitActionStale
	}
	state, err := s.readReviewState(ctx)
	if err != nil {
		return v, err
	}
	defer state.close()
	if state.head == nil || state.head.Hash().String() != in.Head || !state.head.Name().IsBranch() || state.head.Name().Short() != in.Branch {
		return v, ErrCommitActionStale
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
	v = CommitActionPreview{RepositoryRoot: root, Parent: parent, RecoveryBranch: backup, Token: gitCommitActionToken(root, in, []byte(gitReviewDigest(state.fingerprint, parent, backup)))}
	return v, nil
}
