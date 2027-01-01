package gitrepo

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"crude/internal/gitplatform"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/plumbing"
)

// ChangeArea identifies the source-control section that owns a change.
type ChangeArea uint8

// Change areas identify the status section and the versions a review compares.
const (
	AreaConflict ChangeArea = iota
	AreaStaged
	AreaWorking
	AreaUntracked
)

// Change is presentation-neutral status for one repository path. A file
// with staged and unstaged edits appears twice, once in each area, matching
// the source-control model used by mature IDEs.
type Change struct {
	Path         string
	AbsolutePath string
	Area         ChangeArea
	Code         string
	Description  string
	// Revision identifies the bytes a comparison of this change shows: the
	// modes and objects Git reported and the working file's size and time.
	// Equal revisions mean equal comparisons, so a reader reuses what it
	// prepared. A file still being written never repeats its revision. Empty
	// when the read did not ask for it.
	Revision string
}

// CommitSummary is compact history data for the source-control sidebar.
type CommitSummary struct {
	Hash      string
	ShortHash string
	Subject   string
	Author    string
	When      time.Time
}

// BranchSummary is one branch, local or remote-tracking.
type BranchSummary struct {
	Name    string
	Tip     string
	Current bool
	Remote  bool
	// Upstream is the branch that a local branch follows, such as
	// origin/main, or empty.
	Upstream string
	// Recent is 1 for the branch that was checked out before the current one,
	// 2 for the one before that, and so on. Zero is not recent.
	Recent int
}

// Snapshot is an immutable source-control projection.
type Snapshot struct {
	// SourceID identifies the service lifetime; Sequence orders successful reads
	// from that source, including reads of a workspace without a repository.
	SourceID       string
	Sequence       uint64
	RepositoryRoot string
	Branch         string
	Upstream       string
	Head           string
	Ahead          int
	Behind         int
	Detached       bool
	Shallow        bool
	Changes        []Change
	RecentCommits  []CommitSummary
	Branches       []BranchSummary
	Remotes        []string
	// Operation is the merge, rebase, cherry-pick or revert waiting for
	// conflict resolution; OperationDetail is Git's description of it.
	Operation       string
	OperationDetail string
}

// Service owns repository reads and mutations for one workspace. The TUI
// displays snapshots and emits intents; it never shells out to Git itself.
type Service struct {
	root      string
	exact     bool
	worktrees sync.Map // canonical worktree root to *Service
	gate      chan struct{}
	// sourceID is stable for this service; sequence is protected by gate.
	sourceID string
	sequence uint64
	// Under gate: only commit objects are immutable. Status, refs and
	// in-progress operations must still be read on every snapshot. History
	// is reused by HEAD and the shallow boundary.
	historyHead    string
	historyShallow []plumbing.Hash
	history        []CommitSummary
	// remote serializes network operations separately from repository access.
	// Commands that need both lanes acquire remote before gate.
	remote chan struct{}
	// autoFetchPaused stops background fetches after a credential failure
	// until a remote operation the user started succeeds.
	autoFetchPaused atomic.Bool
	// preferences are shared with the services of the repositories inside
	// (exactRepository).
	preferences *preferences
	// reviewIndex reuses the decoded index while its file is unchanged.
	reviewIndex gitReviewIndex
}

// New creates a repository service rooted at a workspace path.
func New(root string) *Service {
	return &Service{root: root, gate: make(chan struct{}, 1), remote: make(chan struct{}, 1), sourceID: rand.Text(), preferences: newPreferences()}
}

// The repository lane waits only as long as the caller's context allows.
func (s *Service) lock(ctx context.Context) error {
	if s == nil {
		return errors.New("git service is unavailable")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case s.gate <- struct{}{}:
		if err := ctx.Err(); err != nil {
			s.unlock()
			return err
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Service) unlock() { <-s.gate }

// Snapshot reads status, branch, and recent history without mutating the repo.
func (s *Service) Snapshot(ctx context.Context) (Snapshot, error) {
	return s.SnapshotWithReadTimeout(ctx, 0)
}

// SnapshotWithReadTimeout bounds the repository read, excluding the wait for
// the repository lane. The caller's context still governs both phases. A
// nonpositive read timeout leaves the caller's context unchanged.
func (s *Service) SnapshotWithReadTimeout(ctx context.Context, readTimeout time.Duration) (Snapshot, error) {
	if err := s.lock(ctx); err != nil {
		return Snapshot{}, err
	}
	defer s.unlock()
	if readTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, readTimeout)
		defer cancel()
	}

	repo, root, err := s.open()
	if err != nil {
		// A plain directory is a valid workspace. Absence of a repository is
		// the empty source-control state, not an operational failure/modal.
		if errors.Is(err, git.ErrRepositoryNotExists) {
			return s.sequenceSnapshot(Snapshot{}), nil
		}
		return Snapshot{}, err
	}
	defer closeGitRepository(repo)
	snapshot := Snapshot{RepositoryRoot: root}
	status, evidence, err := readGitStatusEvidence(ctx, root, &snapshot, true)
	if err != nil {
		return Snapshot{}, err
	}

	snapshot.Changes = projectGitChanges(root, status)
	stampGitChanges(root, snapshot.Changes, evidence)
	if shallow, err := repo.Storer.Shallow(); err == nil {
		snapshot.Shallow = len(shallow) > 0
		if !slices.Equal(s.historyShallow, shallow) {
			s.historyHead, s.history, s.historyShallow = "", nil, shallow
		}
	}
	snapshot.RecentCommits = s.recentCommits(ctx, repo, root, snapshot.Head)
	snapshot.Branches = gitBranches(repo, snapshot.Branch)
	snapshot.Remotes = gitRemotes(repo)
	snapshot.readOperation(repo)
	if err := ctx.Err(); err != nil {
		return Snapshot{}, err
	}
	return s.sequenceSnapshot(snapshot), nil
}

// sequenceSnapshot tags a successful read while the repository gate is held.
func (s *Service) sequenceSnapshot(snapshot Snapshot) Snapshot {
	s.sequence++
	snapshot.SourceID, snapshot.Sequence = s.sourceID, s.sequence
	return snapshot
}

// closeGitRepository releases go-git's retained object and packfile handles.
// Windows refuses to delete or replace files a leaked handle still holds.
func closeGitRepository(repo *git.Repository) {
	if repo == nil {
		return
	}
	if closer, ok := repo.Storer.(io.Closer); ok {
		_ = closer.Close()
	}
}

// open returns a repository the caller must release with closeGitRepository.
func (s *Service) open() (*git.Repository, string, error) {
	root := s.root
	if root == "" {
		root = "."
	}
	repo, err := openGitRepository(root)
	if err != nil {
		return nil, "", fmt.Errorf("open Git repository: %w", err)
	}
	wt, err := repo.Worktree()
	if err != nil {
		return nil, "", fmt.Errorf("open Git worktree: %w", err)
	}
	repoRoot := filepath.Clean(wt.Filesystem.Root())
	if abs, absErr := filepath.Abs(repoRoot); absErr == nil {
		repoRoot = abs
	}
	if s.exact && repoRoot != root {
		closeGitRepository(repo)
		return nil, "", git.ErrRepositoryNotExists
	}
	return repo, repoRoot, nil
}

func (s *Service) run(ctx context.Context, args ...string) error {
	return s.runInput(ctx, nil, args...)
}

func (s *Service) runInput(ctx context.Context, input io.Reader, args ...string) error {
	repo, root, err := s.open()
	if err != nil {
		return err
	}
	closeGitRepository(repo)
	defer observeGit(args, time.Now())
	cmdArgs := append(append(gitplatform.Args(), "-C", root), args...)
	cmd := exec.CommandContext(ctx, "git", cmdArgs...)
	cmd.Stdin = input
	out, err := cmd.CombinedOutput()
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return ErrNotInstalled
		}
		detail := strings.TrimSpace(string(out))
		if detail == "" {
			detail = err.Error()
		}
		return fmt.Errorf("git %s: %s", strings.Join(args, " "), detail)
	}
	return nil
}

// Stage adds the provided repository-relative paths to the index.
func (s *Service) Stage(ctx context.Context, paths ...string) error {
	return s.mutatePaths(ctx, "add", paths)
}

// StageAll stages tracked, untracked, and deleted files.
func (s *Service) StageAll(ctx context.Context) error {
	return s.mutate(ctx, "add", "-A")
}

// Unstage restores the provided paths in the index while preserving working
// tree edits. A path-limited reset also works before the first commit.
func (s *Service) Unstage(ctx context.Context, paths ...string) error {
	return s.mutatePaths(ctx, "reset", paths)
}

// UnstageAll resets the complete index to HEAD while preserving files.
func (s *Service) UnstageAll(ctx context.Context) error {
	return s.mutate(ctx, "reset")
}

// Discard restores tracked working-tree changes for paths. Untracked files are
// deliberately not deleted by this operation.
func (s *Service) Discard(ctx context.Context, paths ...string) error {
	clean := cleanGitPaths(paths)
	if len(clean) == 0 {
		return nil
	}
	return s.mutate(ctx, append([]string{"restore", "--worktree", "--"}, clean...)...)
}

// Commit creates one commit from the current index.
func (s *Service) Commit(ctx context.Context, message string) error {
	message = strings.TrimSpace(message)
	if message == "" {
		return errors.New("commit message is empty")
	}
	args, err := CommitOptions{SignOff: s.Preferences().SignOff}.arguments(message)
	if err != nil {
		return err
	}
	return s.mutate(ctx, args...)
}

// Checkout switches to an existing local branch, or creates and switches to
// a local tracking branch when given a remote-tracking name (origin/foo).
// This is the go-git equivalent of `git switch <branch>`: passing "origin/x"
// creates local "x" tracking "origin/x", while passing plain "x" switches to
// the existing local branch.
func (s *Service) Checkout(ctx context.Context, branch string) error {
	branch = strings.TrimSpace(branch)
	if branch == "" {
		return errors.New("branch is empty")
	}
	// Native push reads HEAD itself to honor push.default and remote config.
	// Serialize switching HEAD against it without making status wait for push.
	if err := s.lockRemote(ctx, "switch"); err != nil {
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
	if _, err := gitStdout(ctx, root, nil, "show-ref", "--verify", "--quiet", "refs/heads/"+branch); err == nil {
		return s.run(ctx, "switch", "--no-guess", "--", branch)
	}
	if strings.Contains(branch, "/") && !strings.HasPrefix(branch, "-") {
		if _, err := gitStdout(ctx, root, nil, "show-ref", "--verify", "--quiet", "refs/remotes/"+branch); err == nil {
			return s.run(ctx, "switch", "-c", shortRemoteBranch(branch), "--track", "--", "refs/remotes/"+branch)
		}
	}
	return s.run(ctx, "switch", "--", branch)
}

// shortRemoteBranch strips the remote prefix ("origin/foo" -> "foo"). A
// nested branch name keeps everything after the first slash ("origin/a/b" ->
// "a/b"): only the first component is the remote name, matching `git switch
// <guess>` DWIM behavior.
func shortRemoteBranch(branch string) string {
	if index := strings.Index(branch, "/"); index >= 0 && index+1 < len(branch) {
		return branch[index+1:]
	}
	return branch
}

func (s *Service) mutate(ctx context.Context, args ...string) error {
	if s == nil {
		return errors.New("git service is unavailable")
	}
	if err := s.lock(ctx); err != nil {
		return err
	}
	defer s.unlock()
	return s.run(ctx, args...)
}

// readHead fills the branch identity and returns a fetchable upstream remote.
func (s *Snapshot) readHead(repo *git.Repository) string {
	head, err := repo.Head()
	if err != nil {
		s.Branch = "No commits"
		return ""
	}
	s.Head = head.Hash().String()
	if head.Name().IsBranch() {
		s.Branch = head.Name().Short()
	} else {
		s.Branch = "detached@" + shortGitHash(s.Head)
	}

	cfg, err := repo.Config()
	if err != nil || !head.Name().IsBranch() {
		return ""
	}
	branch := cfg.Branches[s.Branch]
	s.Upstream = branchUpstream(branch)
	if s.Upstream == "" || branch.Remote == "" || branch.Remote == "." {
		return ""
	}
	if strings.HasPrefix(branch.Remote, "-") {
		return ""
	}
	return branch.Remote
}

// branchUpstream names the branch that a configured local branch follows.
func branchUpstream(branch *config.Branch) string {
	switch {
	case branch == nil || branch.Merge == "":
		return ""
	case branch.Remote == "" || branch.Remote == ".":
		return branch.Merge.Short()
	}
	return branch.Remote + "/" + branch.Merge.Short()
}

func projectGitChanges(root string, status git.Status) []Change {
	paths := make([]string, 0, len(status))
	for path := range status {
		paths = append(paths, path)
	}
	sort.Strings(paths)

	changes := make([]Change, 0, len(paths)*2)
	for _, path := range paths {
		file := status[path]
		abs := filepath.Join(root, filepath.FromSlash(path))
		if file.Staging == git.UpdatedButUnmerged || file.Worktree == git.UpdatedButUnmerged {
			changes = append(changes, newGitChange(path, abs, AreaConflict, git.UpdatedButUnmerged))
			continue
		}
		if file.Staging != git.Unmodified && file.Staging != git.Untracked {
			changes = append(changes, newGitChange(path, abs, AreaStaged, file.Staging))
		}
		switch file.Worktree {
		case git.Unmodified:
		case git.Untracked:
			changes = append(changes, newGitChange(path, abs, AreaUntracked, file.Worktree))
		default:
			changes = append(changes, newGitChange(path, abs, AreaWorking, file.Worktree))
		}
	}
	sort.SliceStable(changes, func(i, j int) bool {
		if changes[i].Area != changes[j].Area {
			return changes[i].Area < changes[j].Area
		}
		return changes[i].Path < changes[j].Path
	})
	return changes
}

func newGitChange(path, absolute string, area ChangeArea, status git.StatusCode) Change {
	code, description := gitStatusText(status)
	return Change{
		Path:         filepath.ToSlash(path),
		AbsolutePath: absolute,
		Area:         area,
		Code:         code,
		Description:  description,
	}
}

func gitStatusText(status git.StatusCode) (string, string) {
	switch status {
	case git.Added:
		return "A", "Added"
	case git.Deleted:
		return "D", "Deleted"
	case git.Renamed:
		return "R", "Renamed"
	case git.Copied:
		return "C", "Copied"
	case git.Untracked:
		return "U", "Untracked"
	case git.UpdatedButUnmerged:
		return "!", "Conflict"
	default:
		return "M", "Modified"
	}
}

func (s *Service) recentCommits(ctx context.Context, repo *git.Repository, root, head string) []CommitSummary {
	if head == "" {
		return nil
	}
	if head == s.historyHead {
		return slices.Clone(s.history)
	}
	const limit = 8
	if len(s.historyShallow) > 0 {
		// Git stops at the recorded shallow boundaries. go-git's committer
		// time walk can instead fail when it tries to load a missing parent.
		entries, _, err := gitLogRead(ctx, root, limit, head, "--")
		if err != nil {
			return nil
		}
		recent := make([]CommitSummary, len(entries))
		for i, entry := range entries {
			recent[i] = entry.CommitSummary
		}
		s.historyHead, s.history = head, recent
		return slices.Clone(recent)
	}
	iter, err := repo.Log(&git.LogOptions{From: plumbing.NewHash(head), Order: git.LogOrderCommitterTime})
	if err != nil {
		return nil
	}
	defer iter.Close()
	out := make([]CommitSummary, 0, limit)
	for len(out) < limit {
		commit, err := iter.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			// A shallow fetch or object read can leave a partial walk.
			// Display what was read, but retry even if HEAD does not move.
			return out
		}
		subject := strings.TrimSpace(strings.SplitN(commit.Message, "\n", 2)[0])
		hash := commit.Hash.String()
		out = append(out, CommitSummary{
			Hash: hash, ShortHash: shortGitHash(hash), Subject: strings.Clone(subject),
			Author: commit.Author.Name, When: commit.Author.When,
		})
	}
	s.historyHead, s.history = head, out
	return slices.Clone(out)
}

// gitBranches lists local branches first (current pinned top), then
// remote-tracking branches (origin/foo, excluding the symbolic HEAD aliases
// like origin/HEAD). Symbolic HEAD refs are skipped: they duplicate the
// branch they point at and `git switch` rejects them as checkout targets.
func gitBranches(repo *git.Repository, current string) []BranchSummary {
	iter, err := repo.References()
	if err != nil {
		return nil
	}
	defer iter.Close()
	var follows map[string]*config.Branch
	if cfg, err := repo.Config(); err == nil {
		follows = cfg.Branches
	}
	var local, remote []BranchSummary
	_ = iter.ForEach(func(ref *plumbing.Reference) error {
		name := ref.Name()
		switch {
		case name.IsBranch():
			short := name.Short()
			local = append(local, BranchSummary{Name: short, Tip: ref.Hash().String(), Current: short == current, Upstream: branchUpstream(follows[short])})
		case name.IsRemote():
			short := strings.TrimPrefix(string(name), "refs/remotes/")
			// Skip symbolic HEAD aliases ("origin/HEAD -> origin/main").
			if short == "HEAD" || strings.HasSuffix(short, "/HEAD") {
				return nil
			}
			// References already yields unresolved refs. Looking each name up
			// again rescans packed-refs once per tracking branch.
			if ref.Type() == plumbing.SymbolicReference {
				return nil
			}
			remote = append(remote, BranchSummary{Name: short, Tip: ref.Hash().String(), Remote: true})
		}
		return nil
	})
	sort.Slice(local, func(i, j int) bool {
		if local[i].Current != local[j].Current {
			return local[i].Current
		}
		return local[i].Name < local[j].Name
	})
	sort.Slice(remote, func(i, j int) bool { return remote[i].Name < remote[j].Name })
	markRecentBranches(repo, local)
	return append(local, remote...)
}

func shortGitHash(hash string) string {
	if len(hash) > 8 {
		return hash[:8]
	}
	return hash
}
