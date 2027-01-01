package gitrepo

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"crude/internal/buildinfo"
	"crude/workspace/fileio"
)

// WorktreeIncludeLimits bounds the number and total bytes of copied files.
// Zero values select the hard limits: 1,024 files and 64 MiB combined.
type WorktreeIncludeLimits struct {
	Files int
	Bytes int64
}

// WorktreeIncludeFile contains no file content. Paths are relative to both checkouts.
type WorktreeIncludeFile struct {
	Path string
	Size int64
}

// WorktreeIncludePreview binds the source, destination and exact ignored bytes.
type WorktreeIncludePreview struct {
	RepositoryRoot, Head, Branch, Path, Token string
	Setup                                     []string
	Limits                                    WorktreeIncludeLimits
	Files                                     []WorktreeIncludeFile
	Count                                     int
	Bytes                                     int64
}

// ErrIncludeLimit reports a selection larger than the requested bounds.
var ErrIncludeLimit = errors.New(".worktreeinclude names too much. Crude copies up to 1,024 files and 64 MB")

// ErrIncludePath reports a link, non-regular file or unsupported checkout path.
var ErrIncludePath = errors.New(".worktreeinclude names a link or something that is not an ordinary file")

// ErrIncludeStale reports a changed source or destination after review.
var ErrIncludeStale = errors.New("the files changed in the meantime. Create the worktree again")

type includedFile struct {
	name, digest string
	size         int64
	mode         os.FileMode
}

// PreviewWorktreeInclude asks Git to match both the real ignore rules and the
// independent .worktreeinclude patterns. Tracked and ordinary untracked files
// cannot enter the copy, even if a broad pattern names them.
func (s *Service) PreviewWorktreeInclude(ctx context.Context, branch, path string, limits WorktreeIncludeLimits, setup []string) (WorktreeIncludePreview, error) {
	if err := s.lock(ctx); err != nil {
		return WorktreeIncludePreview{}, err
	}
	defer s.unlock()
	v, _, err := s.includePlan(ctx, branch, path, limits, setup)
	return v, err
}
func (s *Service) includePlan(ctx context.Context, branch, path string, limits WorktreeIncludeLimits, setup []string) (WorktreeIncludePreview, []includedFile, error) {
	var v WorktreeIncludePreview
	if limits.Files == 0 {
		limits.Files = 1024
	}
	if limits.Bytes == 0 {
		limits.Bytes = 64 << 20
	}
	if limits.Files < 1 || limits.Files > 1024 || limits.Bytes < 1 || limits.Bytes > 64<<20 {
		return v, nil, ErrIncludeLimit
	}
	root, head, err := s.worktreeStart(ctx, branch, path)
	if err != nil {
		return v, nil, errors.Join(ErrIncludePath, err)
	}
	v = WorktreeIncludePreview{RepositoryRoot: root, Head: head, Branch: branch, Path: path, Limits: limits, Setup: slices.Clone(setup)}
	parentID, err := fileio.DirectoryIdentity(filepath.Dir(path))
	if err != nil {
		return v, nil, err
	}
	patterns, err := fileio.ReadRegularNoFollow(ctx, filepath.Join(root, ".worktreeinclude"), 1<<20)
	if errors.Is(err, os.ErrNotExist) {
		v.Token = s.reviewSeal("include", v, parentID, "absent")
		return v, nil, nil
	}
	if err != nil {
		return v, nil, errors.Join(ErrIncludePath, err)
	}
	// Pin the actual bytes that Git reads, including negations and escapes.
	tmp, err := os.MkdirTemp("", "crude-include-")
	if err != nil {
		return v, nil, err
	}
	defer os.RemoveAll(tmp)
	rules := filepath.Join(tmp, "patterns")
	if err = os.WriteFile(rules, patterns, 0600); err != nil {
		return v, nil, err
	}
	match, err := gitNative(ctx, root, nil, nil, "ls-files", "--others", "--ignored", "-z", "--exclude-from="+rules)
	if err != nil {
		return v, nil, err
	}
	ignored, err := gitNative(ctx, root, nil, nil, "ls-files", "--others", "--ignored", "-z", "--exclude-standard")
	if err != nil {
		return v, nil, err
	}
	candidates := map[string]bool{}
	for name := range strings.SplitSeq(string(match), "\x00") {
		if name != "" {
			candidates[name] = true
		}
	}
	source, err := os.OpenRoot(root)
	if err != nil {
		return v, nil, err
	}
	defer source.Close()
	evidence := []string{parentID, string(patterns)}
	var files []includedFile
	for name := range strings.SplitSeq(string(ignored), "\x00") {
		if !candidates[name] {
			continue
		}
		if v.Count >= limits.Files {
			return v, nil, ErrIncludeLimit
		}
		if ctx.Err() != nil {
			return v, nil, ctx.Err()
		}
		if !utf8.ValidString(name) || !filepath.IsLocal(filepath.FromSlash(name)) || strings.ContainsAny(name, `\:`) || strings.HasSuffix(name, "/") {
			return v, nil, ErrIncludePath
		}
		if _, err = fileio.ReviewedPath(root, name); err != nil {
			return v, nil, fmt.Errorf("%w: %q", ErrIncludePath, name)
		}
		f, err := includeSource(ctx, source, name, limits.Bytes-v.Bytes, io.Discard)
		if err != nil {
			return v, nil, err
		}
		files = append(files, f)
		v.Count++
		v.Bytes += f.size
		v.Files = append(v.Files, WorktreeIncludeFile{name, f.size})
		evidence = append(evidence, f.digest, f.mode.String())
	}
	v.Token = s.reviewSeal("include", v, evidence...)
	return v, files, nil
}

// Pin each real directory before descending. Verify the opened object against
// Lstat, including when another process races the open with a replacement.
func includeParent(root *os.Root, name string, create bool) (*os.Root, string, error) {
	dir, err := root.OpenRoot(".")
	if err != nil {
		return nil, "", err
	}
	parts := strings.Split(name, "/")
	for i, part := range parts {
		if part == "" || part == "." || part == ".." || strings.EqualFold(part, ".git") || strings.EqualFold(part, buildinfo.DataDir()) {
			dir.Close()
			return nil, "", ErrIncludePath
		}
		if i == len(parts)-1 {
			return dir, part, nil
		}
		info, e := dir.Lstat(part)
		if create && errors.Is(e, os.ErrNotExist) {
			if e = dir.Mkdir(part, 0700); e == nil {
				info, e = dir.Lstat(part)
			}
		}
		if e != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			dir.Close()
			return nil, "", ErrIncludePath
		}
		child, e := dir.OpenRoot(part)
		dir.Close()
		if e != nil {
			return nil, "", e
		}
		opened, e := child.Stat(".")
		if e != nil || !os.SameFile(info, opened) {
			child.Close()
			return nil, "", ErrIncludePath
		}
		if _, e = child.Lstat(".git"); !errors.Is(e, os.ErrNotExist) {
			child.Close()
			return nil, "", ErrIncludePath
		}
		dir = child
	}
	dir.Close()
	return nil, "", ErrIncludePath
}
func includeSource(ctx context.Context, root *os.Root, name string, limit int64, w io.Writer) (includedFile, error) {
	var f includedFile
	parent, base, err := includeParent(root, name, false)
	if err != nil {
		return f, err
	}
	defer parent.Close()
	info, err := parent.Lstat(base)
	if err != nil || !info.Mode().IsRegular() {
		return f, ErrIncludePath
	}
	if info.Size() > limit {
		return f, ErrIncludeLimit
	}
	input, err := parent.Open(base)
	if err != nil {
		return f, err
	}
	defer input.Close()
	opened, err := input.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return f, ErrIncludeStale
	}
	h := sha256.New()
	reader := io.LimitReader(input, limit+1)
	writer := io.MultiWriter(h, w)
	buf := make([]byte, 32<<10)
	var n int64
	for {
		if ctx.Err() != nil {
			return f, ctx.Err()
		}
		size, e := reader.Read(buf)
		if size > 0 {
			if _, err = writer.Write(buf[:size]); err != nil {
				return f, err
			}
			n += int64(size)
		}
		if e == io.EOF {
			break
		}
		if e != nil {
			return f, e
		}
	}
	if n > limit {
		return f, ErrIncludeLimit
	}
	if n != info.Size() {
		return f, ErrIncludeStale
	}
	return includedFile{name, hex.EncodeToString(h.Sum(nil)), n, info.Mode().Perm()}, nil
}

// CreateWorktreeWithIncludes revalidates the preview before creation and each
// byte stream during copy. A failed copy returns the created checkout, never
// removes the worktree or branch, and removes only files this call created.
func (s *Service) CreateWorktreeWithIncludes(ctx context.Context, review WorktreeIncludePreview) (Worktree, error) {
	var none Worktree
	unlock, err := fileio.LockMutationContext(ctx)
	if err != nil {
		return none, err
	}
	defer unlock()
	if err = s.lock(ctx); err != nil {
		return none, err
	}
	defer s.unlock()
	fresh, files, err := s.includePlan(ctx, review.Branch, review.Path, review.Limits, review.Setup)
	if err != nil {
		return none, err
	}
	if fresh.Token != review.Token || fresh.Head != review.Head {
		return none, ErrIncludeStale
	}
	row, err := s.createWorktree(ctx, fresh.Branch, fresh.Path, fresh.Head)
	if err != nil {
		return row, err
	}
	if row.Head != fresh.Head {
		return row, ErrIncludeStale
	}
	if len(files) == 0 {
		return row, nil
	}
	common, err := gitNative(ctx, fresh.RepositoryRoot, nil, nil, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return row, err
	}
	canonical, err := filepath.EvalSymlinks(row.Path)
	if err != nil || !gitSamePath(canonical, row.Path) {
		return row, ErrIncludePath
	}
	if _, _, _, err = gitWorktreeMetadata(ctx, filepath.FromSlash(strings.TrimSuffix(string(common), "\n")), row.Path, false); err != nil {
		return row, err
	}
	src, err := os.OpenRoot(fresh.RepositoryRoot)
	if err != nil {
		return row, err
	}
	defer src.Close()
	dest, err := os.OpenRoot(row.Path)
	if err != nil {
		return row, err
	}
	defer dest.Close()
	type created struct {
		file includedFile
		info os.FileInfo
	}
	var written []created
	for _, f := range files {
		parent, base, e := includeParent(dest, f.name, true)
		if e != nil {
			err = e
			break
		}
		// Do not expose a partial or changed file under its final name.
		tmp := ".crude-include-" + rand.Text()
		out, e := parent.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			parent.Close()
			err = e
			break
		}
		info, statErr := out.Stat()
		actual, copyErr := includeSource(ctx, src, f.name, f.size, out)
		if copyErr == nil && actual != f {
			copyErr = ErrIncludeStale
		}
		if copyErr == nil {
			copyErr = out.Chmod(f.mode & 0700)
		}
		err = errors.Join(statErr, copyErr, out.Sync(), out.Close())
		if err == nil {
			err = parent.Link(tmp, base)
			if err == nil {
				written = append(written, created{f, info})
			}
		}
		err = errors.Join(err, parent.Remove(tmp))
		parent.Close()
		if err != nil {
			break
		}
	}
	if err != nil {
		for _, w := range written {
			info, e := dest.Lstat(w.file.name)
			if e != nil || !os.SameFile(info, w.info) {
				err = errors.Join(err, ErrIncludeStale)
				continue
			}
			current, e := includeSource(context.WithoutCancel(ctx), dest, w.file.name, w.file.size, io.Discard)
			if e != nil || current.digest != w.file.digest {
				err = errors.Join(err, ErrIncludeStale)
				continue
			}
			err = errors.Join(err, dest.Remove(w.file.name))
		}
	}
	return row, err
}
