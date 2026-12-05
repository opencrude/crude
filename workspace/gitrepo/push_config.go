package gitrepo

import (
	"context"
	"crypto/rand"
	"errors"
	"net/url"
	"os/exec"
	"strings"
	"time"
	"unicode"

	"crude/internal/gitplatform"
)

// PushURLPreview shows one proposed independent push URL change.
// FetchURL stays unchanged. OldPushURL and EffectivePushURL describe the
// current and proposed destinations after Git's URL rewrites, with credentials omitted.
type PushURLPreview struct {
	Remote           string
	FetchURL         string
	OldPushURL       string
	NewPushURL       string
	EffectivePushURL string
	HasPushURL       bool
	Token            string
}

// TagPushPreview identifies one local tag object and one remote destination.
// Hash is the tag ref's object ID, not its peeled target. No remote refs are read.
type TagPushPreview struct {
	Remote  string
	Tag     string
	Hash    string
	PushURL string
	Token   string
}

// ErrPushURLPreviewStale means the push URL edit no longer matches its preview.
var ErrPushURLPreviewStale = errors.New("the push URL was not saved. Review the latest remote settings, then try again")

// ErrTagPushPreviewStale means the selected tag or push destination changed.
var ErrTagPushPreviewStale = errors.New("the tag was not pushed. Review the latest tag and remote, then try again")

// PreviewPushURL reads the selected remote and previews an independent push URL.
// It does not write Git configuration or contact the remote.
func (s *Service) PreviewPushURL(ctx context.Context, remote, pushURL string) (PushURLPreview, error) {
	if err := s.lock(ctx); err != nil {
		return PushURLPreview{}, err
	}
	defer s.unlock()
	root, err := s.repositoryRoot()
	if err != nil {
		return PushURLPreview{}, err
	}
	return s.previewPushURLAt(ctx, root, remote, pushURL)
}

func (s *Service) previewPushURLAt(ctx context.Context, root, remote, pushURL string) (PushURLPreview, error) {
	if !gitUsableRemoteURL(pushURL) {
		return PushURLPreview{}, errors.New("enter a valid push URL or path")
	}
	if strings.Contains(pushURL, "://") {
		u, err := url.Parse(pushURL)
		if err != nil {
			return PushURLPreview{}, errors.New("enter a valid push URL or path")
		}
		if u.User != nil {
			_, password := u.User.Password()
			if password || strings.EqualFold(u.Scheme, "http") || strings.EqualFold(u.Scheme, "https") {
				return PushURLPreview{}, errors.New("enter a push URL without credentials. Use a Git credential helper or SSH key instead")
			}
		}
	}
	if err := requireGitRemote(ctx, root, remote); err != nil {
		return PushURLPreview{}, err
	}
	key := "remote." + remote + ".pushurl"
	all, err := gitPushURLConfig(ctx, root, key, "--includes")
	if err != nil {
		return PushURLPreview{}, err
	}
	local, err := gitPushURLConfig(ctx, root, key, "--local", "--no-includes")
	if err != nil {
		return PushURLPreview{}, err
	}
	if strings.Count(local, "\x00") > 1 || strings.Count(all, "\x00") > 1 {
		return PushURLPreview{}, errors.New("this remote has multiple push URLs. Edit its Git configuration directly")
	}
	if all != local {
		return PushURLPreview{}, errors.New("this push URL is set outside the repository. Edit its Git configuration directly")
	}
	fetch, err := gitSingleRemoteURL(ctx, root, remote, false)
	if err != nil {
		return PushURLPreview{}, err
	}
	old, err := gitSingleRemoteURL(ctx, root, remote, true)
	if err != nil {
		return PushURLPreview{}, err
	}
	// An explicit push URL observes insteadOf but not pushInsteadOf. A
	// process-local remote lets Git resolve insteadOf without writing config
	// or interpreting the supplied URL as an existing remote name.
	probe := "crude-push-preview-" + rand.Text()
	out, err := gitStdout(ctx, root, nil, "-c", "remote."+probe+".url="+pushURL, "ls-remote", "--get-url", "--", probe)
	if err != nil {
		if ctx.Err() != nil {
			return PushURLPreview{}, ctx.Err()
		}
		return PushURLPreview{}, errors.New("could not check the new push URL. Review the URL and Git configuration")
	}
	effective := strings.TrimSuffix(string(out), "\n")
	if !gitUsableRemoteURL(effective) {
		return PushURLPreview{}, errors.New("the new push URL does not resolve to one usable destination. Enter another URL or path")
	}
	preview := PushURLPreview{
		Remote: remote, FetchURL: gitVisibleRemoteURL(fetch), OldPushURL: gitVisibleRemoteURL(old),
		NewPushURL: pushURL, EffectivePushURL: gitVisibleRemoteURL(effective), HasPushURL: local != "",
	}
	preview.Token = gitReviewDigest(s.sourceID, "push-url", root, remote, local, fetch, old, pushURL, effective)
	return preview, nil
}

// SetPushURLReviewed saves only the independent push URL after checking the
// remote still matches the preview. It never writes the fetch URL.
func (s *Service) SetPushURLReviewed(ctx context.Context, preview PushURLPreview) error {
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
	latest, err := s.previewPushURLAt(ctx, root, preview.Remote, preview.NewPushURL)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil || latest != preview {
		return ErrPushURLPreviewStale
	}
	_, err = gitStdout(ctx, root, nil, "config", "--local", "--no-includes", "--", "remote."+preview.Remote+".pushurl", preview.NewPushURL)
	if err != nil && ctx.Err() == nil {
		return errors.New("could not save the push URL. Check the repository's Git configuration, then try again")
	}
	return err
}

// gitPushURLConfig reads a NUL-delimited value list. Exit 1 alone means the
// exact key is absent; the caller must distinguish that from an empty value.
func gitPushURLConfig(ctx context.Context, root, key string, scopes ...string) (string, error) {
	args := append(gitplatform.Args(), "-C", root, "config", "--null")
	args = append(args, scopes...)
	cmd := exec.CommandContext(ctx, "git", append(args, "--get-all", key)...)
	cmd.WaitDelay = time.Second
	stdout := gitBoundedOutput{limit: 1 << 20}
	cmd.Stdout = &stdout
	err := cmd.Run()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if exit, ok := errors.AsType[*exec.ExitError](err); ok && exit.ExitCode() == 1 {
		return "", nil
	}
	if err != nil || stdout.overflow {
		return "", errors.New("could not read the remote's Git configuration. Check it, then try again")
	}
	return stdout.String(), nil
}

func gitUsableRemoteURL(raw string) bool {
	return raw != "" && raw == strings.TrimSpace(raw) && !strings.ContainsFunc(raw, unicode.IsControl)
}

func gitSingleRemoteURL(ctx context.Context, root, remote string, push bool) (string, error) {
	args := []string{"remote", "get-url", "--all"}
	if push {
		args = append(args, "--push")
	}
	out, err := gitStdout(ctx, root, nil, append(args, "--", remote)...)
	if err != nil && ctx.Err() != nil {
		return "", ctx.Err()
	}
	raw := strings.TrimSuffix(string(out), "\n")
	if err != nil || !gitUsableRemoteURL(raw) {
		return "", errors.New("this remote does not have one usable URL. Choose another remote or check its Git configuration")
	}
	if strings.Contains(raw, "://") {
		if _, err := url.Parse(raw); err != nil {
			return "", errors.New("this remote has an invalid URL. Check its Git configuration")
		}
	}
	return raw, nil
}

// PreviewTagPush reads the exact tag and push destination without contacting the remote.
func (s *Service) PreviewTagPush(ctx context.Context, remote, tag string) (TagPushPreview, error) {
	preview, _, err := s.previewTagPush(ctx, remote, tag)
	return preview, err
}

func (s *Service) previewTagPush(ctx context.Context, remote, tag string) (TagPushPreview, string, error) {
	const tagPrefix = "refs/tags/"
	if !validGitRefActionName(tagPrefix, tag) {
		return TagPushPreview{}, "", errors.New("the tag is not valid. Select a local tag")
	}
	if err := s.lock(ctx); err != nil {
		return TagPushPreview{}, "", err
	}
	defer s.unlock()
	root, err := s.repositoryRoot()
	if err != nil {
		return TagPushPreview{}, "", err
	}
	if err := requireGitRemote(ctx, root, remote); err != nil {
		return TagPushPreview{}, "", err
	}
	// Git gives a named remote's mirror setting precedence over --no-mirror
	// on some versions. Reject it before review rather than silently mirror.
	mirrorKey := "remote." + remote + ".mirror"
	if mirror, err := gitPushURLConfig(ctx, root, mirrorKey, "--includes"); err != nil {
		return TagPushPreview{}, "", err
	} else if mirror != "" {
		value, err := gitStdout(ctx, root, nil, "config", "--bool", "--get", mirrorKey)
		if ctx.Err() != nil {
			return TagPushPreview{}, "", ctx.Err()
		}
		if err != nil || strings.TrimSpace(string(value)) != "false" {
			return TagPushPreview{}, "", errors.New("this remote mirrors all refs. Choose a different remote to push one tag")
		}
	}
	pushURL, err := gitSingleRemoteURL(ctx, root, remote, true)
	if err != nil {
		return TagPushPreview{}, "", err
	}
	ref := tagPrefix + tag
	out, err := gitStdout(ctx, root, nil, "show-ref", "--hash", "--verify", "--", ref)
	if err != nil && ctx.Err() != nil {
		return TagPushPreview{}, "", ctx.Err()
	}
	hash := strings.TrimSuffix(string(out), "\n")
	if err != nil || !gitLogHash(hash) {
		return TagPushPreview{}, "", errors.New("this local tag is not available. Refresh the tag list and select a tag")
	}
	preview := TagPushPreview{Remote: remote, Tag: tag, Hash: hash, PushURL: gitVisibleRemoteURL(pushURL)}
	preview.Token = gitReviewDigest(s.sourceID, "tag-push", root, remote, pushURL, ref, hash)
	return preview, root, nil
}

// PushTagReviewed pushes only the reviewed tag object, without force. It
// refuses stale tag or remote evidence before starting the transfer.
func (s *Service) PushTagReviewed(ctx context.Context, preview TagPushPreview) error {
	if err := s.lockRemote(ctx, "push"); err != nil {
		return err
	}
	defer s.unlockRemote()
	latest, root, err := s.previewTagPush(ctx, preview.Remote, preview.Tag)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil || latest != preview {
		return ErrTagPushPreviewStale
	}
	// Pin the source to the reviewed object instead of looking up the tag
	// again when Git begins its transfer. Keep the configured remote for its
	// transport and hook settings, as in the reviewed branch push.
	refspec := preview.Hash + ":refs/tags/" + preview.Tag
	_, err = s.runRemoteAtRoot(ctx, root, "push", "--no-force", "--no-mirror", "--no-follow-tags", "--recurse-submodules=no", "--no-set-upstream", "--", preview.Remote, refspec)
	return err
}
