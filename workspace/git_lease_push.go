package workspace

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path"
	"strings"
)

// PreviewLeasePush checks a fetched branch against the actual push endpoint.
// The ordinary push never requests or inherits a lease.
func (s *GitService) PreviewLeasePush(ctx context.Context, remote, branch string) (GitPushPreview, error) {
	v, root, err := s.previewGitPush(ctx, remote, branch, false)
	if err != nil {
		return GitPushPreview{}, err
	}
	return s.leasePushPreview(ctx, root, v)
}

func (s *GitService) leasePushPreview(ctx context.Context, root string, v GitPushPreview) (GitPushPreview, error) {
	var empty GitPushPreview
	if v.SetUpstream || v.Branch != v.LocalBranch {
		return empty, errors.New("use the same local and remote topic branch for a push with lease")
	}
	switch v.Branch {
	case "master", "main", "trunk":
		return empty, errors.New("this branch is protected. Use an ordinary push or a pull request")
	}
	patterns, err := gitNative(ctx, root, nil, nil, "config", "--null", "--get-all", "crude.protectedBranch")
	var exit *exec.ExitError
	if err != nil && (!errors.As(err, &exit) || exit.ExitCode() != 1) {
		return empty, err
	}
	for pattern := range strings.SplitSeq(strings.TrimRight(string(patterns), "\x00"), "\x00") {
		matches, err := path.Match(pattern, v.Branch)
		if err != nil {
			return empty, errors.New("check the crude.protectedBranch pattern in Git configuration")
		}
		if matches {
			return empty, errors.New("this branch is protected by Git configuration")
		}
	}
	url, err := execRemoteAtRoot(ctx, root, nil, "remote", "get-url", "--push", "--all", "--", v.Remote)
	if err != nil {
		return empty, err
	}
	if url != v.PushURL {
		return empty, errors.New("use a push URL without embedded credentials and review the destination again")
	}
	old, err := gitLogResolve(ctx, root, "refs/remotes/"+v.Remote+"/"+v.Branch)
	if err != nil {
		return empty, errors.New("fetch the destination branch before using a lease")
	}
	target := "refs/heads/" + v.Branch
	refs, err := execRemoteAtRoot(ctx, root, nil, "ls-remote", "--symref", "--", url, "HEAD", target)
	if err != nil {
		return empty, err
	}
	var defaultBranch, actual string
	for line := range strings.SplitSeq(refs, "\n") {
		value, ref, ok := strings.Cut(strings.TrimSuffix(line, "\r"), "\t")
		if !ok {
			continue
		}
		if ref == "HEAD" && strings.HasPrefix(value, "ref: refs/heads/") {
			defaultBranch = strings.TrimPrefix(value, "ref: ")
		}
		if ref == target {
			actual = value
		}
	}
	if defaultBranch == "" || defaultBranch == target {
		return empty, errors.New("the default branch is protected or could not be verified")
	}
	if actual != old {
		return empty, errors.New("the remote branch changed. Fetch and review the new commits first")
	}
	v.Lease = old
	v.Token = gitReviewDigest(v.Token, "replace-with-lease", old)
	return v, nil
}

func keepPushRecovery(ctx context.Context, root, old string) error {
	ref := "refs/heads/recovery/push-" + old[:12]
	if _, err := gitStdout(ctx, root, nil, "update-ref", "--no-deref", "-m", "Crude: before push with lease", ref, old, strings.Repeat("0", len(old))); err != nil {
		got, readErr := gitLogResolve(ctx, root, ref)
		if readErr != nil || got != old {
			return fmt.Errorf("could not keep the previous remote tip: %w", err)
		}
	}
	return nil
}
