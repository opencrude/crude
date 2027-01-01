package gitrepo

import (
	"bufio"
	"context"
	"errors"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/storer"
)

// RevisionDirectory selects a literal directory (empty for root) in a commit.
// Offset is an entry ordinal in immutable Git tree order. Limit is 1..512.
type RevisionDirectory struct {
	Commit, Path  string
	Offset, Limit int
}

// RevisionEntry names one immediate child. Trees and gitlinks have Size -1.
type RevisionEntry struct {
	Name, Object         string
	Mode                 uint32
	Size                 int64
	Directory, Submodule bool
}

// RevisionPage contains one bounded page. Next is zero at the end.
type RevisionPage struct {
	Tree    string
	Entries []RevisionEntry
	Next    int
}

// ErrRevisionDirectory indicates an invalid revision directory or page.
var ErrRevisionDirectory = errors.New("the folder is not in this commit")

// ListRevisionDirectory never follows a symlink or opens the current checkout's
// files. CompareRevisionFile reads a selected blob using the same commit ID.
func (s *Service) ListRevisionDirectory(ctx context.Context, in RevisionDirectory) (RevisionPage, error) {
	var p RevisionPage
	if len(in.Commit) != 2*len(plumbing.ZeroHash) || !gitLogHash(in.Commit) || in.Limit < 1 || in.Limit > 512 || in.Offset < 0 {
		return p, ErrRevisionDirectory
	}
	if err := s.lock(ctx); err != nil {
		return p, err
	}
	defer s.unlock()
	repo, root, err := s.open()
	if err != nil {
		return p, err
	}
	defer closeGitRepository(repo)
	commit, err := repo.CommitObject(plumbing.NewHash(in.Commit))
	if err != nil {
		return p, err
	}
	hash := commit.TreeHash
	if in.Path != "" {
		path, err := gitReviewPath(root, in.Path, "")
		if err != nil || path != in.Path {
			return p, ErrRevisionDirectory
		}
		for name := range strings.SplitSeq(path, "/") {
			found := false
			err = scanDirectory(ctx, repo.Storer, hash, func(child string, mode filemode.FileMode, id plumbing.Hash) (bool, error) {
				if child != name {
					return true, nil
				}
				if mode != filemode.Dir {
					return false, ErrRevisionDirectory
				}
				hash = id
				found = true
				return false, nil
			})
			if err != nil {
				return p, err
			}
			if !found {
				return p, ErrRevisionDirectory
			}
		}
	}
	p.Tree = hash.String()
	index := 0
	err = scanDirectory(ctx, repo.Storer, hash, func(name string, mode filemode.FileMode, id plumbing.Hash) (bool, error) {
		if index < in.Offset {
			index++
			return true, nil
		}
		if len(p.Entries) == in.Limit {
			p.Next = index
			return false, nil
		}
		e := RevisionEntry{Name: name, Object: id.String(), Mode: uint32(mode), Directory: mode == filemode.Dir, Submodule: mode == filemode.Submodule, Size: -1}
		p.Entries = append(p.Entries, e)
		index++
		return true, nil
	})
	if err != nil {
		return RevisionPage{}, err
	}
	if index < in.Offset {
		return RevisionPage{}, ErrRevisionDirectory
	}
	// Query only this page in one batch. go-git's loose object size
	// lookup leaves handles open on Windows for repeated identical blobs.
	var input strings.Builder
	for _, e := range p.Entries {
		if !e.Directory && !e.Submodule {
			input.WriteString(e.Object + "\n")
		}
	}
	if input.Len() != 0 {
		data, err := gitNative(ctx, root, []byte(input.String()), nil, "--no-replace-objects", "cat-file", "--batch-check=%(objectsize)")
		if err != nil {
			return RevisionPage{}, err
		}
		sizes := strings.Fields(string(data))
		at := 0
		for i, e := range p.Entries {
			if e.Directory || e.Submodule {
				continue
			}
			if at >= len(sizes) {
				return RevisionPage{}, ErrRevisionDirectory
			}
			n, err := strconv.ParseInt(sizes[at], 10, 64)
			if err != nil || n < 0 {
				return RevisionPage{}, ErrRevisionDirectory
			}
			p.Entries[i].Size = n
			at++
		}
		if at != len(sizes) {
			return RevisionPage{}, ErrRevisionDirectory
		}
	}
	return p, ctx.Err()
}

// Walk the encoded tree incrementally instead of materializing a complete
// []TreeEntry or asking Git to look up every blob size in a huge directory.
func scanDirectory(ctx context.Context, store storer.EncodedObjectStorer, hash plumbing.Hash, visit func(string, filemode.FileMode, plumbing.Hash) (bool, error)) error {
	obj, err := store.EncodedObject(plumbing.TreeObject, hash)
	if err != nil {
		return err
	}
	r, err := obj.Reader()
	if err != nil {
		return err
	}
	defer r.Close()
	b := bufio.NewReaderSize(r, 64<<10)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		digits, err := b.ReadSlice(' ')
		if err == io.EOF && len(digits) == 0 {
			return nil
		}
		if err != nil {
			return ErrRevisionDirectory
		}
		bits, err := strconv.ParseUint(string(digits[:len(digits)-1]), 8, 32)
		if err != nil {
			return ErrRevisionDirectory
		}
		part, err := b.ReadSlice(0)
		if err != nil || len(part) < 2 || !utf8.Valid(part) {
			return ErrRevisionDirectory
		}
		name := string(part[:len(part)-1])
		if strings.Contains(name, "/") || name == "." || name == ".." {
			return ErrRevisionDirectory
		}
		var id plumbing.Hash
		if _, err = io.ReadFull(b, id[:]); err != nil {
			return err
		}
		more, err := visit(name, filemode.FileMode(bits), id)
		if err != nil || !more {
			return err
		}
	}
}
