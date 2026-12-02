package workspace

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"strconv"
	"strings"
	"unicode"

	"crude/internal/gitplatform"

	"github.com/go-git/go-git/v5/plumbing"
)

// GitRemote describes the first effective fetch and push URLs for a named remote.
// HTTP(S) URL credentials and passwords in other URL user info are omitted.
type GitRemote struct {
	Name     string
	FetchURL string
	PushURL  string
}

// GitPullStrategy selects how PullRemote integrates the selected branch.
type GitPullStrategy string

const (
	// GitPullMerge integrates by merging, or by fast-forward when possible.
	GitPullMerge GitPullStrategy = "merge"
	// GitPullRebase replays local commits on top of the selected remote branch.
	GitPullRebase GitPullStrategy = "rebase"
	// GitPullFastForward refuses to integrate divergent branches.
	GitPullFastForward GitPullStrategy = "ff-only"
	// GitMergeAlways records a merge commit even for a fast-forward.
	GitMergeAlways GitPullStrategy = "no-ff"
	// GitMergeSquash stages the combined changes without creating a merge commit.
	GitMergeSquash GitPullStrategy = "squash"
	// GitMergeReview stops before committing, including for a fast-forward.
	GitMergeReview GitPullStrategy = "no-commit"
	// GitPullMergeStash temporarily stashes tracked edits during a merge update.
	GitPullMergeStash GitPullStrategy = "merge-autostash"
	// GitPullRebaseStash temporarily stashes tracked edits during a rebase update.
	GitPullRebaseStash GitPullStrategy = "rebase-autostash"
)

// AutoStash reports whether the reviewed update saves local tracked changes.
func (s GitPullStrategy) AutoStash() bool { return s == GitPullMergeStash || s == GitPullRebaseStash }

func (s GitPullStrategy) mergeArgs() ([]string, error) {
	switch s {
	case GitPullMerge:
		return []string{"--ff", "--no-squash", "--commit", "--no-edit"}, nil
	case GitPullFastForward:
		return []string{"--ff-only", "--no-squash", "--commit"}, nil
	case GitMergeAlways:
		return []string{"--no-ff", "--no-squash", "--commit", "--no-edit"}, nil
	case GitMergeSquash:
		return []string{"--ff", "--squash", "--no-commit"}, nil
	case GitMergeReview:
		return []string{"--no-ff", "--no-squash", "--no-commit"}, nil
	default:
		return nil, errors.New("choose how to merge the selected branch")
	}
}

// GitPushPreview identifies one non-forced push. Branch is the destination short
// name; Head is the exact commit to publish. It does not check the remote's refs.
type GitPushPreview struct {
	Remote      string
	Branch      string
	LocalBranch string
	Head        string
	PushURL     string
	SetUpstream bool
	Lease       string // exact reviewed remote object; empty means ordinary push
	Token       string
}

// ErrGitPushPreviewStale means the requested push no longer matches its preview.
var ErrGitPushPreviewStale = errors.New("Push was not run. Review the latest branch and remote, then try again")

func validGitRemoteName(name string) bool {
	return !strings.HasPrefix(name, "-") && !strings.ContainsFunc(name, unicode.IsControl) &&
		plumbing.ReferenceName("refs/remotes/"+name+"/HEAD").Validate() == nil
}

func gitRemoteBranchRef(branch string) (plumbing.ReferenceName, error) {
	ref := plumbing.NewBranchReferenceName(branch)
	if branch == "HEAD" || strings.ContainsFunc(branch, unicode.IsControl) || ref.Validate() != nil {
		return "", errors.New("enter a valid branch name")
	}
	return ref, nil
}

// Remotes lists the repository's named remotes in Git's order.
func (s *GitService) Remotes(ctx context.Context) ([]GitRemote, error) {
	if err := s.lock(ctx); err != nil {
		return nil, err
	}
	defer s.unlock()
	root, err := s.repositoryRoot()
	if err != nil {
		return nil, err
	}
	names, err := gitRemoteNamesAt(ctx, root)
	if err != nil {
		return nil, err
	}
	remotes := make([]GitRemote, 0, len(names))
	for _, name := range names {
		remote, err := gitRemoteDetailsAt(ctx, root, name)
		if err != nil {
			return nil, err
		}
		remotes = append(remotes, remote)
	}
	return remotes, nil
}

// Remote reads the selected remote's details without contacting it.
func (s *GitService) Remote(ctx context.Context, name string) (GitRemote, error) {
	if err := s.lock(ctx); err != nil {
		return GitRemote{}, err
	}
	defer s.unlock()
	root, err := s.repositoryRoot()
	if err != nil {
		return GitRemote{}, err
	}
	if err := requireGitRemote(ctx, root, name); err != nil {
		return GitRemote{}, err
	}
	return gitRemoteDetailsAt(ctx, root, name)
}

func gitRemoteNamesAt(ctx context.Context, root string) ([]string, error) {
	out, err := execRemoteAtRoot(ctx, root, nil, "remote")
	if err != nil || out == "" {
		return nil, err
	}
	return strings.Split(out, "\n"), nil
}

func requireGitRemote(ctx context.Context, root, name string) error {
	if !validGitRemoteName(name) {
		return errors.New("choose a valid remote name")
	}
	names, err := gitRemoteNamesAt(ctx, root)
	if err != nil {
		return err
	}
	if !containsString(names, name) {
		return errors.New("this Git remote is not configured. Choose a remote from this repository")
	}
	return nil
}

func gitRemoteDetailsAt(ctx context.Context, root, name string) (GitRemote, error) {
	fetch, err := execRemoteAtRoot(ctx, root, nil, "remote", "get-url", "--", name)
	if err != nil {
		return GitRemote{}, err
	}
	push, err := execRemoteAtRoot(ctx, root, nil, "remote", "get-url", "--push", "--", name)
	if err != nil {
		return GitRemote{}, err
	}
	return GitRemote{Name: name, FetchURL: gitVisibleRemoteURL(fetch), PushURL: gitVisibleRemoteURL(push)}, nil
}

func gitVisibleRemoteURL(raw string) string {
	// Restrict URL parsing to scheme URLs; local paths and SCP syntax must
	// keep their original spelling.
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil {
			return "Invalid remote URL"
		}
		if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.User != nil {
			u.RawQuery = ""
			u.ForceQuery = false
			u.Fragment = ""
			u.RawFragment = ""
			if u.User != nil {
				if strings.EqualFold(u.Scheme, "http") || strings.EqualFold(u.Scheme, "https") {
					u.User = nil
				} else {
					u.User = url.User(u.User.Username())
				}
			}
			return u.String()
		}
	}
	return raw
}

// AddRemote saves a new named remote without fetching it.
func (s *GitService) AddRemote(ctx context.Context, name, remoteURL string) error {
	return s.changeGitRemote(ctx, "add", name, remoteURL)
}

// EditRemote changes the selected remote's first fetch URL. An independently
// configured push URL is left unchanged.
func (s *GitService) EditRemote(ctx context.Context, name, remoteURL string) error {
	return s.changeGitRemote(ctx, "set-url", name, remoteURL)
}

// RemoveRemote removes the selected remote and its remote-tracking branches
// from this repository. It does not change the remote repository.
func (s *GitService) RemoveRemote(ctx context.Context, name string) error {
	return s.changeGitRemote(ctx, "remove", name, "")
}

func (s *GitService) changeGitRemote(ctx context.Context, action, name, remoteURL string) error {
	if !validGitRemoteName(name) {
		return errors.New("enter a valid remote name")
	}
	args := []string{"remote", action, "--", name}
	if action != "remove" {
		if strings.TrimSpace(remoteURL) == "" || strings.TrimSpace(remoteURL) != remoteURL || strings.ContainsFunc(remoteURL, unicode.IsControl) {
			return errors.New("enter a valid remote URL or path")
		}
		args = append(args, remoteURL)
	}
	if err := s.lockRemote(ctx, "remote"); err != nil {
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
	if action != "add" {
		if err := requireGitRemote(ctx, root, name); err != nil {
			return err
		}
	}
	_, err = execRemoteAtRoot(ctx, root, nil, args...)
	return err
}

func (s *GitService) selectedGitRemoteRoot(ctx context.Context, remote string) (string, error) {
	root, err := s.repositoryRoot()
	if err != nil {
		return "", err
	}
	if err := requireGitRemote(ctx, root, remote); err != nil {
		return "", err
	}
	// Fetch interprets a same-named remote group before a named remote. A
	// group can fetch other remotes or recursively invoke itself.
	cmd := exec.CommandContext(ctx, "git", append(gitplatform.Args(), "-C", root, "config", "--get-all", "remotes."+remote)...)
	if err := cmd.Run(); err == nil {
		return "", errors.New("this name also identifies a Git remote group. Choose a remote with a unique name")
	} else if ctx.Err() != nil {
		return "", ctx.Err()
	} else if exit, ok := errors.AsType[*exec.ExitError](err); !ok || exit.ExitCode() != 1 {
		return "", fmt.Errorf("could not check Git remote groups: %w", err)
	}
	return root, nil
}

// FetchRemote fetches and prunes only the selected remote. The repository lane
// remains free during the transfer, as in Fetch.
func (s *GitService) FetchRemote(ctx context.Context, remote string) error {
	if err := s.lockRemote(ctx, "fetch"); err != nil {
		return err
	}
	defer s.unlockRemote()
	if err := s.lock(ctx); err != nil {
		return err
	}
	root, err := s.selectedGitRemoteRoot(ctx, remote)
	s.unlock()
	if err != nil {
		return err
	}
	_, err = s.runRemoteAtRoot(ctx, root, "fetch", "--no-all", "--prune", "--", remote)
	return err
}

// PullRemote integrates the selected remote branch into the checked-out branch
// without changing its upstream.
func (s *GitService) PullRemote(ctx context.Context, remote, branch string, strategy GitPullStrategy) (GitSyncResult, error) {
	ref, err := gitRemoteBranchRef(branch)
	if err != nil {
		return GitSyncResult{}, err
	}
	args := []string{"pull", "--no-all"}
	auto := strategy.AutoStash()
	if auto {
		args = append(args, "--autostash")
		if strategy == GitPullRebaseStash {
			strategy = GitPullRebase
		} else {
			strategy = GitPullMerge
		}
	}
	if strategy == GitPullRebase {
		args = append(args, "--rebase", "--ff")
	} else {
		flags, err := strategy.mergeArgs()
		if err != nil {
			return GitSyncResult{}, err
		}
		args = append(args, "--no-rebase")
		args = append(args, flags...)
	}
	if err := s.lockRemote(ctx, "pull"); err != nil {
		return GitSyncResult{}, err
	}
	defer s.unlockRemote()
	if err := s.lock(ctx); err != nil {
		return GitSyncResult{}, err
	}
	defer s.unlock()
	root, err := s.selectedGitRemoteRoot(ctx, remote)
	if err != nil {
		return GitSyncResult{}, err
	}
	out, err := s.runRemoteAtRoot(ctx, root, append(args, "--", remote, ref.String())...)
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return GitSyncResult{}, err
	}
	result, err := s.syncResult(ctx, out, err)
	if auto && err == nil && len(result.Conflicts) == 0 {
		result.Conflicts, err = s.conflictedPaths(ctx)
		if err != nil {
			return result, fmt.Errorf("check the worktree. The update finished, but Git could not check restored changes: %w", err)
		}
	}
	if len(result.Conflicts) > 0 && strategy == GitPullRebase {
		result.Summary = "Rebase stopped with conflicts"
	}
	return result, err
}

// PreviewPush reads the current branch, commit, and selected push destination.
// It does not contact the remote or change repository state.
func (s *GitService) PreviewPush(ctx context.Context, remote, branch string, setUpstream bool) (GitPushPreview, error) {
	preview, _, err := s.previewGitPush(ctx, remote, branch, setUpstream)
	return preview, err
}

func (s *GitService) previewGitPush(ctx context.Context, remote, branch string, setUpstream bool) (GitPushPreview, string, error) {
	if _, err := gitRemoteBranchRef(branch); err != nil {
		return GitPushPreview{}, "", err
	}
	if err := s.lock(ctx); err != nil {
		return GitPushPreview{}, "", err
	}
	defer s.unlock()
	repo, root, err := s.open()
	if err != nil {
		return GitPushPreview{}, "", err
	}
	defer closeGitRepository(repo)
	head, err := repo.Head()
	if err != nil || !head.Name().IsBranch() {
		return GitPushPreview{}, "", errors.New("check out a branch with commits before you push")
	}
	if err := requireGitRemote(ctx, root, remote); err != nil {
		return GitPushPreview{}, "", err
	}
	pushURL, err := execRemoteAtRoot(ctx, root, nil, "remote", "get-url", "--push", "--all", "--", remote)
	if err != nil {
		return GitPushPreview{}, "", err
	}
	if pushURL == "" || strings.ContainsFunc(pushURL, unicode.IsControl) {
		return GitPushPreview{}, "", errors.New("this remote does not have one usable push URL. Choose another remote")
	}
	preview := GitPushPreview{
		Remote: remote, Branch: branch, LocalBranch: head.Name().Short(), Head: head.Hash().String(),
		PushURL: gitVisibleRemoteURL(pushURL), SetUpstream: setUpstream,
	}
	preview.Token = gitReviewDigest(s.sourceID, root, remote, branch, head.Name().String(), preview.Head, pushURL, strconv.FormatBool(setUpstream))
	return preview, root, nil
}

// PushReviewed sends only the previewed commit to the selected branch. It
// rechecks the preview. Only an explicit lease can replace a remote tip.
func (s *GitService) PushReviewed(ctx context.Context, preview GitPushPreview) error {
	if err := s.lockRemote(ctx, "push"); err != nil {
		return err
	}
	defer s.unlockRemote()
	latest, root, err := s.previewGitPush(ctx, preview.Remote, preview.Branch, preview.SetUpstream)
	if err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	if err == nil && preview.Lease != "" {
		latest, err = s.leasePushPreview(ctx, root, latest)
	}
	if err != nil && preview.Lease != "" {
		return err
	}
	if err != nil || latest != preview {
		return ErrGitPushPreviewStale
	}
	// The object ID, not HEAD, is the source. A commit made while a hook or
	// transfer is running cannot change which commit this request publishes.
	refspec := preview.Head + ":" + plumbing.NewBranchReferenceName(preview.Branch).String()
	destination, force := preview.Remote, "--no-force"
	if preview.Lease != "" {
		if err := keepPushRecovery(ctx, root, preview.Lease); err != nil {
			return err
		}
		destination = preview.PushURL
		force = "--force-with-lease=refs/heads/" + preview.Branch + ":" + preview.Lease
	}
	_, err = s.runRemoteAtRoot(ctx, root, "push", force, "--no-mirror", "--no-follow-tags", "--recurse-submodules=no", "--no-set-upstream", "--", destination, refspec)
	if err != nil || !preview.SetUpstream {
		return err
	}
	if err := s.lock(ctx); err != nil {
		return fmt.Errorf("the push succeeded, but Git did not set the upstream: %w", err)
	}
	defer s.unlock()
	// Native push -u ignores an object ID source. Set the named upstream only
	// after a successful push, using Git's own tracking-branch validation.
	tracking := "refs/remotes/" + preview.Remote + "/" + preview.Branch
	if _, err := execRemoteAtRoot(ctx, root, nil, "branch", "--set-upstream-to="+tracking, "--", preview.LocalBranch); err != nil {
		return fmt.Errorf("the push succeeded, but Git did not set the upstream: %w", err)
	}
	return nil
}
