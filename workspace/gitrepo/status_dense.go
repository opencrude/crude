package gitrepo

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"crude/workspace/fileio"

	"github.com/go-git/go-git/v5/plumbing"
)

// A plain native read is cheaper than preparing a scratch index for a small
// worktree. The module list only selects the strategy; index entries, not
// .gitmodules, decide which paths can be marked up to date.
const gitStatusDenseThreshold = 64

// gitStatusDense avoids Git's serial gitlink refresh, even with
// --ignore-submodules=dirty. Prove ordinary loose HEADs equal to the indexed
// gitlinks, then tell Git which checks it can skip on a private copy. Git
// still reports all staged entries, conflicts, renames, untracked files and
// links we could not prove current (including changed, missing and packed
// HEADs). The real index, configuration and working paths are never written.
func gitStatusDense(ctx context.Context, root string, args []string) ([]byte, bool) {
	if len(gitSubmodulePaths(root)) < gitStatusDenseThreshold || ctx.Err() != nil {
		return nil, false
	}
	path, err := gitStdout(ctx, root, nil, "rev-parse", "--path-format=absolute", "--git-path", "index", "--shared-index-path")
	if err != nil {
		return nil, false
	}
	// Split indexes borrow shared files in the real Git directory. Leave them
	// to native Git instead of asking update-index to rewrite any shared data.
	index := strings.TrimRight(string(path), "\r\n")
	if strings.ContainsAny(index, "\r\n") || !filepath.IsAbs(filepath.FromSlash(index)) {
		return nil, false
	}
	file, err := fileio.OpenReadSharedDelete(index)
	if err != nil {
		return nil, false
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > gitComparisonLimit {
		return nil, false
	}
	scratch, err := os.MkdirTemp("", "crude-git-status-*")
	if err != nil {
		return nil, false
	}
	defer func() { _ = os.RemoveAll(scratch) }()
	temp, err := os.OpenFile(filepath.Join(scratch, "index"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, false
	}
	size, copyErr := io.Copy(temp, io.LimitReader(file, gitComparisonLimit+1))
	readCloseErr := file.Close()
	if closeErr := temp.Close(); closeErr != nil || readCloseErr != nil || copyErr != nil || size != info.Size() {
		return nil, false
	}
	if err := os.Chtimes(temp.Name(), info.ModTime(), info.ModTime()); err != nil {
		return nil, false
	}
	env := []string{"GIT_INDEX_FILE=" + temp.Name()}
	out, err := gitStdoutWithEnv(ctx, root, nil, env, "ls-files", "--stage", "-z")
	if err != nil {
		return nil, false
	}
	clean := gitCurrentLinks(ctx, root, out)
	if len(clean) == 0 || ctx.Err() != nil {
		return nil, false
	}
	if _, err := gitStdoutWithEnv(ctx, root, clean, env, "-c", "core.splitIndex=false", "-c", "core.fsmonitor=false", "update-index", "--assume-unchanged", "-z", "--stdin"); err != nil {
		return nil, false
	}
	out, err = gitStdoutWithEnv(ctx, root, nil, env, args...)
	if err != nil {
		return nil, false
	}
	// Do not return an old copy if another Git process replaced the index
	// while we read it. The native fallback uses the current index.
	live, err := os.Stat(index)
	if err != nil || !os.SameFile(info, live) || info.Size() != live.Size() || !info.ModTime().Equal(live.ModTime()) {
		return nil, false
	}
	return out, true
}

type gitIndexLink struct{ name, oid string }

func gitCurrentLinks(ctx context.Context, root string, index []byte) []byte {
	var links []gitIndexLink
	for len(index) > 0 {
		var record []byte
		record, index, _ = bytes.Cut(index, []byte{0})
		meta, path, ok := bytes.Cut(record, []byte{'\t'})
		if !ok || !bytes.HasPrefix(meta, []byte("160000 ")) || !bytes.HasSuffix(meta, []byte(" 0")) {
			continue
		}
		name := string(path)
		if !filepath.IsLocal(filepath.FromSlash(name)) || name == "." {
			continue
		}
		links = append(links, gitIndexLink{name, string(meta[len("160000 ") : len(meta)-len(" 0")])})
	}
	const workers = 8
	var joined sync.WaitGroup
	clean := make([]bool, len(links))
	for worker := range min(workers, len(links)) {
		joined.Go(func() {
			for i := worker; i < len(links) && ctx.Err() == nil; i += workers {
				link := links[i]
				clean[i] = gitLinkAtOID(root, link.name, link.oid)
			}
		})
	}
	joined.Wait()
	var paths []byte
	for i, link := range links {
		if clean[i] {
			paths = append(paths, link.name...)
			paths = append(paths, 0)
		}
	}
	return paths
}

func gitLinkAtOID(root, rel, oid string) bool {
	if !gitLogHash(oid) {
		return false
	}
	head, ok := gitLinkHead(root, rel)
	return ok && head == oid
}

// gitLinkHead reads the commit a submodule worktree has checked out from a
// detached HEAD or a loose branch ref. Packed refs, linked worktrees and
// reftable need Git's resolver and report false.
func gitLinkHead(root, rel string) (string, bool) {
	path := root
	for segment := range strings.SplitSeq(rel, "/") {
		path = filepath.Join(path, segment)
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return "", false
		}
	}
	dir, ok := gitWorktreeDir(path)
	if !ok {
		return "", false
	}
	head, err := os.ReadFile(filepath.Join(dir, "HEAD"))
	if err != nil {
		return "", false
	}
	value := strings.TrimSpace(string(head))
	ref, symbolic := strings.CutPrefix(value, "ref:")
	if !symbolic {
		return value, gitLogHash(value)
	}
	ref = strings.TrimSpace(ref)
	if !strings.HasPrefix(ref, "refs/heads/") || plumbing.ReferenceName(ref).Validate() != nil {
		return "", false
	}
	// Linked worktrees and reftable installations need Git's ref resolver.
	if _, err := os.Lstat(filepath.Join(dir, "commondir")); !os.IsNotExist(err) {
		return "", false
	}
	if _, err := os.Lstat(filepath.Join(dir, "reftable")); !os.IsNotExist(err) {
		return "", false
	}
	loose, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(ref)))
	if err != nil {
		return "", false
	}
	oid := strings.TrimSpace(string(loose))
	return oid, gitLogHash(oid)
}
