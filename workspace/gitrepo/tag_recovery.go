package gitrepo

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// ErrTagStale reports a changed tag, destination or recovery ref.
var ErrTagStale = errors.New("the tag or the server changed in the meantime. Open the list again")

// DeletedTag identifies a retained object, never just the peeled target. An
// empty Remote denotes a local tag. The private ref survives a core restart.
type DeletedTag struct{ Name, Hash, Remote, PushURL, RecoveryRef string }

func (d DeletedTag) recovery() string {
	return "refs/crude/deleted-tags/" + gitReviewDigest(d.Remote, d.PushURL, d.Name, d.Hash)
}

// RemoteTags lists the same push destination as PreviewRemoteTagDelete.
func (s *Service) RemoteTags(ctx context.Context, remote string) ([]Tag, error) {
	if err := s.lockRemote(ctx, "ls-remote"); err != nil {
		return nil, err
	}
	defer s.unlockRemote()
	root, err := s.selectedGitRemoteRoot(ctx, remote)
	if err != nil {
		return nil, err
	}
	dest, err := gitSingleRemoteURL(ctx, root, remote, true)
	if err != nil {
		return nil, err
	}
	if gitVisibleRemoteURL(dest) != dest {
		return nil, ErrTagStale
	}
	out, err := execRemoteAtRoot(ctx, root, nil, "ls-remote", "--tags", "--", dest)
	if err != nil {
		return nil, err
	}
	byName := map[string]Tag{}
	for line := range strings.SplitSeq(out, "\n") {
		if line == "" {
			continue
		}
		id, ref, ok := strings.Cut(strings.TrimSuffix(line, "\r"), "\t")
		if !ok || !gitLogHash(id) || !strings.HasPrefix(ref, "refs/tags/") {
			return nil, fmt.Errorf("%w. The server sent only a part of its tags", ErrTagStale)
		}
		name, peeled := strings.CutSuffix(strings.TrimPrefix(ref, "refs/tags/"), "^{}")
		if !validGitRefActionName("refs/tags/", name) {
			return nil, ErrTagStale
		}
		tag := byName[name]
		tag.Name = name
		if peeled {
			if tag.Target != "" {
				return nil, ErrTagStale
			}
			tag.Target = id
		} else {
			if tag.Hash != "" {
				return nil, ErrTagStale
			}
			tag.Hash = id
		}
		byName[name] = tag
	}
	tags := make([]Tag, 0, len(byName))
	for _, tag := range byName {
		if tag.Hash == "" {
			return nil, ErrTagStale
		}
		if tag.Target == "" {
			tag.Target = tag.Hash
		}
		tags = append(tags, tag)
	}
	slices.SortFunc(tags, func(a, b Tag) int { return strings.Compare(a.Name, b.Name) })
	return tags, nil
}

func (d DeletedTag) verify(ctx context.Context, root string) error {
	if !gitLogHash(d.Hash) || !validGitRefActionName("refs/tags/", d.Name) || d.RecoveryRef != d.recovery() {
		return ErrTagStale
	}
	out, err := gitNative(ctx, root, nil, nil, "rev-parse", "--verify", "--end-of-options", d.RecoveryRef)
	if err != nil || strings.TrimSpace(string(out)) != d.Hash {
		return errors.Join(ErrTagStale, err)
	}
	return nil
}
func (d DeletedTag) keep(ctx context.Context, root string) error {
	_, err := gitNative(ctx, root, nil, nil, "update-ref", "--no-deref", d.RecoveryRef, d.Hash, strings.Repeat("0", len(d.Hash)))
	if err != nil && d.verify(ctx, root) != nil {
		return err
	}
	return nil
}

// DeleteLocalTagReviewed deletes the exact object returned by Tags. No other
// namespace is affected, even if a branch has the same short name.
func (s *Service) DeleteLocalTagReviewed(ctx context.Context, tag Tag) (DeletedTag, error) {
	var d DeletedTag
	if !gitLogHash(tag.Hash) || isZeroGitHash(tag.Hash) || !validGitRefActionName("refs/tags/", tag.Name) {
		return d, ErrTagStale
	}
	if err := s.lock(ctx); err != nil {
		return d, err
	}
	defer s.unlock()
	root, err := s.gitNativeRoot(ctx)
	if err != nil {
		return d, err
	}
	d = DeletedTag{Name: tag.Name, Hash: tag.Hash}
	d.RecoveryRef = d.recovery()
	ref := "refs/tags/" + d.Name
	out, err := gitNative(ctx, root, nil, nil, "for-each-ref", "--format=%(objectname)%00%(symref)", ref)
	if err != nil || string(out) != d.Hash+"\x00\n" {
		return DeletedTag{}, errors.Join(ErrTagStale, err)
	}
	if err = d.keep(ctx, root); err != nil {
		return DeletedTag{}, err
	}
	_, err = gitNative(ctx, root, nil, nil, "update-ref", "--no-deref", "-d", ref, d.Hash)
	if err != nil {
		return d, errors.Join(ErrTagStale, err)
	}
	return d, nil
}

// DeleteRemoteTagRecoverable retains the reviewed object before using the
// existing server-side lease. It never writes a local tag or FETCH_HEAD.
func (s *Service) DeleteRemoteTagRecoverable(ctx context.Context, v RemoteTagDeletion) (DeletedTag, error) {
	var d DeletedTag
	if err := s.lockRemote(ctx, "push"); err != nil {
		return d, err
	}
	defer s.unlockRemote()
	current, root, err := s.remoteTagDeletion(ctx, v.Remote, v.Tag, &v)
	if err != nil {
		return d, err
	}
	if current != v {
		return d, ErrTagStale
	}
	d = DeletedTag{Name: v.Tag, Hash: v.Hash, Remote: v.Remote, PushURL: v.PushURL}
	d.RecoveryRef = d.recovery()
	if _, err = gitNative(ctx, root, nil, nil, "cat-file", "-e", v.Hash); err != nil {
		if _, err = execRemoteAtRoot(ctx, root, nil, "fetch", "--no-tags", "--no-write-fetch-head", "--no-recurse-submodules", "--refmap=", "--", v.PushURL, "refs/tags/"+v.Tag); err != nil {
			return DeletedTag{}, err
		}
	}
	if err = d.keep(ctx, root); err != nil {
		return DeletedTag{}, err
	}
	return d, s.deleteRemoteTagLeased(ctx, root, v)
}

// RestoreDeletedTag creates only a missing tag at the original destination.
// A different push URL, replaced recovery ref or occupied name fails closed.
func (s *Service) RestoreDeletedTag(ctx context.Context, d DeletedTag) error {
	if d.Remote == "" {
		if d.PushURL != "" {
			return ErrTagStale
		}
		if err := s.lock(ctx); err != nil {
			return err
		}
		defer s.unlock()
		root, err := s.gitNativeRoot(ctx)
		if err != nil {
			return err
		}
		if err = d.verify(ctx, root); err != nil {
			return err
		}
		txn := "create refs/tags/" + d.Name + "\x00" + d.Hash + "\x00verify " + d.RecoveryRef + "\x00" + d.Hash + "\x00"
		_, err = gitNative(ctx, root, []byte(txn), nil, "update-ref", "--no-deref", "--stdin", "-z")
		if err != nil {
			return errors.Join(ErrTagStale, err)
		}
		return nil
	}
	if err := s.lockRemote(ctx, "push"); err != nil {
		return err
	}
	defer s.unlockRemote()
	root, err := s.selectedGitRemoteRoot(ctx, d.Remote)
	if err != nil {
		return err
	}
	if err = d.verify(ctx, root); err != nil {
		return err
	}
	dest, err := gitSingleRemoteURL(ctx, root, d.Remote, true)
	if err != nil {
		return err
	}
	if dest != d.PushURL || gitVisibleRemoteURL(dest) != dest {
		return ErrTagStale
	}
	ref := "refs/tags/" + d.Name
	if _, err = remoteTagObject(ctx, root, dest, ref); err == nil {
		return ErrTagStale
	} else if !errors.Is(err, errRemoteTagChanged) {
		return err
	}
	_, err = s.runRemoteAtRoot(ctx, root, "push", "--porcelain", "--no-mirror", "--no-follow-tags", "--recurse-submodules=no", "--force-with-lease="+ref+":", "--", dest, d.Hash+":"+ref)
	return err
}
