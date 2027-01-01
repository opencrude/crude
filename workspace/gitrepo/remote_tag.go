package gitrepo

import (
	"context"
	"errors"
	"strings"
)

// RemoteTagDeletion pins the unpeeled tag object on the push destination.
type RemoteTagDeletion struct {
	Remote, Tag, Hash, PushURL, Token string
}

var errRemoteTagChanged = errors.New("review the remote tags again because this tag moved or no longer exists")

// PreviewRemoteTagDelete reads the exact remote object, not the local tag
// or the commit an annotated tag points to. The remote lane owns network I/O.
func (s *Service) PreviewRemoteTagDelete(ctx context.Context, remote, tag string) (RemoteTagDeletion, error) {
	if err := s.lockRemote(ctx, "ls-remote"); err != nil {
		return RemoteTagDeletion{}, err
	}
	defer s.unlockRemote()
	v, _, err := s.remoteTagDeletion(ctx, remote, tag, nil)
	return v, err
}

func (s *Service) remoteTagDeletion(ctx context.Context, remote, tag string, reviewed *RemoteTagDeletion) (RemoteTagDeletion, string, error) {
	var empty RemoteTagDeletion
	const prefix = "refs/tags/"
	if !validGitRefActionName(prefix, tag) {
		return empty, "", errors.New("select a valid tag name before you delete a remote tag")
	}
	root, err := s.selectedGitRemoteRoot(ctx, remote)
	if err != nil {
		return empty, "", err
	}
	dest, err := gitSingleRemoteURL(ctx, root, remote, true)
	if err != nil {
		return empty, "", err
	}
	if gitVisibleRemoteURL(dest) != dest {
		return empty, "", errors.New("remove credentials from the push URL before you delete a tag")
	}
	ref := prefix + tag
	token := func(hash string) string {
		return gitReviewDigest(s.sourceID, "delete-remote-tag", root, remote, dest, ref, hash)
	}
	// A settings change must not send even the verification read elsewhere.
	if reviewed != nil && (dest != reviewed.PushURL || reviewed.Token != token(reviewed.Hash)) {
		return empty, "", errors.New("review the push destination again because the remote settings changed")
	}
	hash, err := remoteTagObject(ctx, root, dest, ref)
	if err != nil {
		return empty, "", err
	}
	return RemoteTagDeletion{Remote: remote, Tag: tag, Hash: hash, PushURL: dest, Token: token(hash)}, root, nil
}

func remoteTagObject(ctx context.Context, root, dest, ref string) (string, error) {
	out, err := execRemoteAtRoot(ctx, root, nil, "ls-remote", "--refs", "--", dest, ref)
	if err != nil {
		return "", err
	}
	var hash string
	for line := range strings.SplitSeq(out, "\n") {
		oid, name, ok := strings.Cut(strings.TrimSuffix(line, "\r"), "\t")
		if !ok || name != ref {
			continue
		}
		if hash != "" || !gitLogHash(oid) {
			return "", errors.New("check the remote because Git did not identify one tag object")
		}
		hash = oid
	}
	if hash == "" {
		return "", errRemoteTagChanged
	}
	return hash, nil
}

// DeleteRemoteTag rechecks the destination and tag. The server-side lease
// protects the interval between that read and the actual ref transaction.
func (s *Service) DeleteRemoteTag(ctx context.Context, reviewed RemoteTagDeletion) error {
	if err := s.lockRemote(ctx, "push"); err != nil {
		return err
	}
	defer s.unlockRemote()
	v, root, err := s.remoteTagDeletion(ctx, reviewed.Remote, reviewed.Tag, &reviewed)
	if err != nil {
		return err
	}
	if v != reviewed {
		return errRemoteTagChanged
	}
	return s.deleteRemoteTagLeased(ctx, root, v)
}

func (s *Service) deleteRemoteTagLeased(ctx context.Context, root string, v RemoteTagDeletion) error {
	ref := "refs/tags/" + v.Tag
	// Pin the reviewed push URL as well as the object. Do not inherit mirror,
	// push refspecs or follow-tags from the selected named remote.
	out, err := s.runRemoteAtRoot(ctx, root, "push", "--porcelain", "--no-mirror", "--no-follow-tags", "--recurse-submodules=no", "--force-with-lease="+ref+":"+v.Hash, "--", v.PushURL, ":"+ref)
	// Git may reject the lease either locally or at the receiving end.
	// Verify a rejected ref against the same endpoint, not localized stderr.
	if err != nil && ctx.Err() == nil && strings.Contains(out, "!\t:"+ref+"\t") {
		current, check := remoteTagObject(ctx, root, v.PushURL, ref)
		if errors.Is(check, errRemoteTagChanged) || check == nil && current != v.Hash {
			return errRemoteTagChanged
		}
	}
	return err
}
