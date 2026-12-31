package gitrepo

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"crude/internal/network"
	"crude/workspace/localhistory"

	"crude/internal/gitplatform"
	"crude/text/textencoding"
	"crude/workspace/commandrun"
	"crude/workspace/fileio"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/storage/filesystem"
)

// Repository operations that stop for conflicts. Each has its own abort and
// continue commands; the snapshot names the one in progress.
const (
	OperationMerge      = "merge"
	OperationRebase     = "rebase"
	OperationCherryPick = "cherry-pick"
	OperationRevert     = "revert"
)

// SyncResult reports a pull or merge. Conflicts are a result, not an
// error: the repository is mid-merge and waits for resolution.
type SyncResult struct {
	Summary   string
	Conflicts []string
}

// ErrAuthentication marks a remote that asked for credentials. Crude never
// answers credential prompts; it explains how to configure them instead.
var ErrAuthentication = errors.New("the remote needs credentials Crude cannot supply interactively")

func (s *Snapshot) readOperation(repo *git.Repository) {
	store, ok := repo.Storer.(*filesystem.Storage)
	if !ok {
		return
	}
	// openGitRepository already resolved this checkout's private gitdir,
	// including for a linked worktree. Do not launch Git to resolve it again.
	dir := store.Filesystem().Root()
	exists := func(name string) bool {
		_, err := os.Stat(filepath.Join(dir, name))
		return err == nil
	}
	switch {
	case exists("rebase-merge") || exists("rebase-apply"):
		s.Operation = OperationRebase
	case exists("MERGE_HEAD"):
		s.Operation = OperationMerge
		if data, err := os.ReadFile(filepath.Join(dir, "MERGE_MSG")); err == nil {
			s.OperationDetail = strings.TrimSpace(strings.SplitN(string(data), "\n", 2)[0])
		}
	case exists("CHERRY_PICK_HEAD"):
		s.Operation = OperationCherryPick
	case exists("REVERT_HEAD"):
		s.Operation = OperationRevert
	}
}

func gitRemotes(repo *git.Repository) []string {
	cfg, err := repo.Config()
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(cfg.Remotes))
	for name := range cfg.Remotes {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// ConflictedPaths lists repository paths still marked as conflicted.
func (s Snapshot) ConflictedPaths() []string {
	var out []string
	for _, change := range s.Changes {
		if change.Area == AreaConflict {
			out = append(out, change.Path)
		}
	}
	return out
}

func (s *Service) lockRemote(ctx context.Context, op string) error {
	if s == nil {
		return errors.New("git service is unavailable")
	}
	select {
	case s.remote <- struct{}{}:
		if err := ctx.Err(); err != nil {
			s.unlockRemote()
			return fmt.Errorf("git %s stopped: %w", op, err)
		}
		return nil
	case <-ctx.Done():
		return fmt.Errorf("git %s stopped: %w", op, ctx.Err())
	}
}

func (s *Service) unlockRemote() { <-s.remote }

// runRemote waits for the remote lane, then runs a user-started command.
func (s *Service) runRemote(ctx context.Context, args ...string) (string, error) {
	if err := s.lockRemote(ctx, args[0]); err != nil {
		return "", err
	}
	defer s.unlockRemote()
	root, err := s.repositoryRoot()
	if err != nil {
		return "", err
	}
	return s.runRemoteAtRoot(ctx, root, args...)
}

// runRemoteAtRoot runs with the remote lane already held.
func (s *Service) runRemoteAtRoot(ctx context.Context, root string, args ...string) (string, error) {
	out, err := execRemoteAtRoot(ctx, root, nil, args...)
	if err == nil {
		s.autoFetchPaused.Store(false)
	}
	return out, err
}

func (s *Service) execRemote(ctx context.Context, env []string, args ...string) (string, error) {
	root, err := s.repositoryRoot()
	if err != nil {
		return "", err
	}
	return execRemoteAtRoot(ctx, root, env, args...)
}

func (s *Service) repositoryRoot() (string, error) {
	repo, root, err := s.open()
	if err != nil {
		return "", err
	}
	closeGitRepository(repo)
	return root, nil
}

// Credential prompts are disabled; a configured askpass or credential helper
// still works unless the background caller explicitly disables it.
func execRemoteAtRoot(ctx context.Context, root string, env []string, args ...string) (string, error) {
	return execRemoteInput(ctx, root, env, nil, args...)
}

func execRemoteInput(ctx context.Context, root string, env []string, input []byte, args ...string) (string, error) {
	defer observeGitRemote(args, time.Now())
	executable, err := exec.LookPath("git")
	if err != nil {
		return "", ErrNotInstalled
	}
	executable, err = filepath.Abs(executable)
	if err != nil {
		return "", err
	}
	out, err := commandrun.RunOwnedCommand(ctx, commandrun.OwnedCommand{
		Executable: executable, Arguments: append(gitplatform.Args(), args...), Directory: root, OutputLimit: 1 << 20, Input: input,
		Environment: append(append(network.RouteOf(ctx).Environ(), "GIT_TERMINAL_PROMPT=0", "GCM_INTERACTIVE=never"), env...),
	})
	text := strings.TrimSpace(string(out.Output))
	if out.Truncated {
		text += "\nGit output was shortened."
	}
	if err == nil {
		return text, nil
	}
	if unverified, ok := errors.AsType[*commandrun.CommandTreeUnverifiedError](err); ok {
		return text, gitRemoteFailure(args[0], strings.TrimSpace(unverified.Error()+"\n"+text))
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return text, fmt.Errorf("git %s stopped: %w", args[0], ctx.Err())
	}
	if gitNeedsCredentials(text) {
		return text, fmt.Errorf("%w: %s. Set up an SSH key in your agent or a credential helper (for GitHub: gh auth setup-git), then retry", ErrAuthentication, lastLine(text))
	}
	if text == "" {
		text = err.Error()
	}
	return text, gitRemoteFailure(args[0], text)
}

// ErrPushBehind marks a push that the remote rejected because the remote
// branch has commits that the local branch does not have.
var ErrPushBehind = errors.New("the remote branch has commits that the local branch does not have")

// gitRemoteError is a failed fetch, pull, push or merge. Its text crosses the
// core connection unchanged: the first paragraph says what failed, why and
// what to do next; Git's own output follows after a blank line as detail.
type gitRemoteError struct {
	text   string
	behind bool
}

func (e *gitRemoteError) Error() string { return e.text }

func (e *gitRemoteError) Is(target error) bool { return e.behind && target == ErrPushBehind }

func gitRemoteFailure(operation, output string) error {
	name := operation
	if name != "" {
		name = strings.ToUpper(name[:1]) + name[1:]
	}
	behind := operation == "push" && gitPushRejectedBehind(output)
	reason := ""
	switch {
	case behind:
		reason = "The remote branch has commits that your branch does not have. Pull, then push again."
	case strings.Contains(output, "[remote rejected]"):
		reason = "The remote refused it"
		if why := gitParenthesized(output, "[remote rejected]"); why != "" {
			reason += ": " + why
		}
		reason += "."
	case strings.Contains(output, "Please tell me who you are"):
		reason = "Git does not know your name. Set user.name and user.email in Git, then try again."
	default:
		if line := gitErrorLine(output); line != "" {
			reason = "Git reported: " + strings.TrimSuffix(line, ".") + "."
		}
	}
	text := strings.TrimSpace(name + " failed. " + reason)
	if output != "" {
		text += "\n\n" + output
	}
	return &gitRemoteError{text: text, behind: behind}
}

// gitPushRejectedBehind recognizes Git's non-fast-forward rejection, for
// example "! [rejected] main -> main (fetch first)".
func gitPushRejectedBehind(output string) bool {
	return strings.Contains(output, "Updates were rejected because") ||
		(strings.Contains(output, "[rejected]") && (strings.Contains(output, "fetch first") || strings.Contains(output, "non-fast-forward")))
}

// gitParenthesized returns the last parenthesized text on the first line
// that contains marker.
func gitParenthesized(output, marker string) string {
	for line := range strings.SplitSeq(output, "\n") {
		if !strings.Contains(line, marker) {
			continue
		}
		open, end := strings.LastIndex(line, "("), strings.LastIndex(line, ")")
		if open >= 0 && end > open {
			return strings.TrimSpace(line[open+1 : end])
		}
	}
	return ""
}

// gitErrorLine is Git's first "fatal:" or "error:" line without its prefix,
// or the last output line when Git printed neither.
func gitErrorLine(output string) string {
	for line := range strings.SplitSeq(output, "\n") {
		line = strings.TrimSpace(line)
		for _, prefix := range []string{"fatal:", "error:"} {
			if rest, ok := strings.CutPrefix(line, prefix); ok {
				return strings.TrimSpace(rest)
			}
		}
	}
	return lastLine(output)
}

func gitNeedsCredentials(output string) bool {
	lower := strings.ToLower(output)
	for _, marker := range []string{"terminal prompts disabled", "could not read username", "could not read password", "authentication failed", "permission denied (publickey", "host key verification failed"} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func lastLine(text string) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// FetchFullHistory downloads the missing ancestors of a shallow checkout.
// Git selects its configured upstream. The index and working files stay put.
func (s *Service) FetchFullHistory(ctx context.Context) error {
	_, err := s.runRemote(ctx, "fetch", "--unshallow")
	return err
}

// Fetch updates every remote-tracking branch and prunes deleted ones.
func (s *Service) Fetch(ctx context.Context) error {
	if err := s.lockRemote(ctx, "fetch"); err != nil {
		return err
	}
	defer s.unlockRemote()
	if err := s.lock(ctx); err != nil {
		return err
	}
	root, err := s.repositoryRoot()
	s.unlock()
	if err != nil {
		return err
	}
	// Git selects all configured remotes and locks ref updates itself. This
	// command does not change the index or the working tree.
	_, err = s.runRemoteAtRoot(ctx, root, "fetch", "--all", "--prune")
	return err
}

// Pull brings the commits of the upstream into the current branch, in the way
// of Preferences.Pull, whatever pull.rebase says. The result has the conflicts.
func (s *Service) Pull(ctx context.Context) (SyncResult, error) {
	args, err := s.Preferences().Pull.pullArgs()
	if err != nil {
		return SyncResult{}, err
	}
	return s.runGitSync(ctx, append([]string{"pull"}, args...)...)
}

// Merge merges ref into the current branch.
func (s *Service) Merge(ctx context.Context, ref string) (SyncResult, error) {
	return s.MergeWithStrategy(ctx, ref, "")
}

// MergeWithStrategy merges the selected revision without overriding any
// repository setting unless the user chose that integration strategy.
func (s *Service) MergeWithStrategy(ctx context.Context, ref string, strategy PullStrategy) (SyncResult, error) {
	if s == nil {
		return SyncResult{}, errors.New("git service is unavailable")
	}
	ref = strings.TrimSpace(ref)
	if ref == "" || strings.HasPrefix(ref, "-") {
		return SyncResult{}, errors.New("merge needs a branch name")
	}
	if strategy == PullRebase || strategy == PullRebaseStash {
		stash := "--no-autostash"
		if strategy == PullRebaseStash {
			stash = "--autostash"
		}
		result, err := s.runGitSync(ctx, "rebase", stash, "--", ref)
		if len(result.Conflicts) > 0 {
			result.Summary = "Rebase stopped with conflicts"
		}
		return result, err
	}
	flags := []string{"--no-edit"}
	if strategy != "" {
		var err error
		flags, err = strategy.mergeArgs()
		if err != nil {
			return SyncResult{}, err
		}
	}
	return s.runGitSync(ctx, append(append([]string{"merge"}, flags...), "--", ref)...)
}

func (s *Service) runGitSync(ctx context.Context, args ...string) (SyncResult, error) {
	if err := s.lockRemote(ctx, args[0]); err != nil {
		return SyncResult{}, err
	}
	defer s.unlockRemote()
	if err := s.lock(ctx); err != nil {
		return SyncResult{}, err
	}
	defer s.unlock()
	root, err := s.repositoryRoot()
	if err != nil {
		return SyncResult{}, err
	}
	out, err := s.runRemoteAtRoot(ctx, root, args...)
	return s.syncResult(ctx, out, err)
}

// syncResult turns a stopped merge into a conflict result and anything else
// into an error.
func (s *Service) syncResult(ctx context.Context, out string, err error) (SyncResult, error) {
	if err == nil {
		return SyncResult{Summary: lastLine(out)}, nil
	}
	conflicts, listErr := s.conflictedPaths(ctx)
	if listErr == nil && len(conflicts) > 0 {
		return SyncResult{Summary: "Merge stopped with conflicts", Conflicts: conflicts}, nil
	}
	return SyncResult{}, err
}

func (s *Service) conflictedPaths(ctx context.Context) ([]string, error) {
	repo, root, err := s.open()
	if err != nil {
		return nil, err
	}
	closeGitRepository(repo)
	out, err := exec.CommandContext(ctx, "git", append(gitplatform.Args(), "-C", root, "diff", "--name-only", "--diff-filter=U", "-z")...).Output()
	if err != nil {
		return nil, err
	}
	var paths []string
	for path := range strings.SplitSeq(string(out), "\x00") {
		if path != "" {
			paths = append(paths, path)
		}
	}
	return paths, nil
}

// Push publishes the current branch. A branch without an upstream is pushed
// to its only (or "origin") remote and tracked. Pushes are never forced.
func (s *Service) Push(ctx context.Context) error {
	if err := s.lockRemote(ctx, "push"); err != nil {
		return err
	}
	defer s.unlockRemote()
	plan, err := s.planPush(ctx)
	if err != nil {
		return err
	}
	_, err = s.runRemoteAtRoot(ctx, plan.root, plan.args...)
	if errors.Is(err, ErrPushBehind) && plan.upstream != "" {
		// Show how far behind the branch is, so Pull names the commits
		// that the push needs first.
		_, _ = s.runRemoteAtRoot(ctx, plan.root, "fetch", "--prune", plan.upstream)
	}
	return err
}

type gitPushPlan struct {
	root, branch, remote string
	upstream             string // the remote to fetch from, "" before the first push
	target               string // the remote branch, for example origin/main
	args                 []string
}

// planPush reads repository metadata under the gate. Git owns the actual
// ref updates; do not hold the gate while it runs a hook or talks to a remote.
func (s *Service) planPush(ctx context.Context) (gitPushPlan, error) {
	if err := s.lock(ctx); err != nil {
		return gitPushPlan{}, err
	}
	defer s.unlock()
	repo, root, err := s.open()
	if err != nil {
		return gitPushPlan{}, err
	}
	defer closeGitRepository(repo)
	var snapshot Snapshot
	upstream := snapshot.readHead(repo)
	if strings.HasPrefix(snapshot.Branch, "detached@") || snapshot.Branch == "No commits" {
		return gitPushPlan{}, errors.New("push needs a checked-out branch with commits")
	}
	if snapshot.Upstream != "" {
		return gitPushPlan{root: root, branch: snapshot.Branch, remote: upstream, upstream: upstream, target: snapshot.Upstream, args: []string{"push"}}, nil
	}
	remotes := gitRemotes(repo)
	remote := ""
	switch {
	case len(remotes) == 1:
		remote = remotes[0]
	case containsString(remotes, "origin"):
		remote = "origin"
	case len(remotes) == 0:
		return gitPushPlan{}, errors.New("this repository has no remote to push to")
	default:
		return gitPushPlan{}, fmt.Errorf("%s has no upstream and the repository has several remotes (%s); set one with git push -u <remote> %s", snapshot.Branch, strings.Join(remotes, ", "), snapshot.Branch)
	}
	return gitPushPlan{root: root, branch: snapshot.Branch, remote: remote, target: remote + "/" + snapshot.Branch,
		args: []string{"push", "--set-upstream", "--", remote, "refs/heads/" + snapshot.Branch}}, nil
}

func containsString(values []string, want string) bool {
	return slices.Contains(values, want)
}

// AbortOperation abandons the merge, rebase, cherry-pick or revert in
// progress and restores the branch as it was before it started.
func (s *Service) AbortOperation(ctx context.Context) error {
	if err := s.lockRemote(ctx, "abort"); err != nil {
		return err
	}
	defer s.unlockRemote()
	operation, err := s.operation(ctx)
	if err != nil {
		return err
	}
	if operation == "" {
		return errors.New("no merge is in progress")
	}
	if operation == OperationRebase {
		if handled, err := s.recoverRebasePlan(ctx, true); handled {
			return err
		}
	}
	return s.mutate(ctx, operation, "--abort")
}

// ContinueOperation completes the operation once every conflict is resolved,
// keeping Git's prepared message (no editor is opened).
func (s *Service) ContinueOperation(ctx context.Context) error {
	if err := s.lockRemote(ctx, "continue"); err != nil {
		return err
	}
	defer s.unlockRemote()
	operation, err := s.operation(ctx)
	if err != nil {
		return err
	}
	if operation == "" {
		return errors.New("no merge is in progress")
	}
	if operation == OperationRebase {
		if handled, err := s.recoverRebasePlan(ctx, false); handled {
			return err
		}
	}
	if err := s.lock(ctx); err != nil {
		return err
	}
	defer s.unlock()
	conflicts, err := s.conflictedPaths(ctx)
	if err != nil {
		return err
	}
	if len(conflicts) > 0 {
		return fmt.Errorf("%d file(s) still have conflicts: %s", len(conflicts), strings.Join(conflicts, ", "))
	}
	repo, root, err := s.open()
	if err != nil {
		return err
	}
	closeGitRepository(repo)
	args := []string{operation, "--continue"}
	if operation == OperationMerge {
		args = []string{"commit", "--no-edit"}
	}
	cmd := exec.CommandContext(ctx, "git", append(append(gitplatform.Args(), "-C", root), args...)...)
	cmd.Env = append(network.RouteOf(ctx).Environ(), "GIT_EDITOR=true")
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git %s: %s", strings.Join(args, " "), strings.TrimSpace(string(out)))
	}
	return nil
}

func (s *Service) operation(ctx context.Context) (string, error) {
	if s == nil {
		return "", errors.New("git service is unavailable")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	repo, _, err := s.open()
	if err != nil {
		return "", err
	}
	defer closeGitRepository(repo)
	var snapshot Snapshot
	snapshot.readOperation(repo)
	return snapshot.Operation, ctx.Err()
}

// ConflictFile reads and parses one conflicted working file.
func (s *Service) ConflictFile(ctx context.Context, path string) (ConflictFile, error) {
	if s == nil {
		return ConflictFile{}, errors.New("git service is unavailable")
	}
	if err := s.lock(ctx); err != nil {
		return ConflictFile{}, err
	}
	defer s.unlock()
	repo, root, err := s.open()
	if err != nil {
		return ConflictFile{}, err
	}
	closeGitRepository(repo)
	clean := cleanGitPaths([]string{path})
	if len(clean) != 1 || strings.HasPrefix(clean[0], "../") {
		return ConflictFile{}, fmt.Errorf("%q is not a repository path", path)
	}
	conflicts, err := s.conflictedPaths(ctx)
	if err != nil {
		return ConflictFile{}, err
	}
	if !containsString(conflicts, clean[0]) {
		return ConflictFile{}, fmt.Errorf("%s is not conflicted", clean[0])
	}
	absolute := filepath.Join(root, filepath.FromSlash(clean[0]))
	data, err := fileio.ReadFileSharedDelete(absolute)
	if err != nil {
		return ConflictFile{}, err
	}
	text, encoding, err := textencoding.DecodeText(data)
	if err != nil || fileio.IsBinary(data) {
		return ConflictFile{}, fmt.Errorf("%s is not readable text; open it with the correct encoding before resolving conflicts", clean[0])
	}
	segments, err := ParseConflicts(string(text))
	if err != nil {
		return ConflictFile{}, fmt.Errorf("%s: %w", clean[0], err)
	}
	return ConflictFile{Path: clean[0], AbsolutePath: absolute, Fingerprint: gitContentFingerprint(string(data)), Encoding: encoding, Segments: segments}, nil
}

// ResolveConflict verifies the reviewed conflict, records a safety snapshot,
// and writes and stages its resolution.
func (s *Service) ResolveConflict(ctx context.Context, store *localhistory.Store, path, fingerprint string, choices []ConflictChoice) (string, error) {
	if store == nil || s == nil {
		return "", errors.New("resolving conflicts requires the repository and the Local History recovery store")
	}
	file, err := s.ConflictFile(ctx, path)
	if err != nil {
		return "", err
	}
	if file.Fingerprint != fingerprint {
		return "", ErrReviewStale
	}
	resolved, err := ResolveConflicts(file.Segments, choices)
	if err != nil {
		return "", err
	}
	encoded, err := textencoding.EncodeText([]byte(resolved), file.Encoding)
	if err != nil {
		return "", err
	}
	unlock, err := fileio.LockMutationContext(ctx)
	if err != nil {
		return "", err
	}
	defer unlock()
	if err := s.lock(ctx); err != nil {
		return "", err
	}
	defer s.unlock()
	verify := func() error {
		data, err := fileio.ReadFileSharedDelete(file.AbsolutePath)
		if err != nil {
			return err
		}
		if gitContentFingerprint(string(data)) != fingerprint {
			return ErrReviewStale
		}
		return nil
	}
	if err := verify(); err != nil {
		return "", err
	}
	safety, err := captureGitRecovery(ctx, store, file.AbsolutePath, "Before resolving Git conflict: "+file.Path)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(file.AbsolutePath)
	if err != nil {
		return safety.ID, err
	}
	if err := fileio.WriteAtomicChecked(file.AbsolutePath, encoded, info.Mode().Perm(), verify); err != nil {
		return safety.ID, err
	}
	return safety.ID, s.run(ctx, "add", "--", file.Path)
}
