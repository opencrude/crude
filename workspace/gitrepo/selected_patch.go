package gitrepo

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"

	"crude/workspace/document"
)

type patchChoice struct{ staged, working bool }

// SelectedPatch compares HEAD with exactly the chosen rows. The index and
// new blobs used to compose a single patch live only in a scratch directory.
func (s *Service) SelectedPatch(ctx context.Context, changes []Change) ([]byte, error) {
	if len(changes) == 0 || len(changes) > ChangesLimit {
		return nil, fmt.Errorf("select 1 to %d changes for the patch", ChangesLimit)
	}
	if err := s.lock(ctx); err != nil {
		return nil, err
	}
	defer s.unlock()
	state, err := s.readReviewState(ctx)
	if err != nil {
		return nil, err
	}
	defer state.close()
	root := state.root
	drivers, err := gitNativeFilters(ctx, root)
	if err != nil {
		return nil, err
	}
	config := disableGitNativeFilters(drivers)
	raw, err := gitNative(ctx, root, nil, config, "status", "--porcelain=v2", "-z", "--untracked-files=all", "--ignore-submodules=dirty")
	if err != nil {
		return nil, err
	}
	status, err := parseGitStatusZ(raw, nil, nil)
	if err != nil {
		return nil, err
	}
	selected := map[string]patchChoice{}
	for _, ch := range changes {
		name, err := gitReviewPath(root, ch.Path, ch.AbsolutePath)
		if err != nil {
			return nil, err
		}
		f := status[name]
		if f == nil || f.Staging == git.UpdatedButUnmerged {
			return nil, ErrReviewStale
		}
		choice := selected[name]
		switch ch.Area {
		case AreaStaged:
			if f.Staging == git.Unmodified || f.Staging == git.Untracked {
				return nil, ErrReviewStale
			}
			choice.staged = true
		case AreaWorking, AreaUntracked:
			if f.Worktree == git.Unmodified || (ch.Area == AreaUntracked) != (f.Worktree == git.Untracked) {
				return nil, ErrReviewStale
			}
			choice.working = true
		default:
			return nil, errors.New("resolve conflicts before you include this file in a patch")
		}
		selected[name] = choice
	}
	names := slices.Sorted(maps.Keys(selected))
	if err := rejectGitNativeFilters(ctx, root, "", []byte(strings.Join(names, "\x00")+"\x00"), drivers); err != nil {
		return nil, err
	}
	scratch, err := os.MkdirTemp("", "crude-patch-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(scratch)
	objects := filepath.Join(scratch, "objects")
	if err := os.Mkdir(objects, 0700); err != nil {
		return nil, err
	}
	actual, err := gitNative(ctx, root, nil, nil, "rev-parse", "--path-format=absolute", "--git-path", "objects")
	if err != nil {
		return nil, err
	}
	alternate := strings.TrimSuffix(string(actual), "\n")
	if !filepath.IsAbs(filepath.FromSlash(alternate)) || strings.ContainsRune(alternate, os.PathListSeparator) {
		return nil, errors.New("check the object directory before you export a patch")
	}
	env := []string{"GIT_INDEX_FILE=" + filepath.Join(scratch, "index"), "GIT_OBJECT_DIRECTORY=" + objects, "GIT_ALTERNATE_OBJECT_DIRECTORIES=" + alternate}
	run := func(input []byte, args ...string) ([]byte, error) {
		return gitNativeWithEnv(ctx, root, input, config, env, args...)
	}
	base := "--empty"
	if state.head != nil {
		base = state.head.Hash().String()
	}
	if _, err := run(nil, "read-tree", base); err != nil {
		return nil, err
	}
	var staged, disk bytes.Buffer
	remove := func(name string) { fmt.Fprintf(&staged, "0 %s\t%s\x00", plumbing.ZeroHash, name) }
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		choice, f := selected[name], status[name]
		if choice.staged && f.Staging == git.Renamed {
			old, err := gitReviewPath(root, f.Extra, "")
			if err != nil {
				return nil, err
			}
			remove(old)
		}
		if !choice.working {
			entry, err := state.indexEntry(name)
			if err != nil {
				return nil, err
			}
			if entry == nil {
				remove(name)
			} else {
				fmt.Fprintf(&staged, "%o %s\t%s\x00", entry.Mode, entry.Hash, name)
			}
			continue
		}
		if !choice.staged && f.Staging != git.Unmodified && f.Staging != git.Untracked {
			// Rebase only the working edit on HEAD. A staged change in the same
			// hunk is not permission to include that change in the patch.
			text, mode, err := state.workingOnlyPatch(ctx, name, f, config)
			if err != nil {
				return nil, err
			}
			oid, err := run(text, "hash-object", "-w", "--path="+name, "--stdin")
			if err != nil {
				return nil, err
			}
			fmt.Fprintf(&staged, "%o %s\t%s\x00", mode, strings.TrimSpace(string(oid)), name)
			continue
		}
		// update-index --stdin takes literal files, not paths or patterns that
		// can expand to other changes. Git handles new, deleted and binary files.
		disk.WriteString(name)
		disk.WriteByte(0)
	}
	if staged.Len() > 0 {
		if _, err := run(staged.Bytes(), "update-index", "-z", "--index-info"); err != nil {
			return nil, err
		}
	}
	if disk.Len() > 0 {
		if _, err := run(disk.Bytes(), "update-index", "--add", "--remove", "-z", "--stdin"); err != nil {
			return nil, err
		}
	}
	args := append(patchDiffArgs(), "--find-renames", "-l200", "--cached")
	if state.head != nil {
		args = append(args, base)
	}
	patch, err := run(nil, append(args, "--")...)
	if err != nil {
		return nil, err
	}
	if len(patch) == 0 {
		return nil, errors.New("select different changes because the selected files match HEAD")
	}
	if len(patch) > gitPatchMaxBytes {
		return nil, errors.New("select fewer changes because the patch exceeds 16 MiB")
	}
	return patch, ctx.Err()
}

func (state *gitReviewState) workingOnlyPatch(ctx context.Context, name string, f *git.FileStatus, config []string) ([]byte, filemode.FileMode, error) {
	refuse := fmt.Errorf("select both staged and working changes for %q because the edits overlap", name)
	if f.Staging != git.Modified || f.Worktree != git.Modified {
		return nil, 0, refuse
	}
	tree, err := state.tree()
	if err != nil || tree == nil {
		return nil, 0, refuse
	}
	head, err := tree.FindEntry(name)
	if err != nil || head.Mode != filemode.Regular && head.Mode != filemode.Executable {
		return nil, 0, refuse
	}
	entry, err := state.indexEntry(name)
	if err != nil || entry == nil || entry.Mode != head.Mode {
		return nil, 0, refuse
	}
	read := func(oid plumbing.Hash) ([]byte, error) {
		return gitNative(ctx, state.root, nil, config, "cat-file", "--filters", "--path="+name, oid.String())
	}
	base, err := read(entry.Hash)
	if err != nil {
		return nil, 0, err
	}
	target, err := read(head.Hash)
	if err != nil {
		return nil, 0, err
	}
	disk, err := gitReviewDiskFileMode(ctx, state.root, name, false, false)
	if err != nil || !disk.present || disk.metadataOnly || disk.mode == filemode.Symlink {
		return nil, 0, refuse
	}
	merged, err := document.MergeText(base, []byte(disk.text), target)
	if err != nil {
		return nil, 0, refuse
	}
	return merged, head.Mode, nil
}
