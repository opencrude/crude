package gitrepo

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"crude/internal/buildinfo"
	"crude/workspace/fileio"
)

// FileMutation runs a guarded disk mutation while its file paths remain fixed
// in the document owner. The guard may also reconcile open files afterward.
type FileMutation func(context.Context, []string, func() error) error

// WorktreeScope restricts linked checkout setup and changes to one workspace.
// A folder change needs WithClosedFolders to hold the document authority while
// Git validates and acts on both the source and the reviewed destination.
type WorktreeScope struct {
	Root, ManagedDirectory string
	WithClosedFolders      func(context.Context, func(check func(...string) error) error) error
}

// WorktreeAction identifies a reviewed linked worktree operation.
type WorktreeAction string

const (
	// WorktreeRemove removes a clean linked checkout without deleting its branch.
	WorktreeRemove WorktreeAction = "remove"
	// WorktreeMove moves a linked checkout within the workspace.
	WorktreeMove WorktreeAction = "move"
	// WorktreeLock prevents Git from removing or moving a linked checkout.
	WorktreeLock WorktreeAction = "lock"
	// WorktreeUnlock restores normal linked checkout management.
	WorktreeUnlock WorktreeAction = "unlock"
	// WorktreePrune retires only the selected stale registration.
	WorktreePrune WorktreeAction = "prune"
)

// WorktreeSelection binds an operation to an exact registered host path.
// Move destinations are slash-separated paths relative to the workspace.
type WorktreeSelection struct {
	Action      WorktreeAction `json:"action"`
	Path        string         `json:"path"`
	Destination string         `json:"destination,omitempty"`
}

// WorktreeReview is the current host state of the selected operation.
type WorktreeReview struct {
	Worktree    Worktree `json:"worktree"`
	Destination string   `json:"destination,omitempty"`
	Token       string   `json:"token"`
}

// Review checks a linked worktree without changing it.
func (scope WorktreeScope) Review(ctx context.Context, git *Service, selection WorktreeSelection) (WorktreeReview, error) {
	return scope.worktreeAction(ctx, git, selection, "", false)
}

// Apply rechecks the exact review and runs the selected operation without force.
func (scope WorktreeScope) Apply(ctx context.Context, git *Service, selection WorktreeSelection, token string) error {
	if token == "" {
		return ErrReviewStale
	}
	_, err := scope.worktreeAction(ctx, git, selection, token, true)
	return err
}

func (scope WorktreeScope) worktreeAction(ctx context.Context, git *Service, selection WorktreeSelection, token string, apply bool) (WorktreeReview, error) {
	if selection.Action != WorktreeMove && selection.Action != WorktreeRemove {
		return scope.runWorktreeAction(ctx, git, selection, token, apply, nil)
	}
	if scope.WithClosedFolders == nil {
		return WorktreeReview{}, errors.New("the editor state is unavailable. Reopen the workspace and try again")
	}
	// Keep lock order: document -> filesystem mutation -> repository.
	var review WorktreeReview
	err := scope.WithClosedFolders(ctx, func(check func(...string) error) error {
		var err error
		review, err = scope.runWorktreeAction(ctx, git, selection, token, apply, check)
		return err
	})
	return review, err
}

func (scope WorktreeScope) runWorktreeAction(ctx context.Context, git *Service, selection WorktreeSelection, token string, apply bool, checkClosed func(...string) error) (WorktreeReview, error) {
	var empty WorktreeReview
	unlock, err := fileio.LockMutationContext(ctx)
	if err != nil {
		return empty, err
	}
	defer unlock()
	if err := git.lock(ctx); err != nil {
		return empty, err
	}
	defer git.unlock()
	plan, err := scope.inspectWorktreeAction(ctx, git, selection)
	if err != nil {
		return empty, err
	}
	if checkClosed != nil {
		if err := checkClosed(plan.review.Worktree.Path, plan.review.Destination); err != nil {
			return empty, err
		}
	}
	if !apply {
		return plan.review, nil
	}
	if token != plan.review.Token {
		return empty, ErrReviewStale
	}
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	return plan.review, plan.apply(ctx, selection)
}

type gitWorktreePlan struct {
	review    WorktreeReview
	root      string
	common    string
	admin     string // Path relative to common.
	adminInfo os.FileInfo
	config    []string
}

func (scope WorktreeScope) inspectWorktreeAction(ctx context.Context, git *Service, in WorktreeSelection) (gitWorktreePlan, error) {
	var plan gitWorktreePlan
	switch in.Action {
	case WorktreeRemove, WorktreeMove, WorktreeLock, WorktreeUnlock, WorktreePrune:
	default:
		return plan, errors.New("no worktree action selected")
	}
	if (in.Action == WorktreeMove) != (in.Destination != "") {
		return plan, errors.New("enter a new folder path for Move worktree only")
	}
	root, err := git.gitNativeRoot(ctx)
	if err != nil {
		return plan, err
	}
	plan.root = root
	rows, err := listGitWorktrees(ctx, root)
	if err != nil {
		return plan, err
	}
	found := false
	for i, row := range rows {
		if !gitSamePath(row.Path, in.Path) {
			continue
		}
		if found || i == 0 || row.Bare || row.Path != in.Path || gitSamePath(root, row.Path) {
			return plan, errors.New("this worktree is protected. Select another linked worktree")
		}
		found, plan.review.Worktree = true, row
	}
	if !found {
		return plan, ErrReviewStale
	}
	row := plan.review.Worktree
	if row.Locked != (in.Action == WorktreeUnlock) {
		return plan, errors.New("the worktree lock changed. Open Worktrees and review the action again")
	}
	if row.Prunable != (in.Action == WorktreePrune) {
		return plan, errors.New("Review a missing worktree to remove its stale registration")
	}
	if (in.Action == WorktreePrune || in.Action == WorktreeRemove) && (row.Detached || row.Branch == "" || row.Head == "") {
		return plan, errors.New("this worktree has no confirmed branch. Keep a branch for its commits before removing it")
	}
	if in.Action == WorktreePrune || in.Action == WorktreeRemove {
		head, err := gitNative(ctx, root, nil, nil, "rev-parse", "--verify", "refs/heads/"+row.Branch+"^{commit}")
		if err != nil || strings.TrimSpace(string(head)) != row.Head {
			return plan, errors.New("the Git cannot confirm the worktree branch. Keep its commits before removing it")
		}
	}
	sourceInfo, err := scope.checkFolder(in.Path, in.Action == WorktreePrune)
	if err != nil {
		return plan, err
	}
	if err := checkGitAdministration(ctx, root, []string{in.Path}); err != nil {
		return plan, err
	}
	for _, other := range rows {
		if other.Path != in.Path && gitPathContains(in.Path, other.Path) {
			return plan, errors.New("this folder contains another registered worktree")
		}
	}
	if in.Action == WorktreeMove {
		rel := filepath.FromSlash(in.Destination)
		if !filepath.IsLocal(rel) || filepath.Clean(rel) != rel || filepath.ToSlash(rel) != in.Destination {
			return plan, errors.New("enter a path relative to the workspace")
		}
		dest := filepath.Join(scope.Root, rel)
		if gitPathContains(in.Path, dest) {
			return plan, errors.New("choose a folder outside the current worktree")
		}
		if _, err := scope.checkFolder(dest, true); err != nil {
			return plan, err
		}
		if err := checkGitAdministration(ctx, root, []string{dest}); err != nil {
			return plan, err
		}
		for _, other := range rows {
			if gitPathContains(dest, other.Path) {
				return plan, errors.New("choose a path that does not contain a registered worktree")
			}
		}
		plan.review.Destination = dest
	}
	common, err := gitNative(ctx, root, nil, nil, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return plan, err
	}
	plan.common = filepath.FromSlash(strings.TrimSuffix(string(common), "\n"))
	canonical, err := filepath.EvalSymlinks(filepath.Join(plan.common, "worktrees"))
	if err != nil || !gitSamePath(canonical, filepath.Join(plan.common, "worktrees")) || gitPathContains(in.Path, plan.common) {
		return plan, errors.New("the Git worktree registration is unavailable or uses a symbolic link")
	}
	admin, info, metadata, err := gitWorktreeMetadata(ctx, plan.common, in.Path, sourceInfo == nil)
	if err != nil {
		return plan, err
	}
	plan.admin, plan.adminInfo = admin, info
	if sourceInfo != nil {
		actual, err := gitNative(ctx, in.Path, nil, nil, "rev-parse", "--show-toplevel")
		if err != nil || !gitSamePath(filepath.FromSlash(strings.TrimSuffix(string(actual), "\n")), in.Path) {
			return plan, errors.New("the Git cannot confirm the folder for this checkout")
		}
	}
	if in.Action == WorktreeRemove {
		plan.config, err = checkGitWorktreeClean(ctx, root, in.Path, filepath.Join(plan.common, admin))
		if err != nil {
			return plan, err
		}
	}
	stamp := func(info os.FileInfo) string {
		if info == nil {
			return "missing"
		}
		return fmt.Sprintf("%s:%d:%d", info.Mode(), info.Size(), info.ModTime().UnixNano())
	}
	// Use the exact row and the registration's pointer, HEAD, and lock bytes.
	// Do not bind a move review to file content: a move preserves all files.
	data, err := json.Marshal([]any{scope.Root, root, plan.common, admin, stamp(info), stamp(sourceInfo), metadata, in, plan.review})
	if err != nil {
		return plan, err
	}
	plan.review.Token = fmt.Sprintf("%x", sha256.Sum256(data))
	return plan, nil
}

func gitPathContains(root, path string) bool {
	if root == "" {
		return false
	}
	rel, err := filepath.Rel(root, path)
	return err == nil && filepath.IsLocal(rel)
}

// Worktree management deliberately supports only paths strictly within this
// workspace; external worktrees and retained Crude execution stores are read-only.
func (scope WorktreeScope) checkFolder(path string, absent bool) (os.FileInfo, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || !gitPathContains(scope.Root, path) || gitSamePath(scope.Root, path) {
		return nil, errors.New("choose a linked worktree folder inside the workspace")
	}
	rel, _ := filepath.Rel(scope.Root, path)
	if !utf8.ValidString(rel) || strings.ContainsAny(filepath.ToSlash(rel), `\:`) || strings.IndexFunc(rel, unicode.IsControl) >= 0 {
		return nil, errors.New("choose a folder path without unsupported characters")
	}
	for part := range strings.SplitSeq(filepath.ToSlash(rel), "/") {
		if strings.EqualFold(part, ".git") || strings.EqualFold(part, buildinfo.DataDir()) {
			return nil, errors.New("choose a path outside Git and Crude data folders")
		}
	}
	if scope.ManagedDirectory != "" && (gitPathContains(scope.ManagedDirectory, path) || gitPathContains(path, scope.ManagedDirectory)) {
		return nil, errors.New("this action is unavailable because Crude manages this folder. Use the managed execution actions instead")
	}
	parent := filepath.Dir(path)
	resolved, err := filepath.EvalSymlinks(parent)
	if err != nil || !gitSamePath(parent, resolved) {
		return nil, errors.New("choose a path in an existing folder without symbolic links")
	}
	info, err := os.Lstat(path)
	if absent {
		if !errors.Is(err, os.ErrNotExist) {
			return nil, errors.New("the folder must not exist")
		}
		return nil, nil
	}
	if err != nil || !info.IsDir() {
		return nil, errors.New("the worktree folder is missing or uses a symbolic link")
	}
	return info, nil
}

// A valid registration has a unique direct admin directory and reciprocal
// pointers. For a stale registration the checkout is absent, not a broken link
// or an existing folder that only lost its .git file.
func gitWorktreeMetadata(ctx context.Context, common, checkout string, missing bool) (string, os.FileInfo, [][]byte, error) {
	root, err := os.OpenRoot(common)
	if err != nil {
		return "", nil, nil, err
	}
	defer root.Close()
	entries, err := root.Open("worktrees")
	if err != nil {
		return "", nil, nil, err
	}
	defer entries.Close()
	var match string
	var pointer []byte
	for {
		rows, err := entries.ReadDir(64)
		if err != nil && !errors.Is(err, io.EOF) {
			return "", nil, nil, err
		}
		for _, entry := range rows {
			if err := ctx.Err(); err != nil {
				return "", nil, nil, err
			}
			if !entry.IsDir() {
				continue
			}
			name := filepath.Join("worktrees", entry.Name())
			data, readErr := readGitWorktreeMetadata(ctx, root, filepath.Join(name, "gitdir"))
			if readErr != nil {
				continue
			}
			path := filepath.FromSlash(strings.TrimRight(string(data), "\r\n"))
			if filepath.IsAbs(path) && gitSamePath(path, filepath.Join(checkout, ".git")) {
				if match != "" {
					return "", nil, nil, errors.New("the Git has more than one registration for this folder")
				}
				match, pointer = name, data
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
	}
	if match == "" {
		return "", nil, nil, errors.New("the Git cannot confirm this worktree registration")
	}
	info, err := root.Lstat(match)
	if err != nil || !info.IsDir() {
		return "", nil, nil, errors.New("the worktree registration changed. Review it again")
	}
	if !missing {
		working, err := os.OpenRoot(checkout)
		if err != nil {
			return "", nil, nil, err
		}
		data, err := readGitWorktreeMetadata(ctx, working, ".git")
		working.Close()
		ref, ok := strings.CutPrefix(strings.TrimRight(string(data), "\r\n"), "gitdir: ")
		admin := filepath.FromSlash(ref)
		if err != nil || !ok || !filepath.IsAbs(admin) || !gitSamePath(admin, filepath.Join(common, match)) {
			return "", nil, nil, errors.New("the folder does not point back to this Git worktree registration")
		}
	}
	head, err := readGitWorktreeMetadata(ctx, root, filepath.Join(match, "HEAD"))
	if err != nil {
		return "", nil, nil, err
	}
	locked, err := readGitWorktreeMetadata(ctx, root, filepath.Join(match, "locked"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", nil, nil, err
	}
	return match, info, [][]byte{pointer, head, locked}, nil
}

func readGitWorktreeMetadata(ctx context.Context, root *os.Root, path string) ([]byte, error) {
	f, err := fileio.OpenRootRegular(ctx, root, path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, (64<<10)+1))
	if err != nil || len(data) > 64<<10 {
		return nil, fmt.Errorf("cannot read Git worktree registration %q", path)
	}
	return data, nil
}

func checkGitWorktreeClean(ctx context.Context, root, checkout, admin string) ([]string, error) {
	for _, state := range []string{"MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "BISECT_START", "rebase-apply", "rebase-merge", "sequencer", "index.lock"} {
		if _, err := os.Lstat(filepath.Join(admin, state)); !errors.Is(err, os.ErrNotExist) {
			return nil, errors.New("a Git operation is active. Finish it before removing this worktree")
		}
	}
	// Git remove can invoke `status` in the target. Refuse configured drivers
	// rather than trusting their output as evidence that files are clean.
	for _, dir := range []string{root, checkout} {
		drivers, err := gitNativeFilters(ctx, dir)
		if err != nil {
			return nil, err
		}
		if len(drivers) > 0 {
			return nil, errors.New("this repository uses Git filters. Crude cannot verify a clean removal without running them")
		}
	}
	config := []string{"core.ignoreStat=false", "core.untrackedCache=false", "status.showUntrackedFiles=all"}
	tracked, err := gitNative(ctx, checkout, nil, config, "ls-files", "-v", "-z")
	if err != nil {
		return nil, err
	}
	for entry := range strings.SplitSeq(string(tracked), "\x00") {
		if entry != "" && !strings.HasPrefix(entry, "H ") {
			return nil, errors.New("the Git does not check all tracked files. Use a standard checkout before removing it")
		}
	}
	status, err := gitNative(ctx, checkout, nil, config, "status", "--porcelain=v1", "-z", "--untracked-files=all", "--ignored=matching", "--ignore-submodules=none")
	if err != nil {
		return nil, err
	}
	if len(status) != 0 {
		return nil, errors.New("the worktree has changed, untracked, or ignored files. Keep those files before removing it")
	}
	return config, nil
}

func (p gitWorktreePlan) apply(ctx context.Context, in WorktreeSelection) error {
	if in.Action == WorktreePrune {
		return p.prune(in.Path)
	}
	args := []string{"worktree", string(in.Action), "--", in.Path}
	if in.Action == WorktreeMove {
		args = append(args, p.review.Destination)
	}
	if _, err := gitNative(ctx, p.root, nil, p.config, args...); err != nil {
		return fmt.Errorf("could not confirm the worktree action. Check Worktrees before trying again: %w", err)
	}
	rows, err := listGitWorktrees(ctx, p.root)
	if err == nil {
		original, destination := false, false
		for _, row := range rows {
			if in.Action == WorktreeMove && gitSamePath(row.Path, p.review.Destination) && !row.Prunable && row.Head == p.review.Worktree.Head && row.Branch == p.review.Worktree.Branch {
				destination = true
			}
			if !gitSamePath(row.Path, in.Path) {
				continue
			}
			if !row.Prunable && (in.Action == WorktreeLock && row.Locked || in.Action == WorktreeUnlock && !row.Locked) {
				return nil
			}
			original = true
		}
		if !original && (in.Action == WorktreeRemove || in.Action == WorktreeMove && destination) {
			return nil
		}
	}
	return errors.New("could not confirm the worktree action. Check Worktrees before trying again")
}

func (p gitWorktreePlan) prune(checkout string) error {
	// Git's prune command operates on every expired row, and `worktree remove`
	// would delete files if the checkout reappeared. Retire only this reviewed
	// registration by atomically moving its admin directory out of worktrees.
	// Keeping the metadata preserves the index, reflog, and stale pointer for
	// recovery. No checkout file is opened, moved, or deleted by this effect.
	root, err := os.OpenRoot(p.common)
	if err != nil {
		return err
	}
	defer root.Close()
	if _, err := os.Lstat(checkout); !errors.Is(err, os.ErrNotExist) {
		return ErrReviewStale
	}
	info, err := root.Lstat(p.admin)
	if err != nil || !os.SameFile(info, p.adminInfo) || !info.ModTime().Equal(p.adminInfo.ModTime()) {
		return ErrReviewStale
	}
	return root.Rename(p.admin, "crude-pruned-worktree-"+rand.Text())
}
